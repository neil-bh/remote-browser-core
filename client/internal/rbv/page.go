package rbv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// MaxScriptBytes caps a script sent to a page. A page script is a short check, not a program.
const MaxScriptBytes = 8 << 10

var targetIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// CloseTab closes one page of the browser behind endpoint. The target id must look like a CDP id, so nothing else
// can be asked for.
func CloseTab(ctx context.Context, endpoint, targetID string) error {
	if !targetIDRe.MatchString(targetID) {
		return errors.New("that is not a tab id")
	}
	ws, err := browserWS(ctx, endpoint)
	if err != nil {
		return err
	}
	_, err = cdpOnce(ctx, ws, "Target.closeTarget", map[string]any{"targetId": targetID})
	return err
}

// Reload reloads one page.
func Reload(ctx context.Context, wsURL string) error {
	_, err := cdpOnce(ctx, wsURL, "Page.reload", map[string]any{})
	return err
}

// HistoryEntry is one step in a page's back and forward list.
type HistoryEntry struct {
	ID    int    `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// History is a page's back and forward list and which entry is showing.
type History struct {
	Current int            `json:"current"`
	Entries []HistoryEntry `json:"entries"`
}

// GetHistory reads the page's navigation history.
func GetHistory(ctx context.Context, wsURL string) (History, error) {
	res, err := cdpOnce(ctx, wsURL, "Page.getNavigationHistory", map[string]any{})
	if err != nil {
		return History{}, err
	}
	var h struct {
		CurrentIndex int            `json:"currentIndex"`
		Entries      []HistoryEntry `json:"entries"`
	}
	if err := json.Unmarshal(res, &h); err != nil {
		return History{}, err
	}
	return History{Current: h.CurrentIndex, Entries: h.Entries}, nil
}

// Step moves one page back (delta -1) or forward (delta +1) in its history. It says so when there is nowhere to go.
func Step(ctx context.Context, wsURL string, delta int) error {
	h, err := GetHistory(ctx, wsURL)
	if err != nil {
		return err
	}
	next := h.Current + delta
	if next < 0 || next >= len(h.Entries) {
		if delta < 0 {
			return errors.New("nothing to go back to")
		}
		return errors.New("nothing to go forward to")
	}
	_, err = cdpOnce(ctx, wsURL, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[next].ID})
	return err
}

// Evaluate runs a script in a page and returns its result as text. A thrown error comes back as an error. The caller
// decides whether scripting is allowed at all; this function only checks the size and the answer.
func Evaluate(ctx context.Context, wsURL, script string) (string, error) {
	if strings.TrimSpace(script) == "" {
		return "", errors.New("type a script first")
	}
	if len(script) > MaxScriptBytes {
		return "", fmt.Errorf("the script is longer than %d bytes", MaxScriptBytes)
	}
	res, err := cdpOnce(ctx, wsURL, "Runtime.evaluate", map[string]any{
		"expression":    script,
		"returnByValue": true,
		"awaitPromise":  true,
		"userGesture":   true,
	})
	if err != nil {
		return "", err
	}
	var r struct {
		Result struct {
			Type        string          `json:"type"`
			Value       json.RawMessage `json:"value"`
			Description string          `json:"description"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(res, &r); err != nil {
		return "", err
	}
	if d := r.ExceptionDetails; d != nil {
		msg := d.Text
		if d.Exception != nil && d.Exception.Description != "" {
			msg = d.Exception.Description
		}
		return "", errors.New(strings.TrimSpace(msg))
	}
	if len(r.Result.Value) > 0 {
		var s string
		if json.Unmarshal(r.Result.Value, &s) == nil {
			return s, nil
		}
		return string(r.Result.Value), nil
	}
	if r.Result.Description != "" {
		return r.Result.Description, nil
	}
	return r.Result.Type, nil
}

// Entry is one line in the console and network panel.
type Entry struct {
	Kind   string `json:"kind"`  // console | exception | log | request | response | failed
	Level  string `json:"level"` // log, info, warning, error, debug (console and log lines)
	Text   string `json:"text"`  // the message, or the error text
	URL    string `json:"url,omitempty"`
	Method string `json:"method,omitempty"`
	Status int    `json:"status,omitempty"`
	ID     string `json:"id,omitempty"` // the network request this line belongs to
	At     int64  `json:"at"`           // unix milliseconds, when the app received it
}

// Watch streams a page's console and network events to emit until ctx is cancelled or the page goes away. Watching
// only starts when asked; nothing is recorded before that.
func Watch(ctx context.Context, wsURL string, emit func(Entry)) error {
	if err := ValidateLoopbackWS(wsURL); err != nil {
		return err
	}
	c, err := dialWS(ctx, wsURL)
	if err != nil {
		return err
	}
	_ = c.conn.SetDeadline(time.Time{}) // dialWS leaves a 10 s deadline for the handshake; a watch runs until stopped
	defer c.close()

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = c.conn.Close() // unblocks the read below
		case <-stop:
		}
	}()

	for i, m := range []string{"Runtime.enable", "Log.enable", "Network.enable"} {
		req, _ := json.Marshal(map[string]any{"id": i + 1, "method": m})
		if err := c.writeFrame(0x1, req); err != nil {
			return err
		}
	}
	for {
		msg, err := c.readMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		var ev struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(msg, &ev) != nil || ev.Method == "" {
			continue // a reply to one of our enable calls, not an event
		}
		if e, ok := parseEvent(ev.Method, ev.Params); ok {
			e.At = time.Now().UnixMilli()
			emit(e)
		}
	}
}

