package rbv

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNormalizeURLAcceptsWebAddressesOnly(t *testing.T) {
	ok := map[string]string{
		"google.com":               "https://google.com",
		"  https://youtube.com/x ": "https://youtube.com/x",
		"http://127.0.0.1:8080/a":  "http://127.0.0.1:8080/a",
	}
	for in, want := range ok {
		got, err := NormalizeURL(in)
		if err != nil || got != want {
			t.Errorf("NormalizeURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", "javascript:alert(1)", "file:///C:/Windows/win.ini", "chrome://settings", "https://"} {
		if got, err := NormalizeURL(bad); err == nil {
			t.Errorf("NormalizeURL(%q) = %q; want an error", bad, got)
		}
	}
}

func TestFindBrowserPrefersEdgeInProgramFilesX86(t *testing.T) {
	env := map[string]string{
		"ProgramFiles(x86)": `C:\Program Files (x86)`,
		"ProgramFiles":      `C:\Program Files`,
		"LocalAppData":      `C:\Users\alice\AppData\Local`,
	}
	getenv := func(k string) string { return env[k] }
	onlyChromeInLocal := func(p string) bool { return strings.HasPrefix(p, `C:\Users\alice\AppData\Local\`) }
	if _, err := FindBrowser(getenv, onlyChromeInLocal); err != nil {
		t.Fatalf("expected Chrome in LocalAppData to be found: %v", err)
	}
	edgeX86 := `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`
	got, err := FindBrowser(getenv, func(p string) bool { return p == edgeX86 || strings.Contains(p, "Chrome") })
	if err != nil || got != edgeX86 {
		t.Errorf("FindBrowser = %q, %v; want Edge (x86) first", got, err)
	}
	if _, err := FindBrowser(getenv, func(string) bool { return false }); err == nil {
		t.Error("expected an error when nothing is installed")
	}
}

func TestLaunchArgsKeepPortProfileAndStartPage(t *testing.T) {
	args := LaunchArgs(BuiltInPort, `C:\Users\alice\AppData\Roaming\rbv-control\browser-profile`, "https://google.com", true)
	joined := strings.Join(args, " ")
	for _, want := range []string{"--remote-debugging-port=9223", `--user-data-dir=C:\Users\alice\AppData\Roaming\rbv-control\browser-profile`, "--no-first-run", "--disable-sync", "https://google.com"} {
		if !strings.Contains(joined, want) {
			t.Errorf("launch args %q missing %q", joined, want)
		}
	}
	if args[len(args)-1] != "https://google.com" {
		t.Errorf("start page should be last, got %q", args[len(args)-1])
	}
	if !strings.Contains(joined, "--start-minimized") {
		t.Error("minimised launch must pass --start-minimized")
	}
	plain := strings.Join(LaunchArgs(BuiltInPort, `C:\p`, "about:blank", false), " ")
	if strings.Contains(plain, "--start-minimized") {
		t.Error("a normal launch must not minimise")
	}
}

func TestBuiltInEndpointIsLoopbackAndValid(t *testing.T) {
	ep := BuiltInEndpoint()
	if ep.Name != BuiltInName || ep.URL != "http://127.0.0.1:9223" {
		t.Errorf("built-in endpoint = %+v", ep)
	}
	if err := ValidateEndpointURL(ep.URL); err != nil {
		t.Errorf("built-in endpoint refused: %v", err)
	}
}

// fakeBrowser answers the three things NewTab uses: /json/version (with a control-connection address), the browser
// websocket (which must receive Target.createTarget with background set), and /json/list (which then shows the tab).
func fakeBrowser(t *testing.T, gotBackground *bool, gotURL *string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/json/version":
			w.Write([]byte(`{"Browser":"Edg/156","webSocketDebuggerUrl":"ws://` + r.Host + `/devtools/browser/X"}`))
		case r.URL.Path == "/json/list":
			w.Write([]byte(`[{"id":"T1","type":"page","title":"","url":"https://google.com/","webSocketDebuggerUrl":"ws://` + r.Host + `/devtools/page/T1"}]`))
		case strings.HasPrefix(r.URL.Path, "/devtools/browser/"):
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Error("no hijack")
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+wsAccept(r.Header.Get("Sec-WebSocket-Key"))+"\r\n\r\n")
			req, err := readClientFrame(rw.Reader)
			if err != nil {
				t.Error(err)
				return
			}
			var got struct {
				ID     int    `json:"id"`
				Method string `json:"method"`
				Params struct {
					URL        string `json:"url"`
					Background bool   `json:"background"`
				} `json:"params"`
			}
			json.Unmarshal(req, &got)
			if got.Method != "Target.createTarget" {
				t.Errorf("method = %s, want Target.createTarget", got.Method)
			}
			*gotBackground, *gotURL = got.Params.Background, got.Params.URL
			reply, _ := json.Marshal(map[string]any{"id": got.ID, "result": map[string]string{"targetId": "T1"}})
			writeServerFrame(conn, 0x1, reply)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestNewTabIsCreatedInTheBackground(t *testing.T) {
	var background bool
	var sentURL string
	srv := fakeBrowser(t, &background, &sentURL)
	defer srv.Close()

	tab, err := NewTab(context.Background(), srv.URL, "google.com", true)
	if err != nil {
		t.Fatalf("NewTab: %v", err)
	}
	if !background {
		t.Error("the tab must be created in the background, so the browser is not brought forward")
	}
	if sentURL != "https://google.com" {
		t.Errorf("address sent = %q", sentURL)
	}
	if tab.ID != "T1" || tab.WSURL == "" {
		t.Errorf("tab = %+v", tab)
	}
}

func TestNewTabRefusesBadAddressesAndRemoteEndpoints(t *testing.T) {
	if _, err := NewTab(context.Background(), "http://127.0.0.1:9223", "javascript:alert(1)", true); err == nil {
		t.Error("a javascript: address must not be opened")
	}
	if _, err := NewTab(context.Background(), "http://example.com:9223", "https://google.com", true); err == nil {
		t.Error("a non-loopback endpoint must be refused")
	}
}
