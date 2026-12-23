//go:build e2e

package main

// End to end, on Linux: the real rbv (server/) drives a real headless Chromium through the app's relay and
// permission gate, exactly as it would through the tunnel. Run:
//
//	RBV_E2E_CHROME=/path/to/chrome CGO_ENABLED=0 go test -tags 'purego e2e' -run E2E -v .

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	rb "rbvcontrol/internal/rbv"
)

func TestE2EPermissionWithRealRbv(t *testing.T) {
	chrome := os.Getenv("RBV_E2E_CHROME")
	if chrome == "" {
		t.Skip("RBV_E2E_CHROME not set")
	}
	rbvBin, _ := filepath.Abs("../server/bin/rbv")
	port := freePort(t)
	prof := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	br := exec.CommandContext(ctx, chrome, "--headless=new", "--no-sandbox", "--no-proxy-server", fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-allow-origins=*", "--user-data-dir="+prof, "data:text/html,<title>E2E</title><h1>hello from the laptop</h1>")
	if err := br.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 150; i++ {
		if c, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			c.Close()
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	_, ssh := fakeServer(t)
	s := newTestService(t, ssh, port)
	r := s.ensureRelay(port)
	out := filepath.Join(t.TempDir(), "shot.png")
	sock := filepath.Join(t.TempDir(), "rbvd.sock")
	rbv := func(wait string, daemon bool, args ...string) (string, int) {
		cmd := exec.Command(rbvBin, args...)
		cmd.Env = append(os.Environ(), fmt.Sprintf("RBV_PORT=%d", r.Port()), "RBV_ASK_WAIT="+wait, "RBV_DAEMON_SOCK="+sock)
		if !daemon {
			cmd.Env = append(cmd.Env, "RBV_NO_DAEMON=1")
		}
		b, err := cmd.CombinedOutput()
		code := 0
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		return string(b), code
	}

	// 1. The agent asks; the user allows; the screenshot is taken
	done := make(chan struct{})
	var o string
	var code int
	go func() { o, code = rbv("30", false, "shot", "--out", out); close(done) }()
	var p *AccessRequest
	for i := 0; i < 100 && p == nil; i++ {
		time.Sleep(100 * time.Millisecond)
		p = s.GetAccess().Pending
	}
	if p == nil {
		t.Fatal("no prompt appeared")
	}
	t.Logf("prompt: the agent wants to %s", p.What)
	s.AnswerAccess(p.ID, "while")
	<-done
	if code != 0 || !strings.Contains(o, "Waiting for") || !strings.Contains(o, "shot ->") {
		t.Fatalf("rbv shot: exit %d\n%s", code, o)
	}
	if st, err := os.Stat(out); err != nil || st.Size() < 1000 {
		t.Fatalf("no screenshot: %v", err)
	}

	// 2. while allowed: no prompt, works straight away, and is listed
	o, code = rbv("5", false, "eval", "document.querySelector('h1').textContent")
	if code != 0 || !strings.Contains(o, "hello from the laptop") || strings.Contains(o, "Waiting") {
		t.Fatalf("rbv eval while allowed: exit %d\n%s", code, o)
	}

	// 2b. the journey: the agent's goto is credited to the agent; a move made at the laptop a while later, to "you";
	// and the agent can read the list with rbv journey
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "<title>Page %s</title>%s", r.URL.Path, r.URL.Path)
	}))
	defer site.Close()
	if o, code = rbv("5", false, "goto", site.URL+"/by-agent"); code != 0 {
		t.Fatalf("rbv goto: %d\n%s", code, o)
	}
	time.Sleep(9 * time.Second) // past the window in which page moves are credited to the agent
	if tabs, err := rb.ListTabs(context.Background(), fmt.Sprintf("http://127.0.0.1:%d", port)); err == nil && len(tabs) > 0 {
		_, _ = rb.Evaluate(context.Background(), tabs[0].WSURL, "location.href='"+site.URL+"/by-you'") // straight to the browser, as a person would
	}
	time.Sleep(3 * time.Second)
	var byAgent, byYou bool
	for _, e := range s.GetJourney() {
		t.Logf("  journey: %-6s %-30s %s", e.Who, e.Text, e.URL)
		byAgent = byAgent || (e.Who == "agent" && strings.HasSuffix(e.URL, "/by-agent"))
		byYou = byYou || (e.Who == "you" && strings.HasSuffix(e.URL, "/by-you"))
	}
	if !byAgent || !byYou {
		t.Fatalf("journey attribution: agent=%v you=%v", byAgent, byYou)
	}
	if o, code = rbv("5", false, "journey"); code != 0 || !strings.Contains(o, "went to 127.0.0.1") || !strings.Contains(o, "/by-you") {
		t.Fatalf("rbv journey: %d\n%s", code, o)
	}

	// 3. through the warm daemon too; then Stop cuts it and the next command must ask again
	if o, code = rbv("5", true, "pages"); code != 0 {
		t.Fatalf("daemon pages: %d\n%s", code, o)
	}
	s.StopAgent()
	o, code = rbv("3", true, "shot", "--out", out)
	if code != 6 || !strings.Contains(o, "no answer") {
		t.Fatalf("after Stop, expected a refusal with exit 6: %d\n%s", code, o)
	}
	s.AnswerAccess("", "deny") // clear the lapsed request
	rbv("1", true, "daemon", "stop")

	// 4. "Not now" is reported at once
	s.acc.mu.Lock()
	s.acc.pending, s.acc.deniedUntil = nil, time.Now().Add(time.Minute)
	s.acc.mu.Unlock()
	if o, code = rbv("30", false, "pages"); code != 6 || !strings.Contains(o, "declined") {
		t.Fatalf("denied: %d\n%s", code, o)
	}

	// 5. off
	s.SetAccessMode("off")
	if o, code = rbv("30", false, "pages"); code != 6 || !strings.Contains(o, "switched OFF") {
		t.Fatalf("off: %d\n%s", code, o)
	}

	// 6. the server's status check still sees the browser and the app's state, and never prompts
	cmd := exec.Command(rbvBin, "tunnel", "status")
	cmd.Env = append(os.Environ(), fmt.Sprintf("RBV_PORT=%d", r.Port()))
	b, _ := cmd.CombinedOutput()
	if !strings.Contains(string(b), "UP") || !strings.Contains(string(b), "switched OFF") || s.GetAccess().Pending != nil {
		t.Fatalf("tunnel status: %s", b)
	}
	for _, a := range s.GetActivity() {
		t.Logf("  %s  %-6s %s %s", a.At.Format("15:04:05"), a.Kind, a.Text, a.Detail)
	}
}

