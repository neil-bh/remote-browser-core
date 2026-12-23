package rbv

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeSSH writes a shell script that plays one scenario per run (run1, run2, ... then "default"), so the supervisor
// can be driven through drops, refusals and busy ports without a real server.
func fakeSSH(t *testing.T, runs ...string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is a shell script")
	}
	dir := t.TempDir()
	for i, r := range runs {
		name := "run" + string(rune('1'+i))
		if err := os.WriteFile(filepath.Join(dir, name), []byte(r+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(dir, "default"), []byte("sleep 30\n"), 0o644)
	script := `#!/bin/sh
D="` + dir + `"
n=$(cat "$D/count" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$D/count"
echo "$@" > "$D/args$n"
f="$D/run$n"; [ -f "$f" ] || f="$D/default"
. "$f"
`
	p := filepath.Join(dir, "ssh")
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

type recorder struct {
	mu     sync.Mutex
	states []string
	last   TunnelStatus
}

func (r *recorder) on(s TunnelStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.states) == 0 || r.states[len(r.states)-1] != s.State {
		r.states = append(r.states, s.State)
	}
	r.last = s
}

func (r *recorder) waitFor(t *testing.T, state string, n int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		c := 0
		for _, s := range r.states {
			if s == state {
				c++
			}
		}
		r.mu.Unlock()
		if c >= n {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	t.Fatalf("never reached %q x%d; states %v", state, n, r.states)
}

func quickTunnel(r *recorder) *Tunnel {
	tn := NewTunnel()
	tn.OnStatus = r.on
	tn.Sleep = func(ctx context.Context, d time.Duration) bool {
		select {
		case <-ctx.Done():
			return false
		case <-time.After(10 * time.Millisecond):
			return true
		}
	}
	return tn
}

const up = `echo "debug1: Authenticated to example-host ([192.0.2.10]:22) using \"publickey\"." >&2
echo "debug1: remote forward success for: listen 9222, connect 127.0.0.1:9222" >&2`

func TestTunnelComesUpDropsAndReconnects(t *testing.T) {
	ssh := fakeSSH(t,
		up+`
echo "debug1: client_request_forwarded_tcpip: listen localhost port 9222, originator 127.0.0.1 port 41000" >&2
sleep 0.3
echo "Connection reset by 192.0.2.10 port 22" >&2
exit 255`,
		up+"\nsleep 30")
	r := &recorder{}
	tn := quickTunnel(r)
	if err := tn.Start(testConn(), ssh); err != nil {
		t.Fatal(err)
	}
	defer tn.Stop()
	r.waitFor(t, TunUp, 2)
	st := tn.Status()
	if st.ServerOpens != 1 || st.LastServerAt.IsZero() {
		t.Fatalf("server connection not counted: %+v", st)
	}
	r.mu.Lock()
	got := strings.Join(r.states, ",")
	r.mu.Unlock()
	if !strings.HasPrefix(got, "connecting,up,retrying,connecting,up") {
		t.Fatalf("unexpected state sequence %s", got)
	}
}

func TestTunnelStopsOnAuthFailure(t *testing.T) {
	ssh := fakeSSH(t, `echo "alice@192.0.2.10: Permission denied (publickey)." >&2; exit 255`)
	r := &recorder{}
	tn := quickTunnel(r)
	_ = tn.Start(testConn(), ssh)
	r.waitFor(t, TunNeedsFix, 1)
	time.Sleep(50 * time.Millisecond)
	if tn.Running() {
		t.Fatal("still running after a key refusal; retrying cannot fix that")
	}
	if tn.Status().Fix == "" {
		t.Fatal("needs-fix without a fix")
	}
	tn.Stop() // harmless when already ended
}

func TestTunnelHealsAStaleForward(t *testing.T) {
	ssh := fakeSSH(t,
		`echo "Error: remote port forwarding failed for listen port 9222" >&2; exit 255`,
		up+"\nsleep 30")
	r := &recorder{}
	tn := quickTunnel(r)
	asked := 0
	tn.OnBusy = func(context.Context) BusyVerdict { asked++; return BusyHealed }
	_ = tn.Start(testConn(), ssh)
	defer tn.Stop()
	r.waitFor(t, TunUp, 1)
	if asked != 1 {
		t.Fatalf("OnBusy asked %d times", asked)
	}
}

func TestTunnelWaitsWhenAnotherSessionCarriesIt(t *testing.T) {
	ssh := fakeSSH(t, `echo "Error: remote port forwarding failed for listen port 9222" >&2; exit 255`)
	r := &recorder{}
	tn := quickTunnel(r)
	tn.Sleep = func(ctx context.Context, d time.Duration) bool { <-ctx.Done(); return false } // stay in the wait
	tn.OnBusy = func(context.Context) BusyVerdict { return BusyCovered }
	_ = tn.Start(testConn(), ssh)
	r.waitFor(t, TunCovered, 1)
	tn.Stop()
	if tn.Status().State != TunStopped {
		t.Fatalf("after Stop: %s", tn.Status().State)
	}
}

func TestTunnelStopEndsSSHPromptly(t *testing.T) {
	ssh := fakeSSH(t, up+"\nsleep 30")
	r := &recorder{}
	tn := quickTunnel(r)
	_ = tn.Start(testConn(), ssh)
	r.waitFor(t, TunUp, 1)
	start := time.Now()
	tn.Stop()
	if d := time.Since(start); d > 4*time.Second {
		t.Fatalf("Stop took %v", d)
	}
	if tn.Running() || tn.Status().PID != 0 {
		t.Fatalf("still running after Stop: %+v", tn.Status())
	}
}

func TestTunnelArgsAndValidation(t *testing.T) {
	c := testConn()
	c.SSHPort, c.IdentityFile = 2222, `C:\Users\n\.ssh\id_ed25519`
	args := strings.Join(TunnelArgs(c), " ")
	for _, want := range []string{"BatchMode=yes", "ExitOnForwardFailure=yes", "-R 9222:127.0.0.1:9222", "-p 2222", "-i C:", "-N"} {
		if !strings.Contains(args, want) {
			t.Errorf("tunnel args missing %q: %s", want, args)
		}
	}
	if !strings.HasSuffix(args, " alice@192.0.2.10") {
		t.Errorf("host must be last: %s", args)
	}
	rargs := strings.Join(RemoteArgs(c, "~/.local/bin/rbv tunnel status --json"), " ")
	if !strings.Contains(rargs, "ClearAllForwardings=yes") || strings.Contains(rargs, "-R ") {
		t.Errorf("remote checks must not forward: %s", rargs)
	}
	bad := []func(*ConnSettings){
		func(c *ConnSettings) { c.Host = "-oProxyCommand=calc" },
		func(c *ConnSettings) { c.Host = "alice@example-host; rm -rf /" },
		func(c *ConnSettings) { c.Host = "" },
		func(c *ConnSettings) { c.RemotePort = 0 },
		func(c *ConnSettings) { c.LocalPort = 70000 },
		func(c *ConnSettings) { c.IdentityFile = "-F evil" },
		func(c *ConnSettings) { c.RemoteRBV = "rbv; reboot" },
		func(c *ConnSettings) { c.KeepAliveSecs = 1 },
	}
	for i, f := range bad {
		c := testConn()
		f(&c)
		if ValidateConnSettings(c) == nil {
			t.Errorf("bad settings %d accepted: %+v", i, c)
		}
	}
	if err := ValidateConnSettings(testConn()); err != nil {
		t.Fatalf("defaults refused: %v", err)
	}
}

func TestClassifySSHLine(t *testing.T) {
	cases := map[string]SSHLine{
		"debug1: remote forward success for: listen 9222, connect 127.0.0.1:9222":                         LineForwardUp,
		"Warning: remote port forwarding failed for listen port 9222":                                     LineForwardBusy,
		"Error: remote port forwarding failed for listen port 9222":                                       LineForwardBusy,
		"debug1: client_request_forwarded_tcpip: listen localhost port 9222, originator 127.0.0.1 port 1": LineServerOpened,
		"alice@192.0.2.10: Permission denied (publickey,password).":                                       LineAuthFailed,
		"Host key verification failed.":                                                                   LineHostKey,
		"ssh: connect to host 192.0.2.10 port 22: Connection timed out":                                   LineNetwork,
		"ssh: Could not resolve hostname server: No such host is known.":                                  LineNetwork,
		"Timeout, server 192.0.2.10 not responding.":                                                      LineDropped,
		"debug1: Authenticated to 192.0.2.10 ([192.0.2.10]:22) using \"publickey\".":                      LineAuthenticated,
		"debug1: Connection established.":                                                                 LineConnected,
		"debug1: Reading configuration data C:\\Users\\n/.ssh/config":                                     LineDebug,
		"something else": LineOther,
	}
	for line, want := range cases {
		if got := ClassifySSHLine(line); got != want {
			t.Errorf("%q: got %d want %d", line, got, want)
		}
	}
}

// testConn is a new install's settings with the server's address filled in.
func testConn() ConnSettings {
	c := DefaultConnSettings()
	c.Host = "alice@192.0.2.10"
	return c
}

// A new install has no address: it can be saved (so the access mode can be changed), but nothing connects with it.
func TestEmptyAddressSavesButDoesNotConnect(t *testing.T) {
	c := DefaultConnSettings()
	c.Host = ""
	if err := ValidateSavedSettings(c); err != nil {
		t.Fatal(err)
	}
	if ValidateConnSettings(c) == nil {
		t.Fatal("connected with no address")
	}
}
