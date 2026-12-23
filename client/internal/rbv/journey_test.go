package rbv

import (
	"strings"
	"sync"
	"testing"
	"time"
)

type jrec struct {
	mu  sync.Mutex
	got []JourneyEntry
}

func (r *jrec) add(e JourneyEntry) { r.mu.Lock(); r.got = append(r.got, e); r.mu.Unlock() }
func (r *jrec) all() []JourneyEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]JourneyEntry(nil), r.got...)
}

// latest keeps only the newest version of each line, in first-seen order (what the window shows).
func (r *jrec) latest() []JourneyEntry {
	var order []int64
	by := map[int64]JourneyEntry{}
	for _, e := range r.all() {
		if _, ok := by[e.ID]; !ok {
			order = append(order, e.ID)
		}
		by[e.ID] = e
	}
	out := make([]JourneyEntry, 0, len(order))
	for _, id := range order {
		out = append(out, by[id])
	}
	return out
}

func newJ(who string) (*Journey, *jrec) {
	r := &jrec{}
	j := &Journey{Settle: 40 * time.Millisecond, Emit: r.add, Who: func(time.Time, string) string { return who }}
	return j, r
}

func ev(kind, tab, u, title string) BrowserEvent {
	return BrowserEvent{Kind: kind, Tab: tab, URL: u, Title: title, At: time.Now()}
}

func settle() { time.Sleep(120 * time.Millisecond) }

func texts(es []JourneyEntry) string {
	var b []string
	for _, e := range es {
		h := ""
		if e.Highlight {
			h = "*"
		}
		b = append(b, h+e.Who+" "+e.Text)
	}
	return strings.Join(b, " | ")
}

func TestJourneyTabsAndSites(t *testing.T) {
	j, r := newJ("you")
	j.Handle(BrowserEvent{Kind: "tab", Tab: "A", URL: "https://www.bbc.co.uk/news", Title: "BBC", Existing: true, At: time.Now()})
	j.Handle(ev("tab", "B", "edge://newtab/", "New Tab"))
	settle()
	j.Handle(ev("tab", "B", "https://example.com/", "example.com/"))
	settle()
	j.Handle(ev("tab", "B", "https://example.com/", "Example Domain")) // the title arrives later
	j.Handle(ev("tab", "B", "https://example.com/about", "About"))
	settle()
	j.Handle(ev("gone", "B", "", ""))
	got := r.latest()
	want := "*you opened a new tab | *you went to example.com | you opened a page on example.com | *you closed a tab"
	if texts(got) != want {
		t.Fatalf("got  %s\nwant %s", texts(got), want)
	}
	if got[1].Title != "Example Domain" || got[1].Tab != 2 || got[3].Site != "example.com" {
		t.Fatalf("details: %+v", got)
	}
}

func TestJourneyRedirectsAreOneStep(t *testing.T) {
	j, r := newJ("agent")
	j.Handle(BrowserEvent{Kind: "tab", Tab: "A", URL: "https://a.test/", Existing: true, At: time.Now()})
	j.Handle(ev("tab", "A", "https://login.test/start", ""))
	time.Sleep(10 * time.Millisecond)
	j.Handle(ev("tab", "A", "https://sso.test/auth?code=SECRET&x=1", ""))
	time.Sleep(10 * time.Millisecond)
	j.Handle(ev("tab", "A", "https://app.test/home#section", "Home"))
	j.Handle(ev("tab", "A", "https://app.test/home#other", "Home")) // a fragment change is not a step
	settle()
	got := r.latest()
	if texts(got) != "*agent went to app.test" || got[0].Title != "Home" {
		t.Fatalf("got %s %+v", texts(got), got)
	}
}

func TestJourneyLinkInNewTabAndClosedWhileLoading(t *testing.T) {
	j, r := newJ("you")
	j.Handle(BrowserEvent{Kind: "tab", Tab: "C", URL: "https://docs.test/x", Opener: "A", At: time.Now()})
	j.Handle(ev("gone", "C", "", "")) // closed before it settled: still listed, in order
	got := r.latest()
	if texts(got) != "*you opened a link in a new tab | *you closed a tab" || got[0].Site != "docs.test" {
		t.Fatalf("got %s", texts(got))
	}
}

