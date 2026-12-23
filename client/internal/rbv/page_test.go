package rbv

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeDevTools answers every CDP request on its page socket. handle returns the result for a method, and events to send
// straight after the reply. The socket stays open until the client closes it, as a real page's does.
type fakeCall struct {
	Method string
	Params map[string]any
}

func fakeDevTools(t *testing.T, mu *sync.Mutex, calls *[]fakeCall, handle func(method string, params map[string]any) (any, []any)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/json/version":
			w.Write([]byte(`{"Browser":"Edg/156","webSocketDebuggerUrl":"ws://` + r.Host + `/devtools/browser/X"}`))
		case strings.HasPrefix(r.URL.Path, "/devtools/"):
			hj := w.(http.Hijacker)
			conn, rw, err := hj.Hijack()
			if err != nil {
				return
			}
			defer conn.Close()
			io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+wsAccept(r.Header.Get("Sec-WebSocket-Key"))+"\r\n\r\n")
			serveCalls(t, conn, rw.Reader, mu, calls, handle)
		default:
			http.NotFound(w, r)
		}
	}))
}

func serveCalls(t *testing.T, conn net.Conn, r *bufio.Reader, mu *sync.Mutex, calls *[]fakeCall, handle func(string, map[string]any) (any, []any)) {
	for {
		frame, err := readClientFrame(r)
		if err != nil {
			return
		}
		var req struct {
			ID     int            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if json.Unmarshal(frame, &req) != nil {
			continue
		}
		mu.Lock()
		*calls = append(*calls, fakeCall{req.Method, req.Params})
		mu.Unlock()
		result, events := handle(req.Method, req.Params)
		reply, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
		writeServerFrame(conn, 0x1, reply)
		for _, ev := range events {
			b, _ := json.Marshal(ev)
			writeServerFrame(conn, 0x1, b)
		}
	}
}

func wsURLOf(srv *httptest.Server) string {
	return "ws://" + strings.TrimPrefix(srv.URL, "http://") + "/devtools/page/T1"
}

func TestCaptureFullPageSizesTheClip(t *testing.T) {
	var mu sync.Mutex
	var calls []fakeCall
	srv := fakeDevTools(t, &mu, &calls, func(m string, p map[string]any) (any, []any) {
		switch m {
		case "Page.getLayoutMetrics":
			return map[string]any{"cssContentSize": map[string]any{"width": 800, "height": 2400}}, nil
		case "Page.captureScreenshot":
			return map[string]any{"data": "AAAA"}, nil
		}
		return map[string]any{}, nil
	})
	defer srv.Close()
	data, err := Capture(context.Background(), wsURLOf(srv), true)
	if err != nil || data != "AAAA" {
		t.Fatalf("Capture = %q, %v", data, err)
	}
	last := calls[len(calls)-1]
	clip, _ := last.Params["clip"].(map[string]any)
	if last.Method != "Page.captureScreenshot" || last.Params["captureBeyondViewport"] != true || clip["height"] != float64(2400) {
		t.Errorf("full-page capture params wrong: %+v", last)
	}
}

func TestEvaluateReturnsValueAndThrownErrors(t *testing.T) {
	var mu sync.Mutex
	var calls []fakeCall
	srv := fakeDevTools(t, &mu, &calls, func(m string, p map[string]any) (any, []any) {
		if p["expression"] == "1+1" {
			return map[string]any{"result": map[string]any{"type": "number", "value": 2}}, nil
		}
		if p["expression"] == "'hi'" {
			return map[string]any{"result": map[string]any{"type": "string", "value": "hi"}}, nil
		}
		return map[string]any{"result": map[string]any{"type": "object", "description": "Error"},
			"exceptionDetails": map[string]any{"text": "Uncaught", "exception": map[string]any{"description": "ReferenceError: nope is not defined"}}}, nil
	})
	defer srv.Close()
	ctx := context.Background()
	if got, err := Evaluate(ctx, wsURLOf(srv), "1+1"); err != nil || got != "2" {
		t.Errorf("number result = %q, %v", got, err)
	}
	if got, err := Evaluate(ctx, wsURLOf(srv), "'hi'"); err != nil || got != "hi" {
		t.Errorf("string result = %q, %v", got, err)
	}
	if _, err := Evaluate(ctx, wsURLOf(srv), "nope"); err == nil || !strings.Contains(err.Error(), "ReferenceError") {
		t.Errorf("thrown error not returned: %v", err)
	}
	if _, err := Evaluate(ctx, wsURLOf(srv), "   "); err == nil {
		t.Error("an empty script was accepted")
	}
	if _, err := Evaluate(ctx, wsURLOf(srv), strings.Repeat("a", MaxScriptBytes+1)); err == nil {
		t.Error("an oversized script was accepted")
	}
}

func TestStepMovesThroughHistoryAndSaysWhenItCannot(t *testing.T) {
	var mu sync.Mutex
	var calls []fakeCall
	srv := fakeDevTools(t, &mu, &calls, func(m string, p map[string]any) (any, []any) {
		if m == "Page.getNavigationHistory" {
			return map[string]any{"currentIndex": 1, "entries": []map[string]any{
				{"id": 10, "url": "https://a"}, {"id": 11, "url": "https://b"}, {"id": 12, "url": "https://c"}}}, nil
		}
		return map[string]any{}, nil
	})
	defer srv.Close()
	ctx := context.Background()
	if err := Step(ctx, wsURLOf(srv), 1); err != nil {
		t.Fatalf("forward: %v", err)
	}
	last := calls[len(calls)-1]
	if last.Method != "Page.navigateToHistoryEntry" || last.Params["entryId"] != float64(12) {
		t.Errorf("forward went to %+v", last)
	}
	if err := Step(ctx, wsURLOf(srv), -1); err != nil {
		t.Fatalf("back: %v", err)
	}
	if last := calls[len(calls)-1]; last.Params["entryId"] != float64(10) {
		t.Errorf("back went to %+v", last)
	}
}

func TestWatchStreamsConsoleAndNetworkUntilCancelled(t *testing.T) {
	var mu sync.Mutex
	var calls []fakeCall
	events := []any{
		map[string]any{"method": "Runtime.consoleAPICalled", "params": map[string]any{"type": "warning", "args": []map[string]any{{"type": "string", "value": "careful"}, {"type": "number", "value": 3}}}},
		map[string]any{"method": "Network.requestWillBeSent", "params": map[string]any{"requestId": "R1", "request": map[string]any{"url": "https://x/api", "method": "GET"}}},
		map[string]any{"method": "Network.responseReceived", "params": map[string]any{"requestId": "R1", "response": map[string]any{"url": "https://x/api", "status": 404}}},
		map[string]any{"method": "Runtime.exceptionThrown", "params": map[string]any{"exceptionDetails": map[string]any{"text": "Uncaught", "exception": map[string]any{"description": "TypeError: bad"}}}},
	}
	srv := fakeDevTools(t, &mu, &calls, func(m string, p map[string]any) (any, []any) {
		if m == "Network.enable" {
			return map[string]any{}, events
		}
		return map[string]any{}, nil
	})
	defer srv.Close()

	got := make(chan Entry, 16)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Watch(ctx, wsURLOf(srv), func(e Entry) { got <- e }) }()

	var seen []Entry
	deadline := time.After(3 * time.Second)
	for len(seen) < 4 {
		select {
		case e := <-got:
			seen = append(seen, e)
		case <-deadline:
			t.Fatalf("only %d of 4 events arrived: %+v", len(seen), seen)
		}
	}
	if seen[0].Kind != "console" || seen[0].Text != "careful 3" || seen[0].Level != "warning" {
		t.Errorf("console line = %+v", seen[0])
	}
	if seen[1].Kind != "request" || seen[1].Method != "GET" || seen[1].ID != "R1" {
		t.Errorf("request line = %+v", seen[1])
	}
	if seen[2].Kind != "response" || seen[2].Status != 404 {
		t.Errorf("response line = %+v", seen[2])
	}
	if seen[3].Kind != "exception" || seen[3].Text != "TypeError: bad" {
		t.Errorf("exception line = %+v", seen[3])
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Watch after cancel returned %v, want nil", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Watch did not stop after cancel")
	}
}

