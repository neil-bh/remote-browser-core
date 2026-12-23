package main

// Permission and the agent's activity: the Home page.
//
// Every connection from the server passes through the relay (internal/rbv/relay.go), which asks this file's gate
// whether it may reach the browser. rbv on the server first sends GET /rbv-control/hello?cmd=…&arg=…&req=… through the
// tunnel, saying what it is about to do; the gate either lets it in, or (in "ask" mode) raises a prompt on the laptop
// and answers "ask" until the user decides. rbv waits, polling, and tells the agent in plain words if the answer is no.

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strings"
	"sync"
	"time"

	"rbvcontrol/internal/rbv"
)

// Activity is one line on the Home page: something the agent did, or a permission event.
type Activity struct {
	At     time.Time `json:"at"`
	Kind   string    `json:"kind"` // look | open | click | type | script | download | resize | tabs | clear | other | allow | deny | stop | ask | expire
	Text   string    `json:"text"`
	Detail string    `json:"detail"`
	Who    string    `json:"who,omitempty"` // agent | you | "" (a permission event)
}

// AccessRequest is a pending question to the user.
type AccessRequest struct {
	ID     string    `json:"id"`
	What   string    `json:"what"`   // "take a screenshot of your browser"
	Detail string    `json:"detail"` // the url or selector, if any
	Direct bool      `json:"direct"` // not through rbv: some other program on the server
	At     time.Time `json:"at"`
}

// AccessState is everything the Home page shows about permission.
type AccessState struct {
	Mode    string         `json:"mode"`    // ask | always | off
	Granted bool           `json:"granted"` // the agent may use the browser right now
	Until   *time.Time     `json:"until"`   // when a time-limited grant ends
	Forever bool           `json:"forever"` // granted until the user stops it
	Pending *AccessRequest `json:"pending"`
	Last    *Activity      `json:"last"` // the most recent thing the agent did
}

type access struct {
	mu          sync.Mutex
	until       time.Time
	forever     bool
	pending     *AccessRequest
	deniedUntil time.Time
	log         []Activity
	seenReq     map[string]time.Time
	seq         int
	lastAct     string // the last rbv command that changes pages (goto, click…), for telling who did what
	lastActArg  string // its argument (goto: the address)
	lastActAt   time.Time
}

const (
	askTimeout   = 2 * time.Minute  // an unanswered prompt lapses
	denyCooldown = 45 * time.Second // after "Not now", rbv's retries are told no at once
)

func accessMode(c rbv.ConnSettings) string {
	if c.Access == "" {
		return "ask"
	}
	return c.Access
}

// GetAccess is the Home page's permission state.
func (s *CDPService) GetAccess() AccessState {
	mode := accessMode(s.GetConnSettings())
	a := &s.acc
	a.mu.Lock()
	defer a.mu.Unlock()
	st := AccessState{Mode: mode, Pending: a.pending, Forever: a.forever}
	switch {
	case mode == "always":
		st.Granted = true
	case mode == "off":
	case a.forever:
		st.Granted = true
	case time.Now().Before(a.until):
		st.Granted = true
		u := a.until
		st.Until = &u
	}
	for i := len(a.log) - 1; i >= 0; i-- {
		if !isPermissionKind(a.log[i].Kind) {
			l := a.log[i]
			st.Last = &l
			break
		}
	}
	return st
}

// asking is true while a prompt waits for the user.
func (s *CDPService) asking() bool {
	s.acc.mu.Lock()
	defer s.acc.mu.Unlock()
	return s.acc.pending != nil
}

func isPermissionKind(k string) bool {
	switch k {
	case "allow", "deny", "stop", "ask", "expire", "mode":
		return true
	}
	return false
}

// GetActivity is the Home page's list, newest last.
func (s *CDPService) GetActivity() []Activity {
	a := &s.acc
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]Activity(nil), a.log...)
}

// ClearActivity empties the list.
func (s *CDPService) ClearActivity() {
	s.acc.mu.Lock()
	s.acc.log = nil
	s.acc.mu.Unlock()
	s.pushAccess()
}

func (s *CDPService) addActivity(kind, text, detail string) { s.addActivityWho(kind, text, detail, "") }

