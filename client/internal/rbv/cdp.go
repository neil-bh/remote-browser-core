package rbv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Tab is one page the browser has open, as the CDP target list reports it.
type Tab struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	URL   string `json:"url"`
	WSURL string `json:"wsUrl"`
}

// Version is the part of /json/version the app shows: which browser answered.
type Version struct {
	Browser string `json:"Browser"`
}

// ParseTargets reads a CDP /json/list body and keeps only real pages (not workers, devtools or
// service workers). The order from the browser is kept.
func ParseTargets(data []byte) ([]Tab, error) {
	var raw []struct {
		ID    string `json:"id"`
		Type  string `json:"type"`
		Title string `json:"title"`
		URL   string `json:"url"`
		WS    string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("target list is not JSON: %w", err)
	}
	tabs := []Tab{}
	for _, t := range raw {
		if t.Type != "page" {
			continue
		}
		tabs = append(tabs, Tab{ID: t.ID, Title: t.Title, URL: t.URL, WSURL: t.WS})
	}
	return tabs, nil
}

// getJSON fetches base+path with a short timeout and returns the body, capped at 4 MiB.
func getJSON(ctx context.Context, base, path string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+path, nil)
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

// ListTabs returns the open pages of the browser behind a CDP endpoint such as http://127.0.0.1:9222.
func ListTabs(ctx context.Context, endpoint string) ([]Tab, error) {
	if err := ValidateEndpointURL(endpoint); err != nil {
		return nil, err
	}
	body, err := getJSON(ctx, endpoint, "/json/list")
	if err != nil {
		return nil, err
	}
	return ParseTargets(body)
}

// Screenshot asks one page for a PNG (the part you can see) through the CDP websocket and returns it base64-encoded.
func Screenshot(ctx context.Context, wsURL string) (string, error) {
	return Capture(ctx, wsURL, false)
}

// Capture takes a PNG of one page, base64-encoded. With full set, the whole page is captured (every part, not just the
// visible part), which needs the page's layout size from CDP. It only talks to loopback, the same rule the rbv CLI follows.
func Capture(ctx context.Context, wsURL string, full bool) (string, error) {
	send, done, err := cdpDial(ctx, wsURL)
	if err != nil {
		return "", err
	}
	defer done()

	// A background tab is often not drawn, so a capture waits for it and times out. Focus emulation makes the page
	// render as if it were in front, WITHOUT bringing the tab forward in the user's browser. It lasts only for this
	// socket: the browser drops it when the connection closes. If it is refused, the capture is still tried.
	_, _ = send("Emulation.setFocusEmulationEnabled", map[string]any{"enabled": true})

	params := map[string]any{"format": "png"}
	if full {
		if res, err := send("Page.getLayoutMetrics", map[string]any{}); err == nil {
			var m struct {
				Size struct {
					Width  float64 `json:"width"`
					Height float64 `json:"height"`
				} `json:"cssContentSize"`
			}
			if json.Unmarshal(res, &m) == nil && m.Size.Width > 0 && m.Size.Height > 0 {
				params["captureBeyondViewport"] = true
				params["clip"] = map[string]any{"x": 0, "y": 0, "width": m.Size.Width, "height": m.Size.Height, "scale": 1}
			}
		}
	}

	result, err := send("Page.captureScreenshot", params)
	if err != nil {
		return "", fmt.Errorf("browser refused the screenshot: %w", err)
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(result, &shot); err != nil {
		return "", err
	}
	if shot.Data == "" {
		return "", errors.New("browser returned an empty screenshot")
	}
	return shot.Data, nil
}

// CapturePreview takes a small JPEG of the part of a page you can see, scaled down to at most maxWidth pixels wide, for
// the live view on Home: light enough to repeat every couple of seconds. quality is 1..100.
func CapturePreview(ctx context.Context, wsURL string, maxWidth, quality int) (string, error) {
	send, done, err := cdpDial(ctx, wsURL)
	if err != nil {
		return "", err
	}
	defer done()
	// No focus emulation here (unlike Capture): switched on and off every couple of seconds it would send the page
	// focus and blur events while the user is elsewhere. The tab in use is drawn anyway.
	params := map[string]any{"format": "jpeg", "quality": quality, "optimizeForSpeed": true}
	if res, err := send("Page.getLayoutMetrics", map[string]any{}); err == nil {
		if clip, ok := previewClip(res, maxWidth); ok {
			params["clip"] = clip
		}
	}
	result, err := send("Page.captureScreenshot", params)
	if err != nil {
		return "", fmt.Errorf("browser refused the screenshot: %w", err)
	}
	var shot struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(result, &shot); err != nil {
		return "", err
	}
	if shot.Data == "" {
		return "", errors.New("browser returned an empty screenshot")
	}
	return shot.Data, nil
}

// previewClip is the visible viewport (in page coordinates) with the scale that makes it at most maxWidth pixels wide.
func previewClip(layout []byte, maxWidth int) (map[string]any, bool) {
	var m struct {
		V struct {
			PageX, PageY float64
			ClientWidth  float64 `json:"clientWidth"`
			ClientHeight float64 `json:"clientHeight"`
		} `json:"cssVisualViewport"`
	}
	if json.Unmarshal(layout, &m) != nil || m.V.ClientWidth <= 0 || m.V.ClientHeight <= 0 {
		return nil, false
	}
	scale := 1.0
	if maxWidth > 0 && m.V.ClientWidth > float64(maxWidth) {
		scale = float64(maxWidth) / m.V.ClientWidth
	}
	return map[string]any{"x": m.V.PageX, "y": m.V.PageY, "width": m.V.ClientWidth, "height": m.V.ClientHeight, "scale": scale}, true
}

// ValidateLoopbackWS accepts only ws:// URLs whose host is loopback.
func ValidateLoopbackWS(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "ws" {
		return fmt.Errorf("websocket must be ws://, got %q", u.Scheme)
	}
	return requireLoopback(u.Hostname())
}

func requireLoopback(host string) error {
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("%q is not a loopback address", host)
	}
	return nil
}