func TestJourneySignInAndDownloads(t *testing.T) {
	j, r := newJ("you")
	j.Handle(BrowserEvent{Kind: "tab", Tab: "A", URL: "https://accounts.test/login", Title: "Sign in", Existing: true, At: time.Now()})
	j.Handle(ev("signin", "A", "https://accounts.test/login?token=abc", ""))
	j.Handle(BrowserEvent{Kind: "dl-begin", Tab: "A", ID: "g1", URL: "https://files.test/r.pdf", File: "r.pdf", At: time.Now()})
	j.Handle(BrowserEvent{Kind: "dl-done", ID: "g1", At: time.Now()})
	j.Handle(BrowserEvent{Kind: "dl-begin", ID: "g2", URL: "https://files.test/big.iso", File: "big.iso", At: time.Now()})
	j.Handle(BrowserEvent{Kind: "dl-cancel", ID: "g2", At: time.Now()})
	got := r.latest()
	want := "*you submitted a sign-in on accounts.test | *you downloaded r.pdf from files.test | you cancelled the download of big.iso"
	if texts(got) != want {
		t.Fatalf("got  %s\nwant %s", texts(got), want)
	}
	if strings.Contains(got[0].URL, "abc") || got[0].Tab != 1 {
		t.Fatalf("sign-in line: %+v", got[0])
	}
	if len(r.all()) != 5 { // the two downloads are each emitted twice, under the same ID
		t.Fatalf("emits: %d", len(r.all()))
	}
}

func TestJourneyIDsContinue(t *testing.T) {
	j, r := newJ("you")
	j.SetNextID(41)
	j.Handle(ev("signin", "X", "https://a.test/", ""))
	if r.all()[0].ID != 42 {
		t.Fatalf("id %d", r.all()[0].ID)
	}
}

func TestRedactURL(t *testing.T) {
	cases := map[string]string{
		"https://user:pw@site.test/cb?code=abc123&state=xyz&page=2": "https://site.test/cb?code=…&state=…&page=2",
		"https://site.test/#access_token=abc&expires_in=3600":       "https://site.test/#…",
		"https://site.test/docs#intro":                              "https://site.test/docs#intro",
		"https://site.test/a?q=hello+world&api_key=K":               "https://site.test/a?q=hello+world&api_key=…",
		"https://site.test/a?passport=yes":                          "https://site.test/a?passport=yes",
		"edge://settings/passwords":                                 "edge://settings/passwords",
	}
	for in, want := range cases {
		if got := RedactURL(in); got != want {
			t.Errorf("RedactURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHasPasswordField(t *testing.T) {
	yes := []struct{ body, ctype string }{
		{"username=alice&password=x", "application/x-www-form-urlencoded"},
		{"login=alice&Passwd=x", ""},
		{"user%5Bpassword%5D=x", "application/x-www-form-urlencoded"},
		{`{"user":"n","credentials":{"password":"x"}}`, "application/json"},
		{"u=alice&p=x", "application/x-www-form-urlencoded"}, // named by the page itself (see names)
		{"--B\r\nContent-Disposition: form-data; name=\"pwd\"\r\n\r\nx\r\n--B--\r\n", "multipart/form-data; boundary=B"},
	}
	for _, c := range yes {
		if !HasPasswordField(c.body, c.ctype, map[string]bool{"p": true}) {
			t.Errorf("missed a sign-in: %q", c.body)
		}
	}
	no := []struct{ body, ctype string }{
		{"username=alice&password=", "application/x-www-form-urlencoded"}, // empty
		{"q=passport+renewal&bypass=1", ""},
		{`{"comment":"my password is long"}`, "application/json"},
		{"", ""},
	}
	for _, c := range no {
		if HasPasswordField(c.body, c.ctype, nil) {
			t.Errorf("false sign-in: %q", c.body)
		}
	}
}
