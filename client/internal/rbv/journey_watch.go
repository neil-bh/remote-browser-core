package rbv

// The browser journey, part 1: watching the RBV Browser.
//
// WatchBrowser holds one connection to the RBV Browser's own DevTools endpoint (on this laptop, not through the
// tunnel) and reports what happens in it: tabs opening, changing address and closing, sign-in forms being sent, and
// downloads. It sees everything, whoever does it: the user at the keyboard or the agent through the relay. Journey (in
// journey.go) turns these raw observations into the plain-words list; the app decides who did what.
//
// What it deliberately does NOT do: it never turns on the Runtime domain (pages can detect that, and some sites'
// bot checks do), never injects anything into a page's own world, and never keeps a password. A sign-in is noticed
// when a page sends a POST whose body has a filled password field; only that fact is reported, never the value.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"mime/multipart"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// BrowserEvent is one raw observation from the RBV Browser.
type BrowserEvent struct {
	Kind     string    // tab (opened or changed) | gone | signin | dl-begin | dl-done | dl-cancel
	Tab      string    // the tab's target id
	URL      string    // the tab's address, the sign-in page, or the download's source
	Title    string    // the tab's title
	Opener   string    // the tab that opened this one, if any
	Existing bool      // the tab was already open when watching started
	File     string    // a download's file name
	ID       string    // a download's id
	At       time.Time // when the app received it
}

const journeyWorld = "rbv-journey" // an isolated world: our checks never touch the page's own scripts

// pwKey matches field names that hold a password: password, passwd, Passwd, pwd, j_password, user[password]…
// It does not match passport or bypass.
var pwKey = regexp.MustCompile(`(?i)(^|[^a-z])(pass(word|wd|code)?|pwd)([^a-z]|$)`)

// WatchBrowser reports what happens in the browser behind 127.0.0.1:port until ctx ends or the browser closes.
func WatchBrowser(ctx context.Context, port int, emit func(BrowserEvent)) error {
	body, err := getJSON(ctx, fmt.Sprintf("http://127.0.0.1:%d", port), "/json/version")
	if err != nil {
		return err
	}
	var v struct {
		WS string `json:"webSocketDebuggerUrl"`
	}
	if err := json.Unmarshal(body, &v); err != nil || v.WS == "" {
		return errors.New("the browser did not give its DevTools address")
	}
	if err := ValidateLoopbackWS(v.WS); err != nil {
		return err
	}
	c, err := dialWS(ctx, v.WS)
	if err != nil {
		return err
	}
	_ = c.conn.SetDeadline(time.Time{}) // a long-lived watch: no deadline
	defer c.close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = c.conn.Close()
		case <-stop:
		}
	}()
	w := &watcher{c: c, emit: emit, replies: map[int]func(json.RawMessage, error){}, pages: map[string]bool{},
		sessions: map[string]*wsession{}}
	return w.run(ctx)
}

type wsession struct {
	tab       string
	pwNames   map[string]bool // names of the password fields seen on the current page
	lastPw    time.Time       // last sign-in reported on lastPwURL, so one sign-in is one line
	lastPwURL string
	world     int // our isolated world on the current page (0 = make one)
}

type watcher struct {
	c        *wsConn
	emit     func(BrowserEvent)
	id       int
	replies  map[int]func(json.RawMessage, error)
	pages    map[string]bool // target ids of the tabs being followed
	sessions map[string]*wsession
}

// call sends a command; done (optional) runs with its reply, on the read loop. Everything runs on one goroutine.
func (w *watcher) call(session, method string, params map[string]any, done func(json.RawMessage, error)) {
	w.id++
	m := map[string]any{"id": w.id, "method": method, "params": params}
	if session != "" {
		m["sessionId"] = session
	}
	if done != nil {
		w.replies[w.id] = done
	}
	b, _ := json.Marshal(m)
	_ = w.c.writeFrame(0x1, b)
}

type targetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
	OpenerID string `json:"openerId"`
}

func followable(t targetInfo) bool {
	return t.Type == "page" && !strings.HasPrefix(t.URL, "devtools://")
}

func (w *watcher) tabEvent(t targetInfo, existing bool) {
	w.emit(BrowserEvent{Kind: "tab", Tab: t.TargetID, URL: t.URL, Title: t.Title, Opener: t.OpenerID, Existing: existing, At: time.Now()})
}

func (w *watcher) follow(t targetInfo, existing bool) {
	if w.pages[t.TargetID] || !followable(t) {
		return
	}
	w.pages[t.TargetID] = true
	w.tabEvent(t, existing)
	w.call("", "Target.attachToTarget", map[string]any{"targetId": t.TargetID, "flatten": true}, func(res json.RawMessage, err error) {
		if err != nil {
			return // a tab that closed at once; its address changes still arrive from the target list
		}
		var r struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(res, &r) != nil || r.SessionID == "" {
			return
		}
		w.sessions[r.SessionID] = &wsession{tab: t.TargetID, pwNames: map[string]bool{}}
		w.call(r.SessionID, "Page.enable", map[string]any{}, nil)
		w.call(r.SessionID, "Network.enable", map[string]any{"maxTotalBufferSize": 256 << 10, "maxResourceBufferSize": 64 << 10, "maxPostDataSize": 64 << 10}, nil)
		w.scanPage(r.SessionID)
	})
}