// The Home live view against a real Chromium: a JPEG of the most recently used page, scaled to the width asked for,
// and a chosen page when one is picked.
func TestE2ELivePreview(t *testing.T) {
	chrome := os.Getenv("RBV_E2E_CHROME")
	if chrome == "" {
		t.Skip("RBV_E2E_CHROME not set")
	}
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prof, _ := os.MkdirTemp("", "rbv-preview-")
	defer os.RemoveAll(prof) // not t.TempDir: Chromium may still be writing to it as the test ends
	br := exec.CommandContext(ctx, chrome, "--headless=new", "--no-sandbox", "--no-proxy-server", fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-allow-origins=*", "--user-data-dir="+prof, "--window-size=1280,800", "data:text/html,<title>First</title><h1>one</h1>")
	if err := br.Start(); err != nil {
		t.Fatal(err)
	}
	_, ssh := fakeServer(t)
	s := newTestService(t, ssh, port)
	var lp LivePreview
	for i := 0; i < 150; i++ {
		if lp = s.GetLivePreview("", 640); lp.Image != "" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !lp.Running || lp.Tab == nil || !strings.HasPrefix(lp.Image, "data:image/jpeg;base64,/9j/") {
		t.Fatalf("first preview: running=%v tab=%v err=%q img=%.40q", lp.Running, lp.Tab, lp.Error, lp.Image)
	}
	// a second tab opened later is the most recently used one, so the live view follows it
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, "<title>Second</title><h1>two</h1>")
	}))
	defer site.Close()
	if _, err := rb.NewTab(context.Background(), fmt.Sprintf("http://127.0.0.1:%d", port), site.URL, false); err != nil {
		t.Fatal(err)
	}
	var second LivePreview
	for i := 0; i < 50; i++ {
		second = s.GetLivePreview("", 640)
		if second.Tab != nil && second.Tab.Title == "Second" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if second.Tab == nil || second.Tab.Title != "Second" || len(second.Tabs) != 2 {
		t.Fatalf("the newest tab is not first: %+v", second.Tabs)
	}
	// pinned to the first page
	first := s.GetLivePreview(lp.Tab.ID, 640)
	if first.Tab == nil || first.Tab.ID != lp.Tab.ID || first.Image == "" {
		t.Fatalf("pinned preview: %+v %q", first.Tab, first.Error)
	}
	cancel()
	_ = br.Wait()
	if gone := s.GetLivePreview("", 640); gone.Running || gone.Error == "" {
		t.Fatalf("closed browser: %+v", gone)
	}
}

