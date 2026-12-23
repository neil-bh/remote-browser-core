package rbv

// The journey watcher against a real headless Chromium. Skipped unless RBV_E2E_CHROME names a Chromium binary:
//
//	RBV_E2E_CHROME=/path/to/chrome go test -run JourneyLive -v ./internal/rbv

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestJourneyLiveChromium(t *testing.T) {
	chrome := os.Getenv("RBV_E2E_CHROME")
	if chrome == "" {
		t.Skip("RBV_E2E_CHROME not set")
	}
	mux := http.NewServeMux()
	page := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, body)
		}
	}
	mux.HandleFunc("/", page(`<title>Start</title><a id=a href="/about" target=_blank>about</a>`))
	mux.HandleFunc("/about", page(`<title>About us</title>about`))
	mux.HandleFunc("/login", page(`<title>Sign in</title><form method=post action="/welcome"><input name=u value=alice><input type=password name=p id=p><button id=b>Sign in</button></form>`))
	mux.HandleFunc("/jslogin", page(`<title>JS sign in</title><input type=password id=p><button id=b onclick="fetch('/api/session',{method:'POST',body:JSON.stringify({user:'n',secret_code:document.getElementById('p').value})})">Go</button>`))
	mux.HandleFunc("/api/session", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "{}") })
	mux.HandleFunc("/welcome", page(`<title>Welcome</title>hi`))
	mux.HandleFunc("/redir", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/landing?code=XYZ", http.StatusFound)
	})
	mux.HandleFunc("/landing", page(`<title>Landing</title>landed`))
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="report.pdf"`)
		fmt.Fprint(w, strings.Repeat("x", 2000))
	})
	site := httptest.NewServer(mux)
	defer site.Close()

	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	dl := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	br := exec.CommandContext(ctx, chrome, "--headless=new", "--no-sandbox", "--no-proxy-server", fmt.Sprintf("--remote-debugging-port=%d", port),
		"--remote-allow-origins=*", "--user-data-dir="+t.TempDir(), site.URL+"/")
	br.Env = append(os.Environ(), "HOME="+dl) // downloads land in a temp folder, not the real ~/Downloads
	if err := br.Start(); err != nil {
		t.Fatal(err)
	}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	var tab Tab
	for i := 0; i < 120; i++ { // a cold headless Chromium can take a while to load its first page
		if tabs, err := ListTabs(ctx, endpoint); err == nil && len(tabs) > 0 && tabs[0].Title == "Start" {
			tab = tabs[0]
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	if tab.WSURL == "" {
		t.Fatal("chromium did not load the start page")
	}

	rec := &jrec{}
	j := &Journey{Emit: rec.add, Settle: 500 * time.Millisecond}
	wctx, wcancel := context.WithCancel(ctx)
	werr := make(chan error, 1)
	go func() { werr <- WatchBrowser(wctx, port, j.Handle) }()
	time.Sleep(1500 * time.Millisecond)

	run := func(js string, wait time.Duration) {
		t.Helper()
		ectx, ecancel := context.WithTimeout(ctx, 10*time.Second)
		defer ecancel()
		if _, err := Evaluate(ectx, tab.WSURL, js); err != nil && !strings.Contains(err.Error(), "closed") {
			t.Logf("evaluate %q: %v", js, err)
		}
		time.Sleep(wait)
	}
	run(`document.getElementById('a').click()`, 2*time.Second)                                               // a link in a new tab
	run(`location.href='/login'`, 2*time.Second)                                                             // within the site
	run(`document.getElementById('p').value='hunter2'; document.getElementById('b').click()`, 2*time.Second) // a form sign-in
	run(`location.href='/jslogin'`, 2*time.Second)
	run(`document.getElementById('p').value='x'; document.getElementById('b').click()`, 2*time.Second) // a script sign-in
	run(`location.href='/redir'`, 2*time.Second)                                                       // a redirect: one step
	run(`location.href='/file'`, 3*time.Second)                                                        // a download
	if tabs, err := ListTabs(ctx, endpoint); err == nil {
		for _, x := range tabs {
			if strings.Contains(x.URL, "/about") {
				_ = CloseTab(ctx, endpoint, x.ID)
			}
		}
	}
	time.Sleep(1500 * time.Millisecond)
	wcancel()
	<-werr

	got := rec.latest()
	for _, e := range got {
		t.Logf("%-15s %-40s tab %d  %s  %q", e.Kind, e.Text, e.Tab, e.URL, e.Title)
	}
	all := texts(got)
	for _, want := range []string{
		"*you opened a link in a new tab",
		"you opened a page on 127.0.0.1",
		"*you submitted a sign-in on 127.0.0.1",
		"*you downloaded report.pdf from 127.0.0.1",
		"*you closed a tab",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
	if n := strings.Count(all, "submitted a sign-in"); n != 2 {
		t.Errorf("want 2 sign-ins (form and script), got %d", n)
	}
	for _, e := range got {
		if strings.Contains(e.URL, "/redir") {
			t.Errorf("the redirect hop was listed: %+v", e)
		}
		if strings.Contains(e.URL, "XYZ") || strings.Contains(e.URL, "hunter2") {
			t.Errorf("a secret was kept: %+v", e)
		}
	}
}