// isolated runs a read-only expression in our own isolated world of the tab's main frame (invisible to the page).
// The world is made once per page and remembered; if the page has moved on, it is made again.
func (w *watcher) isolated(session string, expr string, done func(json.RawMessage)) {
	w.isolatedTry(session, expr, done, true)
}

func (w *watcher) isolatedTry(session string, expr string, done func(json.RawMessage), retry bool) {
	s := w.sessions[session]
	if s == nil {
		return
	}
	eval := func(id int) {
		w.call(session, "Runtime.evaluate", map[string]any{"contextId": id, "expression": expr, "returnByValue": true}, func(res json.RawMessage, err error) {
			var v struct {
				Result struct {
					Value json.RawMessage `json:"value"`
				} `json:"result"`
			}
			if err != nil {
				if retry {
					s.world = 0
					w.isolatedTry(session, expr, done, false)
				}
				return
			}
			if json.Unmarshal(res, &v) == nil {
				done(v.Result.Value)
			}
		})
	}
	if s.world != 0 {
		eval(s.world)
		return
	}
	w.call(session, "Page.createIsolatedWorld", map[string]any{"frameId": s.tab, "worldName": journeyWorld}, func(res json.RawMessage, err error) {
		var r struct {
			ID int `json:"executionContextId"`
		}
		if err != nil || json.Unmarshal(res, &r) != nil || r.ID == 0 {
			return
		}
		s.world = r.ID
		eval(r.ID)
	})
}

// scanPage runs when a page has loaded: it remembers the names of its password fields (names only), so a form that
// sends one is known, and reports the page's title (the browser does not always say when a title changes).
func (w *watcher) scanPage(session string) {
	w.isolated(session, `({t: document.title, u: location.href, pw: [...document.querySelectorAll('input[type=password]')].map(i => i.name || i.id).filter(Boolean)})`, func(v json.RawMessage) {
		var r struct {
			T  string   `json:"t"`
			U  string   `json:"u"`
			PW []string `json:"pw"`
		}
		if json.Unmarshal(v, &r) != nil {
			return
		}
		s := w.sessions[session]
		if s == nil {
			return
		}
		for _, n := range r.PW {
			s.pwNames[n] = true
		}
		if r.T != "" && r.U != "" && w.pages[s.tab] {
			w.emit(BrowserEvent{Kind: "tab", Tab: s.tab, URL: r.U, Title: r.T, At: time.Now()})
		}
	})
}

func (w *watcher) signIn(session, pageURL string) {
	s := w.sessions[session]
	if s == nil || (pageURL == s.lastPwURL && time.Since(s.lastPw) < 15*time.Second) {
		return
	}
	s.lastPw, s.lastPwURL = time.Now(), pageURL
	w.emit(BrowserEvent{Kind: "signin", Tab: s.tab, URL: pageURL, At: time.Now()})
}

