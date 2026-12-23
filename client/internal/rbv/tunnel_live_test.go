//go:build livessh

package rbv

// A real-ssh check of the tunnel supervisor, against a throwaway sshd (see README "Testing"). Run with:
//   RBV_LIVE_SSH=<ssh wrapper that adds -F config> RBV_LIVE_HOST=<host alias> go test -tags livessh -run Live ./internal/rbv
// It proves the parts a fake cannot: that real OpenSSH -v output is classified correctly (forward up, the far end
// opening a connection, a busy port), and that a CDP request really travels through the forward.

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestLiveTunnelThroughRealSSH(t *testing.T) {
	ssh, host := os.Getenv("RBV_LIVE_SSH"), os.Getenv("RBV_LIVE_HOST")
	if ssh == "" || host == "" {
		t.Skip("RBV_LIVE_SSH / RBV_LIVE_HOST not set")
	}
	// A fake browser on the "laptop" side.
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"Browser":"Edg/live-test"}`)
	})}
	go srv.Serve(ln)
	defer srv.Close()
	local := ln.Addr().(*net.TCPAddr).Port
	pl, _ := net.Listen("tcp", "127.0.0.1:0")
	remote := pl.Addr().(*net.TCPAddr).Port
	pl.Close()

	c := testConn()
	c.Host, c.LocalPort, c.RemotePort, c.RetrySecs = host, local, remote, 1
	var opens atomic.Int32
	var lines []string
	tn := NewTunnel()
	states := make(chan string, 50)
	tn.OnStatus = func(s TunnelStatus) { states <- s.State }
	tn.OnLine = func(k SSHLine, l string) {
		lines = append(lines, l)
		if k == LineServerOpened {
			opens.Add(1)
		}
	}
	if err := tn.Start(c, ssh); err != nil {
		t.Fatal(err)
	}
	defer tn.Stop()
	waitState(t, states, TunUp)

	// The "server" side asks the forwarded port, exactly as rbv would.
	resp, err := http.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", remote))
	if err != nil {
		t.Fatalf("request through the tunnel failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "live-test") {
		t.Fatalf("wrong answer through the tunnel: %s", body)
	}
	time.Sleep(500 * time.Millisecond)
	if opens.Load() < 1 {
		t.Fatalf("the far end's connection was not noticed; ssh said:\n%s", strings.Join(lines, "\n"))
	}
	t.Logf("tunnel up, request carried, %d far-end connection(s) seen", opens.Load())
	tn.Stop()

	// Through the app's byte-counting relay (what the traffic animation reads).
	relay, err := NewRelay(local)
	if err != nil {
		t.Fatal(err)
	}
	defer relay.Close()
	sm := relay.Sampler()
	cr := c
	cr.ViaPort = relay.Port()
	tr := NewTunnel()
	str := make(chan string, 50)
	tr.OnStatus = func(s TunnelStatus) { str <- s.State }
	if err := tr.Start(cr, ssh); err != nil {
		t.Fatal(err)
	}
	waitState(t, str, TunUp)
	resp, err = http.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", remote))
	if err != nil {
		t.Fatalf("request through tunnel+relay failed: %v", err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	time.Sleep(300 * time.Millisecond)
	sample := sm.Sample()
	if !strings.Contains(string(body), "live-test") || sample.SumServer < int64(len(body)) || sample.SumBrowser == 0 || sample.Total < 1 {
		t.Fatalf("relay leg: body %q, sample %+v", body, sample)
	}
	t.Logf("relay counted %d B to the browser, %d B back, %d connection(s)", sample.SumBrowser, sample.SumServer, sample.Total)
	tr.Stop()

	// Busy: something else already listens on the remote port.
	hold, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", remote))
	if err != nil {
		t.Fatal(err)
	}
	defer hold.Close()
	if hold6, err := net.Listen("tcp", fmt.Sprintf("[::1]:%d", remote)); err == nil { // sshd binds both, like a real stale forward
		defer hold6.Close()
	}
	var asked atomic.Int32
	tn2 := NewTunnel()
	st2 := make(chan string, 50)
	tn2.OnStatus = func(s TunnelStatus) { st2 <- s.State }
	tn2.OnBusy = func(context.Context) BusyVerdict { asked.Add(1); return BusyCovered }
	tn2.Sleep = func(ctx context.Context, d time.Duration) bool { <-ctx.Done(); return false }
	_ = tn2.Start(c, ssh)
	defer tn2.Stop()
	waitState(t, st2, TunCovered)
	if asked.Load() != 1 {
		t.Fatalf("busy port not detected from real ssh output")
	}
}

func waitState(t *testing.T, ch chan string, want string) {
	t.Helper()
	deadline := time.After(20 * time.Second)
	for {
		select {
		case s := <-ch:
			if s == want {
				return
			}
			if s == TunNeedsFix {
				t.Fatalf("needs-fix while waiting for %s", want)
			}
		case <-deadline:
			t.Fatalf("never reached %s", want)
		}
	}
}