// parseEvent maps one CDP event to a panel line. Other events are ignored.
func parseEvent(method string, params json.RawMessage) (Entry, bool) {
	switch method {
	case "Runtime.consoleAPICalled":
		var p struct {
			Type string `json:"type"`
			Args []struct {
				Value       json.RawMessage `json:"value"`
				Description string          `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(params, &p) != nil {
			return Entry{}, false
		}
		parts := make([]string, 0, len(p.Args))
		for _, a := range p.Args {
			if len(a.Value) > 0 {
				var s string
				if json.Unmarshal(a.Value, &s) == nil {
					parts = append(parts, s)
				} else {
					parts = append(parts, string(a.Value))
				}
			} else {
				parts = append(parts, a.Description)
			}
		}
		return Entry{Kind: "console", Level: p.Type, Text: strings.Join(parts, " ")}, true
	case "Runtime.exceptionThrown":
		var p struct {
			ExceptionDetails struct {
				Text      string `json:"text"`
				URL       string `json:"url"`
				Exception *struct {
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(params, &p) != nil {
			return Entry{}, false
		}
		text := p.ExceptionDetails.Text
		if p.ExceptionDetails.Exception != nil && p.ExceptionDetails.Exception.Description != "" {
			text = p.ExceptionDetails.Exception.Description
		}
		return Entry{Kind: "exception", Level: "error", Text: text, URL: p.ExceptionDetails.URL}, true
	case "Log.entryAdded":
		var p struct {
			Entry struct {
				Level string `json:"level"`
				Text  string `json:"text"`
				URL   string `json:"url"`
			} `json:"entry"`
		}
		if json.Unmarshal(params, &p) != nil {
			return Entry{}, false
		}
		return Entry{Kind: "log", Level: p.Entry.Level, Text: p.Entry.Text, URL: p.Entry.URL}, true
	case "Network.requestWillBeSent":
		var p struct {
			RequestID string `json:"requestId"`
			Request   struct {
				URL    string `json:"url"`
				Method string `json:"method"`
			} `json:"request"`
		}
		if json.Unmarshal(params, &p) != nil {
			return Entry{}, false
		}
		return Entry{Kind: "request", Method: p.Request.Method, URL: p.Request.URL, ID: p.RequestID}, true
	case "Network.responseReceived":
		var p struct {
			RequestID string `json:"requestId"`
			Response  struct {
				URL    string `json:"url"`
				Status int    `json:"status"`
			} `json:"response"`
		}
		if json.Unmarshal(params, &p) != nil {
			return Entry{}, false
		}
		return Entry{Kind: "response", Status: p.Response.Status, URL: p.Response.URL, ID: p.RequestID}, true
	case "Network.loadingFailed":
		var p struct {
			RequestID string `json:"requestId"`
			ErrorText string `json:"errorText"`
		}
		if json.Unmarshal(params, &p) != nil {
			return Entry{}, false
		}
		return Entry{Kind: "failed", Text: p.ErrorText, ID: p.RequestID}, true
	}
	return Entry{}, false
}

// FoundBrowser is a browser that answered on a debug port during a scan.
type FoundBrowser struct {
	URL     string `json:"url"`
	Browser string `json:"browser"`
}

// ScanLocal checks the given loopback ports at once and returns the ones that answer as a browser. Each check has
// its own short timeout, so the whole scan takes about as long as the slowest single port.
func ScanLocal(ctx context.Context, ports []int) []FoundBrowser {
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := []FoundBrowser{}
	for _, port := range ports {
		wg.Add(1)
		go func(port int) {
			defer wg.Done()
			ep := Endpoint{Name: fmt.Sprintf("port %d", port), URL: fmt.Sprintf("http://127.0.0.1:%d", port)}
			cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer cancel()
			st := CheckEndpoint(cctx, ep)
			if st.Reachable {
				mu.Lock()
				out = append(out, FoundBrowser{URL: ep.URL, Browser: st.Browser})
				mu.Unlock()
			}
		}(port)
	}
	wg.Wait()
	// Keep the port order, so the list is stable between scans.
	sort.Slice(out, func(i, j int) bool { return out[i].URL < out[j].URL })
	return out
}

// DefaultScanPorts are the debug ports Chrome and Edge usually use.
func DefaultScanPorts() []int {
	ports := []int{}
	for p := 9222; p <= 9230; p++ {
		ports = append(ports, p)
	}
	return ports
}