// The live stream against a real Chromium: a still picture at once, then screencast frames while the page changes, no
// faster than the rate chosen, and nothing once it is stopped.
func TestE2ELiveStream(t *testing.T) {
	chrome := os.Getenv("RBV_E2E_CHROME")
	if chrome == "" {
		t.Skip("RBV_E2E_CHROME not set")
	}
	port := freePort(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	prof, _ := os.MkdirTemp("", "rbv-live-")
	defer os.RemoveAll(prof)
	// a page that changes ten times a second
	page := `data:text/html,<title>Ticker</title><h1 id=t>0</h1><script>let n=0;setInterval(()=>{document.getElementById('t').textContent=++n},100)</script>`
	br := exec.CommandContext(ctx, chrome, "--headless=new", "--no-sandbox", "--no-proxy-server", fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-allow-origins=*", "--user-data-dir="+prof, "--window-size=1024,700", page)
	if err := br.Start(); err != nil {
		t.Fatal(err)
	}
	_, ssh := fakeServer(t)
	s := newTestService(t, ssh, port)
	var mu sync.Mutex
	var frames []LiveFrame
	var states []LiveState
	s.emit = func(name string, data ...any) {
		mu.Lock()
		defer mu.Unlock()
		switch v := data[0].(type) {
		case LiveFrame:
			frames = append(frames, v)
		case LiveState:
			states = append(states, v)
		}
	}
	for i := 0; i < 150; i++ {
		if s.RBVBrowser().Running {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	s.cfg.Connection.LiveFPS = 2
	s.StartLive("", 480)
	time.Sleep(5 * time.Second)
	s.StopLive()
	time.Sleep(500 * time.Millisecond)
	mu.Lock()
	n := len(frames)
	got := append([]LiveFrame(nil), frames...)
	st := append([]LiveState(nil), states...)
	mu.Unlock()
	if len(st) == 0 || !st[len(st)-1].Running || st[len(st)-1].Tab == nil || st[len(st)-1].Tab.Title != "Ticker" {
		t.Fatalf("live state: %+v", st)
	}
	// about 2 a second for ~5 s, plus the first still picture: well under the page's 10 changes a second
	if n < 5 || n > 14 {
		t.Fatalf("%d frames in 5 s at 2 a second", n)
	}
	for _, f := range got {
		if !strings.HasPrefix(f.Image, "data:image/jpeg;base64,/9j/") {
			t.Fatalf("not a JPEG: %.40q", f.Image)
		}
	}
	time.Sleep(1500 * time.Millisecond)
	mu.Lock()
	after := len(frames)
	mu.Unlock()
	if after != n {
		t.Fatalf("frames kept coming after StopLive: %d then %d", n, after)
	}
	t.Logf("%d frames in 5 s at 2/s; widths %d", n, got[len(got)-1].Width)
}
