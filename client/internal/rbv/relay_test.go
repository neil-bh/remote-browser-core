package rbv

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRelayCountsBothWays(t *testing.T) {
	body := strings.Repeat("x", 300_000) // a screenshot-sized answer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "localhost:9222" {
			t.Errorf("Host header changed in transit: %q", r.Host)
		}
		io.WriteString(w, body)
	}))
	defer srv.Close()
	port, _ := strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])

	r, err := NewRelay(port)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	sm := r.Sampler()

	req, _ := http.NewRequest("GET", "http://127.0.0.1:"+strconv.Itoa(r.Port())+"/json/version", nil)
	req.Host = "localhost:9222" // what rbv on the server sends
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	res.Body.Close()
	if string(got) != body {
		t.Fatalf("body mangled: %d bytes, want %d", len(got), len(body))
	}
	http.DefaultClient.CloseIdleConnections()

	deadline := time.Now().Add(2 * time.Second)
	for r.open.Load() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	s := sm.Sample()
	if s.SumServer < int64(len(body)) || s.SumBrowser < 30 {
		t.Fatalf("counters: toServer %d toBrowser %d", s.SumServer, s.SumBrowser)
	}
	if s.Total != 1 || s.Open != 0 {
		t.Fatalf("connections: total %d open %d", s.Total, s.Open)
	}
	if s.ToServer <= 0 {
		t.Fatalf("rate not computed: %+v", s)
	}
	if again := sm.Sample(); again.ToServer != 0 || again.ToBrowser != 0 {
		t.Fatalf("idle sample should be zero: %+v", again)
	}
}

func TestRelayOpenConnectionAndClose(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	defer ln.Close()
	go func() { // an echo server standing in for a CDP websocket
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go io.Copy(c, c)
		}
	}()
	r, err := NewRelay(ln.Addr().(*net.TCPAddr).Port)
	if err != nil {
		t.Fatal(err)
	}
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(r.Port()))
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "GET /devtools/browser/x HTTP/1.1\r\nHost: localhost:9222\r\nUpgrade: websocket\r\n\r\nping\n")
	rd := bufio.NewReader(c)
	for { // the echo server sends the head back first
		l, err := rd.ReadString('\n')
		if err != nil || l == "\r\n" {
			break
		}
	}
	line, err := rd.ReadString('\n')
	if err != nil || line != "ping\n" {
		t.Fatalf("echo through relay: %q %v", line, err)
	}
	if r.open.Load() != 1 {
		t.Fatalf("open = %d, want 1 while the socket is held", r.open.Load())
	}
	r.Close()
	c.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("Close should cut open connections")
	}
}

func TestRelayBrowserClosed(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // nothing listens: the browser is closed
	r, err := NewRelay(port)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(r.Port()))
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "GET /json/version HTTP/1.1\r\nHost: x\r\n\r\n")
	c.SetReadDeadline(time.Now().Add(7 * time.Second))
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected the connection to drop")
	}
	if r.total.Load() != 0 {
		t.Fatal("a failed dial must not count as a connection")
	}
}

func TestTunnelArgsViaRelay(t *testing.T) {
	c := testConn()
	c.ViaPort = 50123
	if a := strings.Join(TunnelArgs(c), " "); !strings.Contains(a, "-R 9222:127.0.0.1:50123") {
		t.Fatal(a)
	}
	c.ViaPort = 0
	if a := strings.Join(TunnelArgs(c), " "); !strings.Contains(a, "-R 9222:127.0.0.1:9222") {
		t.Fatal(a)
	}
}

// fakeGate stands in for the app's permission logic.
type fakeGate struct {
	allowed  atomic.Bool
	refused  atomic.Int32
	started  atomic.Int32
	startFn  func()
	lastPath atomic.Value
}