func (s *CDPService) addActivityWho(kind, text, detail, who string) {
	a := &s.acc
	a.mu.Lock()
	e := Activity{At: time.Now(), Kind: kind, Text: text, Detail: detail, Who: who}
	a.log = append(a.log, e)
	if len(a.log) > 300 {
		a.log = a.log[len(a.log)-300:]
	}
	a.mu.Unlock()
	lvl := "info"
	if kind == "deny" || kind == "stop" {
		lvl = "warn"
	}
	s.log(lvl, "activity", "%s%s", text, map[bool]string{true: ": " + detail, false: ""}[detail != ""])
	if s.emit != nil {
		s.emit("agent-activity", e)
	}
}

func (s *CDPService) pushAccess() {
	if s.emit != nil {
		s.emit("access", s.GetAccess())
	}
	if s.onAccess != nil {
		s.onAccess(s.GetAccess())
	}
}

// SetAccessHook lets main.go react to permission changes (show the window for a prompt, tray icon).
func (s *CDPService) SetAccessHook(f func(AccessState)) { s.onAccess = f }

// SetAccessMode switches between ask, always and off. Off (or leaving always) ends any open session at once.
func (s *CDPService) SetAccessMode(mode string) (AccessState, error) {
	c := s.GetConnSettings()
	if mode == accessMode(c) {
		return s.GetAccess(), nil
	}
	old := accessMode(c)
	c.Access = mode
	if _, err := s.saveConn(c); err != nil {
		return s.GetAccess(), err
	}
	text := map[string]string{
		"ask":    agentStart() + " now asks before using your browser",
		"always": agentStart() + " may use your browser without asking",
		"off":    "Browser access switched off",
	}[mode]
	if mode == "off" || old == "always" {
		s.revoke()
	}
	if mode == "off" {
		s.acc.mu.Lock()
		s.acc.pending = nil
		s.acc.mu.Unlock()
	}
	s.addActivity("mode", text, "")
	s.pushAccess()
	return s.GetAccess(), nil
}

// AnswerAccess is the prompt's buttons: "while" (for GrantMins), "forever" (until stopped) or "deny".
func (s *CDPService) AnswerAccess(id, answer string) AccessState {
	a := &s.acc
	mins := s.GetConnSettings().GrantMins
	if mins <= 0 {
		mins = 60
	}
	a.mu.Lock()
	if a.pending == nil || (id != "" && a.pending.ID != id) {
		a.mu.Unlock()
		return s.GetAccess()
	}
	what := a.pending.What
	a.pending = nil
	switch answer {
	case "while":
		a.until, a.forever = time.Now().Add(time.Duration(mins)*time.Minute), false
	case "forever":
		a.forever = true
	default:
		a.deniedUntil = time.Now().Add(denyCooldown)
	}
	a.mu.Unlock()
	switch answer {
	case "while":
		s.addActivity("allow", fmt.Sprintf("You allowed %s for %s", agent(), humanMins(mins)), "asked to "+what)
	case "forever":
		s.addActivity("allow", "You allowed "+agent()+" until you stop it", "asked to "+what)
	default:
		s.addActivity("deny", "You said not now", agentStart()+" asked to "+what)
	}
	s.pushAccess()
	return s.GetAccess()
}

// StopAgent ends the agent's session now: the grant is withdrawn, every open connection is cut and the agent's marker
// is removed from the tabs. In "always" mode it also switches to "ask", or the agent would simply walk back in.
func (s *CDPService) StopAgent() AccessState {
	cut := s.revoke()
	if accessMode(s.GetConnSettings()) == "always" {
		c := s.GetConnSettings()
		c.Access = "ask"
		_, _ = s.saveConn(c)
	}
	s.acc.mu.Lock()
	s.acc.pending = nil
	s.acc.mu.Unlock()
	go s.clearMarkers()
	detail := agentStart() + " will have to ask again"
	if cut > 0 {
		detail = fmt.Sprintf("%d connection%s cut; %s will have to ask again", cut, plural(cut), agent())
	}
	s.addActivity("stop", "You stopped "+agent(), detail)
	s.pushAccess()
	return s.GetAccess()
}

// revoke ends any grant and cuts open connections. Returns how many were cut.
func (s *CDPService) revoke() int {
	s.acc.mu.Lock()
	s.acc.until, s.acc.forever = time.Time{}, false
	s.acc.mu.Unlock()
	s.mu.Lock()
	r := s.relay
	s.mu.Unlock()
	if r != nil {
		return r.CutAll()
	}
	return 0
}

