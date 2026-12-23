package rbv

// The browser journey, part 2: turning raw browser events (journey_watch.go) into a readable list.
//
// Rules that keep it readable:
//   - A redirect chain is one step: an address change is held for Settle, and only where the tab ends up is listed.
//   - Moving to another site is a highlight ("went to bbc.co.uk"); moving within a site is a detail line.
//   - Tabs that were already open when watching began are not "opened".
//   - Title changes do not make new lines; they fill in the title of the line they belong to.
//   - Addresses are stored with secrets hidden (RedactURL): sign-in codes, tokens and passwords in a query string.

import (
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// JourneyEntry is one line of the browser journey.
type JourneyEntry struct {
	ID        int64     `json:"id"`
	At        time.Time `json:"at"`
	Who       string    `json:"who"`  // you | agent
	Kind      string    `json:"kind"` // tab-open | tab-close | site | page | signin | download | download-done | download-cancel
	Text      string    `json:"text"` // without the subject: "went to bbc.co.uk"
	Site      string    `json:"site,omitempty"`
	URL       string    `json:"url,omitempty"` // secrets hidden
	Title     string    `json:"title,omitempty"`
	Tab       int       `json:"tab,omitempty"` // 1, 2, 3… in the order the tabs were seen
	Highlight bool      `json:"highlight"`     // worth a line on the Home page too
}

// Journey keeps the per-tab state. Feed it with Handle; it calls Emit with new lines, and again with the same ID when
// a line is completed (a title arrives, a download finishes).
type Journey struct {
	Who    func(at time.Time, url string) string // who did something at that moment (to that address): "agent" or "you"
	Emit   func(JourneyEntry)
	Settle time.Duration // how long an address must hold before it is listed (redirects); default 1.2 s

	mu   sync.Mutex
	next int64
	tabs map[string]*jtab
	tabN int
	dls  map[string]*JourneyEntry
}

type jtab struct {
	n                 int
	url, title, site  string
	entry             *JourneyEntry // the line this tab's title belongs to
	pendURL           string
	pendTitle         string
	pendAt            time.Time
	pendOpen, hasPend bool
	opener            string
	timer             *time.Timer
}

// SetNextID makes new lines continue after the ones already saved.
func (j *Journey) SetNextID(id int64) {
	j.mu.Lock()
	if id > j.next {
		j.next = id
	}
	j.mu.Unlock()
}

func (j *Journey) settle() time.Duration {
	if j.Settle > 0 {
		return j.Settle
	}
	return 1200 * time.Millisecond
}

func (j *Journey) who(at time.Time, u string) string {
	if j.Who == nil {
		return "you"
	}
	return j.Who(at, u)
}

func (j *Journey) newEntry(at time.Time, who, kind, text string) *JourneyEntry {
	j.next++
	return &JourneyEntry{ID: j.next, At: at, Who: who, Kind: kind, Text: text}
}

func (j *Journey) send(out []JourneyEntry) {
	if j.Emit == nil {
		return
	}
	for _, e := range out {
		j.Emit(e)
	}
}

// Reset forgets every tab (the browser closed, or watching restarts).
func (j *Journey) Reset() {
	j.mu.Lock()
	for _, t := range j.tabs {
		if t.timer != nil {
			t.timer.Stop()
		}
	}
	j.tabs, j.dls = nil, nil
	j.mu.Unlock()
}

// Handle takes one raw event.
func (j *Journey) Handle(ev BrowserEvent) {
	j.mu.Lock()
	if j.tabs == nil {
		j.tabs, j.dls = map[string]*jtab{}, map[string]*JourneyEntry{}
	}
	var out []JourneyEntry
	switch ev.Kind {
	case "tab":
		t := j.tabs[ev.Tab]
		if t == nil {
			j.tabN++
			t = &jtab{n: j.tabN, opener: ev.Opener}
			j.tabs[ev.Tab] = t
			if ev.Existing {
				t.url, t.title, t.site = ev.URL, ev.Title, siteOf(ev.URL)
				break
			}
			t.pendOpen, t.hasPend, t.pendURL, t.pendTitle, t.pendAt = true, true, ev.URL, ev.Title, ev.At
			j.arm(ev.Tab, t)
			break
		}
		if t.hasPend {
			if stripFragment(ev.URL) != stripFragment(t.pendURL) {
				t.pendURL = ev.URL
				j.arm(ev.Tab, t) // still moving (a redirect): wait for it to settle
			}
			t.pendTitle = ev.Title
			break
		}
		if stripFragment(ev.URL) != stripFragment(t.url) {
			t.hasPend, t.pendURL, t.pendTitle, t.pendAt = true, ev.URL, ev.Title, ev.At
			j.arm(ev.Tab, t)
			break
		}
		if ev.Title != t.title {
			t.title = ev.Title
			if e := t.entry; e != nil && ev.Title != "" && time.Since(e.At) < 5*time.Minute && !looksLikeURL(ev.Title) {
				e.Title = ev.Title
				out = append(out, *e)
			}
		}
	case "gone":
		t := j.tabs[ev.Tab]
		if t == nil {
			break
		}
		if t.hasPend {
			if t.timer != nil {
				t.timer.Stop()
			}
			if e := j.commit(t); e != nil {
				out = append(out, *e)
			}
		}
		delete(j.tabs, ev.Tab)
		e := j.newEntry(ev.At, j.who(ev.At, t.url), "tab-close", "closed a tab")
		e.Tab, e.URL, e.Title, e.Site, e.Highlight = t.n, RedactURL(t.url), t.title, t.site, true
		if isNewTab(t.url) || isBlank(t.url) {
			e.Text, e.URL, e.Site = "closed a new tab", "", ""
		}
		out = append(out, *e)
	case "signin":
		if t := j.tabs[ev.Tab]; t != nil && t.url != "" && !isBlank(t.url) {
			ev.URL = t.url // the page the form was on (a form's own request names where it goes)
		}
		site := siteOf(ev.URL)
		e := j.newEntry(ev.At, j.who(ev.At, ev.URL), "signin", "submitted a sign-in")
		if site != "" {
			e.Text += " on " + site
		}
		e.URL, e.Site, e.Highlight = RedactURL(ev.URL), site, true
		if t := j.tabs[ev.Tab]; t != nil {
			e.Tab = t.n
			if !looksLikeURL(t.title) {
				e.Title = t.title
			}
		}
		out = append(out, *e)
	case "dl-begin":
		name := ev.File
		if name == "" {
			name = "a file"
		}
		e := j.newEntry(ev.At, j.who(ev.At, ev.URL), "download", "started downloading "+name)
		e.URL, e.Site, e.Title = RedactURL(ev.URL), siteOf(ev.URL), name
		if t := j.tabs[ev.Tab]; t != nil {
			e.Tab = t.n
		}
		j.dls[ev.ID] = e
		out = append(out, *e)
	case "dl-done", "dl-cancel":
		e := j.dls[ev.ID]
		if e == nil {
			break
		}
		delete(j.dls, ev.ID)
		if ev.Kind == "dl-done" {
			e.Kind, e.Text, e.Highlight = "download-done", "downloaded "+e.Title, true
			if e.Site != "" {
				e.Text += " from " + e.Site
			}
		} else {
			e.Kind, e.Text = "download-cancel", "cancelled the download of "+e.Title
		}
		out = append(out, *e)
	}
	j.mu.Unlock()
	j.send(out)
}

// arm (re)starts the settle timer of a tab. Called with j.mu held.
func (j *Journey) arm(id string, t *jtab) {
	if t.timer != nil {
		t.timer.Stop()
	}
	t.timer = time.AfterFunc(j.settle(), func() {
		j.mu.Lock()
		var out []JourneyEntry
		if cur := j.tabs[id]; cur == t && t.hasPend {
			if e := j.commit(t); e != nil {
				out = append(out, *e)
			}
		}
		j.mu.Unlock()
		j.send(out)
	})
}

// commit lists where a tab settled. Called with j.mu held.
func (j *Journey) commit(t *jtab) *JourneyEntry {
	u, title, at, open := t.pendURL, t.pendTitle, t.pendAt, t.pendOpen
	t.hasPend, t.pendOpen = false, false
	prevSite := t.site
	t.url, t.title = u, title
	site := siteOf(u)
	if site != "" {
		t.site = site
	}
	who := j.who(at, u)
	var e *JourneyEntry
	switch {
	case open:
		text := "opened a new tab"
		if t.opener != "" {
			text = "opened a link in a new tab"
		}
		e = j.newEntry(at, who, "tab-open", text)
		e.Highlight = true
		if site != "" {
			e.Site, e.URL = site, RedactURL(u)
		}
	case isBlank(u):
		return nil
	case isNewTab(u):
		e = j.newEntry(at, who, "page", "opened the new tab page")
	case site != prevSite:
		e = j.newEntry(at, who, "site", "went to "+site)
		e.Site, e.URL, e.Highlight = site, RedactURL(u), true
	default:
		e = j.newEntry(at, who, "page", "opened a page on "+site)
		e.Site, e.URL = site, RedactURL(u)
	}
	e.Tab = t.n
	if !looksLikeURL(title) {
		e.Title = title
	}
	t.entry = e
	return e
}

func stripFragment(u string) string {
	if i := strings.IndexByte(u, '#'); i >= 0 {
		return u[:i]
	}
	return u
}

func isBlank(u string) bool { return u == "" || strings.HasPrefix(u, "about:") }

func isNewTab(u string) bool {
	for _, p := range []string{"edge://newtab", "chrome://newtab", "chrome://new-tab-page", "edge://new-tab-page", "chrome-search://local-ntp", "https://ntp.msn.com/edge/ntp"} {
		if strings.HasPrefix(u, p) {
			return true
		}
	}
	return false
}

// looksLikeURL: until a page sets its title, the browser reports the address as the title.
func looksLikeURL(t string) bool {
	if strings.Contains(t, " ") {
		return false
	}
	return strings.Contains(t, "://") || strings.Contains(t, "/") || strings.Contains(t, ":")
}

// siteOf is the short name of where an address points: bbc.co.uk, edge://settings, a local file. "" for blank pages
// and the new tab page.
func siteOf(raw string) string {
	if isBlank(raw) || isNewTab(raw) {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	switch u.Scheme {
	case "http", "https":
		return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	case "file":
		return "a file on this laptop"
	case "data", "blob", "javascript":
		return ""
	}
	if u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return u.Scheme + ":"
}

var secretParam = regexp.MustCompile(`(?i)^(code|state|nonce|ticket|otp|sig|signature|key|apikey|api_key|auth|authuser_token|sid|session|sessionid|jwt|assertion|samlrequest|samlresponse|credential|pass|pwd|passwd)$|token|secret|password`)

// RedactURL hides what an address should not keep: a user:password part, and the values of query parameters that
// carry sign-in codes, tokens, keys or passwords (the fragment too, when it carries tokens). The rest stays readable.
func RedactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return raw
	}
	u.User = nil
	if u.RawQuery != "" {
		parts := strings.Split(u.RawQuery, "&")
		for i, p := range parts {
			k, v, ok := strings.Cut(p, "=")
			name, _ := url.QueryUnescape(k)
			if ok && v != "" && secretParam.MatchString(name) {
				parts[i] = k + "=…"
			}
		}
		u.RawQuery = strings.Join(parts, "&")
	}
	hide := false
	if f := strings.ToLower(u.Fragment); f != "" {
		for _, p := range strings.Split(f, "&") {
			if k, v, ok := strings.Cut(p, "="); ok && v != "" && secretParam.MatchString(k) {
				hide = true
			}
		}
	}
	if !hide {
		return u.String()
	}
	u.Fragment, u.RawFragment = "", ""
	return u.String() + "#…"
}