func (g *fakeGate) Allowed() bool { return g.allowed.Load() }
func (g *fakeGate) Control(path string, q url.Values) (int, any) {
	g.lastPath.Store(path + "?" + q.Encode())
	return 200, map[string]any{"access": map[bool]string{true: "granted", false: "ask"}[g.allowed.Load()], "cmd": q.Get("cmd")}
}
func (g *fakeGate) Refused(string) string { g.refused.Add(1); return "ask" }
func (g *fakeGate) EnsureBrowser(context.Context) bool {
	g.started.Add(1)
	if g.startFn != nil {
		g.startFn()
		return true
	}
	return false
}

func getVia(t *testing.T, port int, path string) (int, string, http.Header) {
	t.Helper()
	cl := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := cl.Get("http://127.0.0.1:" + strconv.Itoa(port) + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	b, _ := io.ReadAll(res.Body)
	res.Body.Close()
	return res.StatusCode, string(b), res.Header
}

func TestRelayGate(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/json/version" {
			io.WriteString(w, `{"Browser":"Edg/test","webSocketDebuggerUrl":"ws://secret"}`)
			return
		}
		io.WriteString(w, `[{"url":"https://private.example/"}]`)
	}))
	defer srv.Close()
	port, _ := strconv.Atoi(srv.URL[strings.LastIndex(srv.URL, ":")+1:])
	r, _ := NewRelay(port)
	defer r.Close()
	g := &fakeGate{}
	r.SetGate(g)

	// not allowed: the tab list is refused with the reason, and never reaches the browser
	code, body, hdr := getVia(t, r.Port(), "/json/list")
	if code != 403 || hdr.Get("X-RBV-Control") != "ask" || strings.Contains(body, "private") || g.refused.Load() != 1 {
		t.Fatalf("refusal: %d %q %v refused=%d", code, body, hdr, g.refused.Load())
	}
	if hits.Load() != 0 {
		t.Fatal("a refused request reached the browser")
	}
	// ...but the browser's name is still available, without the debugger URL
	code, body, _ = getVia(t, r.Port(), "/json/version")
	if code != 200 || !strings.Contains(body, "Edg/test") || strings.Contains(body, "secret") {
		t.Fatalf("version-only: %d %q", code, body)
	}
	// the control channel never reaches the browser
	before := hits.Load()
	code, body, hdr = getVia(t, r.Port(), "/rbv-control/hello?cmd=shot&req=abc")
	if code != 200 || !strings.Contains(body, `"cmd":"shot"`) || hdr.Get("X-RBV-Control") != "ask" || hits.Load() != before {
		t.Fatalf("control: %d %q", code, body)
	}
	// allowed: straight through
	g.allowed.Store(true)
	code, body, _ = getVia(t, r.Port(), "/json/list")
	if code != 200 || !strings.Contains(body, "private") {
		t.Fatalf("allowed: %d %q", code, body)
	}
}

func TestRelayCutAllAndStartOnDemand(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close() // the browser is closed to begin with
	r, _ := NewRelay(port)
	defer r.Close()
	g := &fakeGate{}
	g.allowed.Store(true)
	var srv *http.Server
	g.startFn = func() { // "start the RBV Browser"
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			t.Error(err)
			return
		}
		srv = &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/plain")
			w.(http.Flusher).Flush()
			<-r.Context().Done() // hold the connection open, like a CDP websocket
		})}
		go srv.Serve(l)
	}
	r.SetGate(g)
	c, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(r.Port()))
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(c, "GET /hold HTTP/1.1\r\nHost: x\r\n\r\n")
	c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := bufio.NewReader(c).ReadString('\n'); err != nil {
		t.Fatalf("no answer after starting the browser on demand: %v", err)
	}
	if g.started.Load() != 1 || r.open.Load() != 1 {
		t.Fatalf("started=%d open=%d", g.started.Load(), r.open.Load())
	}
	if n := r.CutAll(); n != 1 {
		t.Fatalf("CutAll cut %d, want 1", n)
	}
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := io.ReadAll(c); err != nil && !strings.Contains(err.Error(), "reset") {
		t.Fatalf("connection not cut: %v", err)
	}
	if srv != nil {
		srv.Close()
	}
}