// clearMarkers removes rbv's red agent border and tab-title tag from every tab of the RBV Browser.
func (s *CDPService) clearMarkers() {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	tabs, err := rbv.ListTabs(ctx, s.rbvEndpoint().URL)
	if err != nil {
		return
	}
	// The server puts an overlay element in the page and prefixes the title with "🔴 <agent name> · ". The name is the
	// server's setting, so it is not matched here: the saved title is restored, or the prefix stripped by shape.
	const unmark = `(() => { const el=document.getElementById('__rbv_overlay__'), TAG=/^🔴 .{1,60}? · /u;
	  if (el && el.dataset.origTitle) document.title = el.dataset.origTitle; else if (TAG.test(document.title)) document.title = document.title.replace(TAG, '');
	  if (el) el.remove(); return true; })()`
	for _, t := range tabs {
		if t.WSURL != "" {
			_, _ = rbv.Evaluate(ctx, t.WSURL, unmark)
		}
	}
}

// watchAccess lapses unanswered prompts and expired grants.
func (s *CDPService) watchAccess(stop <-chan struct{}) {
	tk := time.NewTicker(2 * time.Second)
	defer tk.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tk.C:
		}
		a := &s.acc
		now := time.Now()
		a.mu.Lock()
		var lapsed *AccessRequest
		if a.pending != nil && now.Sub(a.pending.At) > askTimeout {
			lapsed, a.pending = a.pending, nil
		}
		expired := !a.until.IsZero() && now.After(a.until)
		if expired {
			a.until = time.Time{}
		}
		a.mu.Unlock()
		if lapsed != nil {
			s.addActivity("expire", agentStart()+"'s request went unanswered", "asked to "+lapsed.What)
			s.pushAccess()
		}
		if expired && accessMode(s.GetConnSettings()) == "ask" {
			s.revoke()
			s.addActivity("expire", agentStart()+"'s time ran out", agentStart()+" will ask again next time")
			s.pushAccess()
		}
	}
}

// ── the gate the relay calls ─────────────────────────────────────────────────────────────────────────────────────────

type accessGate struct{ s *CDPService }

func (g accessGate) Allowed() bool { return g.s.GetAccess().Granted }

// describe turns an rbv command into words for the prompt and the activity list.
func describe(cmd, arg string) (kind, what string) {
	switch cmd {
	case "pages", "connect":
		return "tabs", "see which tabs are open"
	case "shot":
		return "look", "take a screenshot"
	case "goto":
		return "open", "open a page"
	case "click":
		return "click", "click on the page"
	case "type", "fill", "press":
		return "type", "type into the page"
	case "eval":
		return "script", "run a script in the page"
	case "reload":
		return "open", "reload the page"
	case "save":
		return "download", "download a file through your browser"
	case "size":
		return "resize", "resize the page"
	case "clear", "unmark":
		return "clear", "remove its marker from your tabs"
	case "journey":
		return "tabs", "read your recent browsing (the journey list)"
	case "":
		return "other", "use your browser"
	}
	return "other", "use your browser (" + cmd + ")"
}

func pastTense(cmd string) string {
	switch cmd {
	case "pages", "connect":
		return "Looked at your open tabs"
	case "shot":
		return "Took a screenshot"
	case "goto":
		return "Opened a page"
	case "click":
		return "Clicked on the page"
	case "type", "fill", "press":
		return "Typed into the page"
	case "eval":
		return "Ran a script in the page"
	case "reload":
		return "Reloaded the page"
	case "save":
		return "Downloaded a file"
	case "size":
		return "Resized the page"
	case "clear", "unmark":
		return "Removed its marker from your tabs"
	case "journey":
		return "Read your recent browsing"
	}
	return "Used your browser"
}

// actsOnPages: commands after which a page may move, so the journey credits the move to the agent.
func actsOnPages(cmd string) bool {
	switch cmd {
	case "goto", "click", "type", "fill", "press", "eval", "reload", "save", "size":
		return true
	}
	return false
}