func TestCloseTabOnlyTakesCDPIds(t *testing.T) {
	if err := CloseTab(context.Background(), "http://127.0.0.1:9223", "../../etc"); err == nil {
		t.Error("a path-like tab id was accepted")
	}
}

func TestScanLocalFindsOnlyBrowsersThatAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			w.Write([]byte(`{"Browser":"Chrome/120"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	port, _ := strconv.Atoi(srv.Listener.Addr().(*net.TCPAddr).String()[strings.LastIndex(srv.Listener.Addr().String(), ":")+1:])
	// A port nobody listens on, next to the one that answers.
	ports := []int{port, port + 1}
	found := ScanLocal(context.Background(), ports)
	if len(found) != 1 || found[0].Browser != "Chrome/120" {
		t.Errorf("scan = %+v, want the one browser", found)
	}
	if len(DefaultScanPorts()) != 9 {
		t.Error("the default scan should cover 9222 to 9230")
	}
}

func TestCapturePreviewScalesTheViewport(t *testing.T) {
	var mu sync.Mutex
	var calls []fakeCall
	srv := fakeDevTools(t, &mu, &calls, func(m string, p map[string]any) (any, []any) {
		switch m {
		case "Page.getLayoutMetrics":
			return map[string]any{"cssVisualViewport": map[string]any{"pageX": 0, "pageY": 300, "clientWidth": 1600, "clientHeight": 900}}, nil
		case "Page.captureScreenshot":
			return map[string]any{"data": "/9j/"}, nil
		}
		return map[string]any{}, nil
	})
	defer srv.Close()
	data, err := CapturePreview(context.Background(), wsURLOf(srv), 800, 70)
	if err != nil || data != "/9j/" {
		t.Fatalf("CapturePreview = %q, %v", data, err)
	}
	last := calls[len(calls)-1]
	clip, _ := last.Params["clip"].(map[string]any)
	if last.Params["format"] != "jpeg" || clip["scale"] != 0.5 || clip["y"] != float64(300) || clip["width"] != float64(1600) {
		t.Errorf("preview params wrong: %+v", last.Params)
	}
	// a narrow page is not scaled up
	if c, ok := previewClip([]byte(`{"cssVisualViewport":{"clientWidth":500,"clientHeight":400}}`), 800); !ok || c["scale"] != 1.0 {
		t.Errorf("previewClip = %v %v", c, ok)
	}
}
