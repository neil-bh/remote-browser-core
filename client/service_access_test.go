package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// hello is what rbv on the server sends through the tunnel before each command.
func hello(t *testing.T, relayPort int, q string) map[string]any {
	t.Helper()
	cl := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := cl.Get("http://127.0.0.1:" + strconv.Itoa(relayPort) + "/rbv-control/hello?" + q)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m
}

func list(t *testing.T, relayPort int) (int, string) {
	t.Helper()
	cl := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
	res, err := cl.Get("http://127.0.0.1:" + strconv.Itoa(relayPort) + "/json/list")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func kinds(acts []Activity) string {
	var k []string
	for _, a := range acts {
		k = append(k, a.Kind)
	}
	return strings.Join(k, ",")
}

func TestPermissionFlow(t *testing.T) {
	_, ssh := fakeServer(t)
	port := fakeBrowser(t)
	s := newTestService(t, ssh, port)
	var events []string
	s.Attach(func(name string, data ...any) { events = append(events, name) }, func() {}, nil)
	r := s.ensureRelay(port)
	rp := r.Port()

	if got := s.GetAccess(); got.Mode != "ask" || got.Granted {
		t.Fatalf("default should be ask, not granted: %+v", got)
	}
	// the agent asks: a prompt appears, rbv is told to wait, the tabs stay private
	m := hello(t, rp, "cmd=shot&req=one")
	if m["access"] != "ask" || m["request"] == nil {
		t.Fatalf("hello while asking: %v", m)
	}
	p := s.GetAccess().Pending
	if p == nil || p.What != "take a screenshot" {
		t.Fatalf("pending: %+v", p)
	}
	if code, body := list(t, rp); code != 403 || strings.Contains(body, "example.com") {
		t.Fatalf("tab list leaked before permission: %d %s", code, body)
	}
	// polling again does not stack up prompts
	hello(t, rp, "cmd=shot&req=one")
	if s.GetAccess().Pending.ID != p.ID {
		t.Fatal("a second prompt replaced the first")
	}

	// "Not now": rbv is told no at once for a while
	s.AnswerAccess(p.ID, "deny")
	if m := hello(t, rp, "cmd=shot&req=two"); m["access"] != "denied" {
		t.Fatalf("after deny: %v", m)
	}
	s.acc.mu.Lock()
	s.acc.deniedUntil = time.Time{}
	s.acc.mu.Unlock()

	// ask again, allow for a while: rbv gets in and the action is listed once, however often it polls
	hello(t, rp, "cmd=goto&arg=https://example.com/&req=three")
	s.AnswerAccess(s.GetAccess().Pending.ID, "while")
	st := s.GetAccess()
	if !st.Granted || st.Until == nil || time.Until(*st.Until) < 59*time.Minute {
		t.Fatalf("grant: %+v", st)
	}
	for i := 0; i < 3; i++ {
		if m := hello(t, rp, "cmd=goto&arg=https://example.com/&req=three"); m["access"] != "granted" || m["browser"] != "ready" {
			t.Fatalf("granted hello: %v", m)
		}
	}
	if code, body := list(t, rp); code != 200 || !strings.Contains(body, "example.com") {
		t.Fatalf("allowed list: %d %s", code, body)
	}
	acts := s.GetActivity()
	if got := kinds(acts); got != "ask,deny,ask,allow,open" {
		t.Fatalf("activity kinds: %s", got)
	}
	if last := s.GetAccess().Last; last == nil || last.Text != "Opened a page" || last.Detail != "https://example.com/" {
		t.Fatalf("last action: %+v", last)
	}

	// Stop: grant gone, the agent must ask again
	s.StopAgent()
	if s.GetAccess().Granted {
		t.Fatal("still granted after Stop")
	}
	if code, _ := list(t, rp); code != 403 {
		t.Fatal("tab list allowed after Stop")
	}

	// always: no prompt; Stop drops back to ask
	if _, err := s.SetAccessMode("always"); err != nil {
		t.Fatal(err)
	}
	if m := hello(t, rp, "cmd=pages&req=four"); m["access"] != "granted" {
		t.Fatalf("always: %v", m)
	}
	s.StopAgent()
	if s.GetAccess().Mode != "ask" {
		t.Fatal("Stop in always mode should switch to ask")
	}

	// off: refused with its own word, no prompt
	s.SetAccessMode("off")
	if m := hello(t, rp, "cmd=shot&req=five"); m["access"] != "off" || s.GetAccess().Pending != nil {
		t.Fatalf("off: %v", m)
	}
	if again, _ := NewCDPService(s.path); accessMode(again.GetConnSettings()) != "off" {
		t.Fatal("access mode not saved")
	}
	found := false
	for _, e := range events {
		found = found || e == "access"
	}
	if !found {
		t.Fatal("no access event sent to the window")
	}
}

func TestDirectClientIsAskedFor(t *testing.T) {
	_, ssh := fakeServer(t)
	port := fakeBrowser(t)
	s := newTestService(t, ssh, port)
	r := s.ensureRelay(port)
	if code, _ := list(t, r.Port()); code != 403 {
		t.Fatal("direct client let in")
	}
	p := s.GetAccess().Pending
	if p == nil || !p.Direct {
		t.Fatalf("a direct connection should raise a prompt: %+v", p)
	}
	s.AnswerAccess(p.ID, "forever")
	if code, _ := list(t, r.Port()); code != 200 {
		t.Fatal("not let in after allow")
	}
}

func TestGrantExpiry(t *testing.T) {
	_, ssh := fakeServer(t)
	port := fakeBrowser(t)
	s := newTestService(t, ssh, port)
	s.ensureRelay(port)
	s.acc.mu.Lock()
	s.acc.until = time.Now().Add(-time.Second)
	s.acc.mu.Unlock()
	stop := make(chan struct{})
	defer close(stop)
	go s.watchAccess(stop)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(kinds(s.GetActivity()), "expire") {
		time.Sleep(100 * time.Millisecond)
	}
	if !strings.Contains(kinds(s.GetActivity()), "expire") {
		t.Fatal("expired grant not noticed")
	}
}