func (w *watcher) run(ctx context.Context) error {
	w.call("", "Browser.setDownloadBehavior", map[string]any{"behavior": "default", "eventsEnabled": true}, nil)
	w.call("", "Target.getTargets", map[string]any{}, func(res json.RawMessage, err error) {
		var r struct {
			Infos []targetInfo `json:"targetInfos"`
		}
		if err == nil && json.Unmarshal(res, &r) == nil {
			for _, t := range r.Infos {
				w.follow(t, true)
			}
		}
		w.call("", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil)
	})
	for {
		msg, err := w.c.readMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		var m struct {
			ID        int             `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			Result    json.RawMessage `json:"result"`
			SessionID string          `json:"sessionId"`
			Error     *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(msg, &m) != nil {
			continue
		}
		if m.ID != 0 {
			if f := w.replies[m.ID]; f != nil {
				delete(w.replies, m.ID)
				if m.Error != nil {
					f(nil, errors.New(m.Error.Message))
				} else {
					f(m.Result, nil)
				}
			}
			continue
		}
		w.handle(m.Method, m.SessionID, m.Params)
	}
}

func (w *watcher) handle(method, session string, params json.RawMessage) {
	switch method {
	case "Target.targetCreated":
		var p struct {
			T targetInfo `json:"targetInfo"`
		}
		if json.Unmarshal(params, &p) == nil {
			w.follow(p.T, false)
		}
	case "Target.targetInfoChanged":
		var p struct {
			T targetInfo `json:"targetInfo"`
		}
		if json.Unmarshal(params, &p) == nil && w.pages[p.T.TargetID] {
			w.tabEvent(p.T, false)
		}
	case "Target.targetDestroyed":
		var p struct {
			ID string `json:"targetId"`
		}
		if json.Unmarshal(params, &p) == nil && w.pages[p.ID] {
			delete(w.pages, p.ID)
			w.emit(BrowserEvent{Kind: "gone", Tab: p.ID, At: time.Now()})
		}
	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(params, &p) == nil {
			delete(w.sessions, p.SessionID)
		}
	case "Page.frameNavigated":
		var p struct {
			Frame struct {
				ParentID string `json:"parentId"`
			} `json:"frame"`
		}
		if s := w.sessions[session]; s != nil && json.Unmarshal(params, &p) == nil && p.Frame.ParentID == "" {
			s.pwNames, s.world = map[string]bool{}, 0
		}
	case "Page.loadEventFired":
		w.scanPage(session)
	case "Network.requestWillBeSent":
		w.request(session, params)
	case "Browser.downloadWillBegin":
		var p struct {
			FrameID string `json:"frameId"`
			GUID    string `json:"guid"`
			URL     string `json:"url"`
			Name    string `json:"suggestedFilename"`
		}
		if json.Unmarshal(params, &p) == nil {
			w.emit(BrowserEvent{Kind: "dl-begin", Tab: p.FrameID, ID: p.GUID, URL: p.URL, File: p.Name, At: time.Now()})
		}
	case "Browser.downloadProgress":
		var p struct {
			GUID  string `json:"guid"`
			State string `json:"state"`
		}
		if json.Unmarshal(params, &p) == nil {
			switch p.State {
			case "completed":
				w.emit(BrowserEvent{Kind: "dl-done", ID: p.GUID, At: time.Now()})
			case "canceled":
				w.emit(BrowserEvent{Kind: "dl-cancel", ID: p.GUID, At: time.Now()})
			}
		}
	}
}

// request notices a sign-in: a POST from a tab whose body has a filled password field, or (for a script that sends
// it) a page whose password field is filled at that moment. The body is read here and dropped at once.
func (w *watcher) request(session string, params json.RawMessage) {
	s := w.sessions[session]
	if s == nil {
		return
	}
	var p struct {
		Type    string `json:"type"`
		Request struct {
			Method   string            `json:"method"`
			Headers  map[string]string `json:"headers"`
			PostData string            `json:"postData"`
			Entries  []struct {
				Bytes string `json:"bytes"`
			} `json:"postDataEntries"`
		} `json:"request"`
		DocumentURL string `json:"documentURL"`
	}
	if json.Unmarshal(params, &p) != nil || p.Request.Method != "POST" {
		return
	}
	switch p.Type {
	case "Document", "XHR", "Fetch":
	default:
		return
	}
	body := p.Request.PostData
	if body == "" {
		var b strings.Builder
		for _, e := range p.Request.Entries {
			if d, err := base64.StdEncoding.DecodeString(e.Bytes); err == nil {
				b.Write(d)
			}
		}
		body = b.String()
	}
	ctype := ""
	for k, v := range p.Request.Headers {
		if strings.EqualFold(k, "content-type") {
			ctype = v
		}
	}
	page := p.DocumentURL
	if HasPasswordField(body, ctype, s.pwNames) {
		w.signIn(session, page)
		return
	}
	if p.Type != "Document" { // a script sending it: the page is still there to ask
		w.isolated(session, `[...document.querySelectorAll('input[type=password]')].some(i => i.value.length > 0)`, func(v json.RawMessage) {
			if string(v) == "true" {
				w.signIn(session, page)
			}
		})
	}
}

// HasPasswordField reports whether a request body carries a non-empty value under a password-like field name, or
// under one of names (the page's own password fields). Form, JSON and multipart bodies are understood. The value
// itself is never returned.
func HasPasswordField(body, contentType string, names map[string]bool) bool {
	if body == "" {
		return false
	}
	isPw := func(k string) bool { return names[k] || pwKey.MatchString(k) }
	mt, mp, _ := mime.ParseMediaType(contentType)
	switch {
	case mt == "multipart/form-data" && mp["boundary"] != "":
		r := multipart.NewReader(strings.NewReader(body), mp["boundary"])
		for {
			part, err := r.NextPart()
			if err != nil {
				return false
			}
			if isPw(part.FormName()) {
				var b bytes.Buffer
				_, _ = b.ReadFrom(part)
				if b.Len() > 0 {
					return true
				}
			}
		}
	case strings.Contains(mt, "json") || strings.HasPrefix(strings.TrimSpace(body), "{"):
		var v any
		if json.Unmarshal([]byte(body), &v) == nil {
			return jsonHasPw(v, isPw)
		}
	}
	q, err := url.ParseQuery(body)
	if err != nil {
		return false
	}
	for k, vs := range q {
		if isPw(k) {
			for _, v := range vs {
				if v != "" {
					return true
				}
			}
		}
	}
	return false
}

func jsonHasPw(v any, isPw func(string) bool) bool {
	switch t := v.(type) {
	case map[string]any:
		for k, x := range t {
			if s, ok := x.(string); ok && s != "" && isPw(k) {
				return true
			}
			if jsonHasPw(x, isPw) {
				return true
			}
		}
	case []any:
		for _, x := range t {
			if jsonHasPw(x, isPw) {
				return true
			}
		}
	}
	return false
}
