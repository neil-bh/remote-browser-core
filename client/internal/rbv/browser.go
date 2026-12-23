package rbv

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// The browser the app runs itself. It is a normal Edge or Chrome, started with its own profile folder and a debug
// port. Chrome and Edge refuse a debug port on the default profile, so the profile is always the app's own.
const (
	BuiltInName = "Built-in browser"
	BuiltInPort = 9223
)

// BuiltInEndpoint is the CDP endpoint of the browser the app launches. It is an ordinary endpoint once added, so the
// tab list, the screenshot and the reachability check all work on it unchanged.
func BuiltInEndpoint() Endpoint {
	return Endpoint{Name: BuiltInName, URL: fmt.Sprintf("http://127.0.0.1:%d", BuiltInPort)}
}

// NormalizeURL turns what someone types into an address: "google.com" becomes "https://google.com".
// Only web addresses are allowed. file:, javascript:, chrome: and anything else are refused.
func NormalizeURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("type an address first")
	}
	if !strings.Contains(s, "://") && !strings.HasPrefix(s, "about:") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("that is not an address: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("only http and https addresses can be opened (%q refused)", u.Scheme)
	}
	if u.Host == "" {
		return "", errors.New("the address has no site name")
	}
	return u.String(), nil
}

// BrowserCandidates lists where Edge or Chrome is installed on Windows, Edge first (it ships with Windows).
// env reads an environment variable, so tests can pass their own.
func BrowserCandidates(env func(string) string) []string {
	roots := []string{env("ProgramFiles(x86)"), env("ProgramFiles"), env("LocalAppData")}
	rels := []string{`Microsoft\Edge\Application\msedge.exe`, `Google\Chrome\Application\chrome.exe`}
	var out []string
	for _, rel := range rels {
		for _, root := range roots {
			if root != "" {
				out = append(out, root+`\`+rel)
			}
		}
	}
	return out
}

// FindBrowser returns the first installed browser. exists is injected so the search can be tested without Windows.
func FindBrowser(env func(string) string, exists func(string) bool) (string, error) {
	for _, p := range BrowserCandidates(env) {
		if exists(p) {
			return p, nil
		}
	}
	return "", errors.New("no Edge or Chrome found in the usual install folders")
}

// LaunchArgs are the command-line arguments that start the browser for the app: the debug port, the app's own
// profile, and no first-run pages. The start address is last. minimised adds Chromium's start-minimized switch; the
// window is also minimised over CDP once it answers (MinimiseBrowser), which does not depend on the switch.
func LaunchArgs(port int, profileDir, startURL string, minimised bool) []string {
	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-sync", // nothing is signed in or synced in the app's browser
	}
	if minimised {
		args = append(args, "--start-minimized")
	}
	return append(args, startURL)
}

// httpJSON sends a request to a loopback CDP endpoint and returns the body, with the same short timeout as getJSON.
func httpJSON(ctx context.Context, method, base, path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(base, "/")+path, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, path)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// NewTab opens a page in the browser behind endpoint. With background set (the default), the browser is NOT brought
// forward: the page is created on the browser's control connection with background set, so a minimised window stays
// minimised. The HTTP /json/new route always focuses, so it is not used. With background false, the new tab is
// activated, which brings the browser forward (the Options choice "a new tab does not bring the browser forward").
func NewTab(ctx context.Context, endpoint, rawURL string, background bool) (Tab, error) {
	if err := ValidateEndpointURL(endpoint); err != nil {
		return Tab{}, err
	}
	addr, err := NormalizeURL(rawURL)
	if err != nil {
		return Tab{}, err
	}
	ver, err := httpJSON(ctx, http.MethodGet, endpoint, "/json/version")
	if err != nil {
		return Tab{}, err
	}
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(ver, &v); err != nil || v.WS == "" {
		return Tab{}, errors.New("the browser did not say how to reach its control connection")
	}
	send, done, err := cdpDial(ctx, v.WS)
	if err != nil {
		return Tab{}, err
	}
	res, err := send("Target.createTarget", map[string]any{"url": addr, "background": background})
	if err != nil {
		done()
		return Tab{}, err
	}
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(res, &created); err != nil || created.TargetID == "" {
		done()
		return Tab{}, errors.New("the browser did not report the new tab")
	}
	if !background {
		_, _ = send("Target.activateTarget", map[string]any{"targetId": created.TargetID})
	}
	done()
	list, err := httpJSON(ctx, http.MethodGet, endpoint, "/json/list")
	if err != nil {
		return Tab{}, err
	}
	tabs, err := ParseTargets(list)
	if err != nil {
		return Tab{}, err
	}
	for _, t := range tabs {
		if t.ID == created.TargetID {
			return t, nil
		}
	}
	return Tab{ID: created.TargetID, URL: addr}, nil
}

// cdpDial opens one control websocket. send makes one request on it and waits for that request's own reply (events
// and other replies are skipped); done closes the socket. Ids count up from 1 on each socket.
func cdpDial(ctx context.Context, wsURL string) (send func(method string, params map[string]any) (json.RawMessage, error), done func(), err error) {
	if err := ValidateLoopbackWS(wsURL); err != nil {
		return nil, nil, err
	}
	c, err := dialWS(ctx, wsURL)
	if err != nil {
		return nil, nil, err
	}
	deadline := time.Now().Add(15 * time.Second)
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl
	}
	_ = c.conn.SetDeadline(deadline)
	id := 0
	send = func(method string, params map[string]any) (json.RawMessage, error) {
		id++
		want := id
		req, _ := json.Marshal(map[string]any{"id": want, "method": method, "params": params})
		if err := c.writeFrame(0x1, req); err != nil {
			return nil, err
		}
		for {
			msg, err := c.readMessage()
			if err != nil {
				return nil, err
			}
			var reply struct {
				ID     int             `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *struct {
					Message string `json:"message"`
				} `json:"error"`
			}
			if err := json.Unmarshal(msg, &reply); err != nil {
				return nil, err
			}
			if reply.ID != want {
				continue
			}
			if reply.Error != nil {
				return nil, fmt.Errorf("%s refused: %s", method, reply.Error.Message)
			}
			return reply.Result, nil
		}
	}
	return send, c.close, nil
}

// cdpOnce sends one CDP request on a fresh websocket and returns its result.
func cdpOnce(ctx context.Context, wsURL, method string, params map[string]any) (json.RawMessage, error) {
	send, done, err := cdpDial(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	defer done()
	return send(method, params)
}

// browserWS reads the browser-level control address from /json/version.
func browserWS(ctx context.Context, endpoint string) (string, error) {
	if err := ValidateEndpointURL(endpoint); err != nil {
		return "", err
	}
	body, err := httpJSON(ctx, http.MethodGet, endpoint, "/json/version")
	if err != nil {
		return "", err
	}
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.WS == "" {
		return "", errors.New("the browser did not say how to reach its control connection")
	}
	return v.WS, nil
}

// MinimiseBrowser minimises the window the browser behind endpoint shows its first page in, over CDP. It needs a page to
// find the window, so it reports an error if none is open yet; the caller may retry.
func MinimiseBrowser(ctx context.Context, endpoint string) error {
	tabs, err := ListTabs(ctx, endpoint)
	if err != nil {
		return err
	}
	if len(tabs) == 0 {
		return errors.New("no page to find the browser window yet")
	}
	ws, err := browserWS(ctx, endpoint)
	if err != nil {
		return err
	}
	send, done, err := cdpDial(ctx, ws)
	if err != nil {
		return err
	}
	defer done()
	res, err := send("Browser.getWindowForTarget", map[string]any{"targetId": tabs[0].ID})
	if err != nil {
		return err
	}
	var win struct {
		WindowID int `json:"windowId"`
	}
	if err := json.Unmarshal(res, &win); err != nil || win.WindowID == 0 {
		return errors.New("the browser did not report its window")
	}
	_, err = send("Browser.setWindowBounds", map[string]any{
		"windowId": win.WindowID,
		"bounds":   map[string]any{"windowState": "minimized"},
	})
	return err
}

// Navigate sends one page to a new address (the page keeps its tab).
func Navigate(ctx context.Context, wsURL, rawURL string) error {
	addr, err := NormalizeURL(rawURL)
	if err != nil {
		return err
	}
	_, err = cdpOnce(ctx, wsURL, "Page.navigate", map[string]any{"url": addr})
	return err
}

// CloseBrowser asks the browser behind endpoint to close itself. Browser.close sends no reply, so only the send
// has to succeed; the browser then drops the socket.
func CloseBrowser(ctx context.Context, endpoint string) error {
	if err := ValidateEndpointURL(endpoint); err != nil {
		return err
	}
	body, err := httpJSON(ctx, http.MethodGet, endpoint, "/json/version")
	if err != nil {
		return err
	}
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.WS == "" {
		return errors.New("the browser did not say how to reach it")
	}
	if err := ValidateLoopbackWS(v.WS); err != nil {
		return err
	}
	c, err := dialWS(ctx, v.WS)
	if err != nil {
		return err
	}
	defer c.close()
	req, _ := json.Marshal(map[string]any{"id": 1, "method": "Browser.close"})
	return c.writeFrame(0x1, bytes.Clone(req))
}