func (g accessGate) Control(path string, q url.Values) (int, any) {
	s := g.s
	if path == "/rbv-control/journey" { // the agent reading the journey: only while it is allowed in
		return s.journeyControl(q)
	}
	if path == "/rbv-control/info" { // read-only: never raises a prompt (rbv tunnel status uses it)
		st := s.GetAccess()
		return 200, map[string]any{"app": "RBV Control", "version": s.version, "mode": st.Mode, "access": map[bool]string{true: "granted", false: st.Mode}[st.Granted], "pending": st.Pending != nil}
	}
	if path != "/rbv-control/hello" {
		return 404, map[string]any{"app": "RBV Control", "error": "unknown control path"}
	}
	cmd, arg, req := q.Get("cmd"), q.Get("arg"), q.Get("req")
	if len(arg) > 300 {
		arg = arg[:300] + "…"
	}
	kind, what := describe(cmd, arg)
	st := s.GetAccess()
	body := map[string]any{"app": "RBV Control", "version": s.version, "mode": st.Mode}

	a := &s.acc
	switch {
	case st.Mode == "off":
		body["access"] = "off"
	case st.Granted:
		body["access"] = "granted"
		if st.Until != nil {
			body["until"] = st.Until
		}
		// one activity line per rbv command, however often it polls
		a.mu.Lock()
		first := req == "" || a.seenReq[req].IsZero()
		if req != "" {
			if a.seenReq == nil {
				a.seenReq = map[string]time.Time{}
			}
			a.seenReq[req] = time.Now()
			for k, t := range a.seenReq {
				if time.Since(t) > 10*time.Minute {
					delete(a.seenReq, k)
				}
			}
		}
		if first && actsOnPages(cmd) {
			a.lastAct, a.lastActArg, a.lastActAt = cmd, arg, time.Now()
		}
		a.mu.Unlock()
		if first && cmd != "" {
			s.addActivityWho(kind, pastTense(cmd), arg, "agent")
		}
		body["browser"] = "ready"
		if !s.RBVBrowser().Running {
			body["browser"] = "closed"
			if s.GetConnSettings().StartBrowserOnDemand {
				body["browser"] = "starting"
				go func() { _, _ = s.LaunchRBVBrowser("") }()
			}
		}
	default:
		a.mu.Lock()
		if time.Now().Before(a.deniedUntil) {
			a.mu.Unlock()
			body["access"] = "denied"
			break
		}
		created := false
		if a.pending == nil {
			a.seq++
			a.pending = &AccessRequest{ID: fmt.Sprintf("r%d", a.seq), What: what, Detail: arg, At: time.Now()}
			created = true
		}
		p := *a.pending
		a.mu.Unlock()
		if created {
			s.addActivity("ask", agentStart()+" asked to "+what, arg)
			s.pushAccess()
		}
		body["access"] = "ask"
		body["request"] = p.ID
	}
	body["message"] = rbv.RefusalText(fmt.Sprint(body["access"]))
	if body["access"] == "granted" {
		body["message"] = "allowed"
	}
	return 200, body
}

func (g accessGate) Refused(path string) string {
	s := g.s
	st := s.GetAccess()
	if st.Mode == "off" {
		return "off"
	}
	a := &s.acc
	a.mu.Lock()
	if time.Now().Before(a.deniedUntil) {
		a.mu.Unlock()
		return "denied"
	}
	created := false
	if a.pending == nil {
		a.seq++
		a.pending = &AccessRequest{ID: fmt.Sprintf("r%d", a.seq), What: "connect to your browser", Detail: "a program on the server, not through rbv", Direct: true, At: time.Now()}
		created = true
	}
	a.mu.Unlock()
	if created {
		s.addActivity("ask", "A program on the server asked to connect to your browser", strings.TrimSpace(path))
		s.pushAccess()
	}
	return "ask"
}

func (g accessGate) EnsureBrowser(ctx context.Context) bool {
	s := g.s
	c := s.GetConnSettings()
	if !c.StartBrowserOnDemand {
		return false
	}
	if _, err := s.LaunchRBVBrowser(""); err != nil {
		return false
	}
	addr := fmt.Sprintf("127.0.0.1:%d", c.LocalPort)
	for {
		if conn, err := net.DialTimeout("tcp", addr, 500*time.Millisecond); err == nil {
			conn.Close()
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(300 * time.Millisecond):
		}
	}
}

func humanMins(m int) string {
	switch {
	case m%60 == 0 && m >= 60:
		h := m / 60
		return fmt.Sprintf("%d hour%s", h, plural(h))
	default:
		return fmt.Sprintf("%d minute%s", m, plural(m))
	}
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
