package main

// The connection side of RBV Control: the RBV Browser (debug Edge on this laptop), the SSH tunnel that carries it to
// the server, checks run ON the server over SSH (so the app can say "The agent can see your browser" instead of guessing),
// the in-app log, and the connection settings. Everything the old "RBV Browser.bat" did now happens here.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"rbvcontrol/internal/rbv"
)

// ── the in-app log ──────────────────────────────────────────────────────────────────────────────────────────────────

// LogEntry is one line in the Logs page. Source says which part of the app it came from.
type LogEntry struct {
	Seq    int64     `json:"seq"`
	At     time.Time `json:"at"`
	Level  string    `json:"level"`  // debug | info | warn | error
	Source string    `json:"source"` // app | browser | tunnel | ssh | server | activity
	Text   string    `json:"text"`
}

const logKeep = 3000

type logBook struct {
	mu      sync.Mutex
	seq     int64
	entries []LogEntry
}

func (b *logBook) add(level, source, text string) LogEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	e := LogEntry{Seq: b.seq, At: time.Now(), Level: level, Source: source, Text: text}
	b.entries = append(b.entries, e)
	if len(b.entries) > logKeep {
		b.entries = append([]LogEntry(nil), b.entries[len(b.entries)-logKeep:]...)
	}
	return e
}

func (b *logBook) since(seq int64) []LogEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	i := sort.Search(len(b.entries), func(i int) bool { return b.entries[i].Seq > seq })
	return append([]LogEntry(nil), b.entries[i:]...)
}

func (b *logBook) clear() {
	b.mu.Lock()
	b.entries = nil
	b.mu.Unlock()
}

// log records one line: in the window's Logs page (live), and in rbv-control.log beside the config file. Debug lines
// go to the page only, so the file stays readable. The file rolls over to rbv-control.log.1 at 2 MB.
func (s *CDPService) log(level, source, format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	e := s.logs.add(level, source, text)
	if s.emit != nil {
		s.emit("log", e)
	}
	if level == "debug" {
		return
	}
	path := filepath.Join(filepath.Dir(s.path), "rbv-control.log")
	if st, err := os.Stat(path); err == nil && st.Size() > 2<<20 {
		_ = os.Rename(path, path+".1")
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s  %-5s %-8s %s\n", e.At.Format("2006-01-02 15:04:05"), level, source, text)
}

// GetLog returns the log lines after seq (0 for all that are kept).
func (s *CDPService) GetLog(seq int64) []LogEntry { return s.logs.since(seq) }

// ClearLog empties the Logs page. The file on disk is kept.
func (s *CDPService) ClearLog() { s.logs.clear(); s.log("info", "app", "log view cleared") }

// LogFolder is where the config and rbv-control.log live.
func (s *CDPService) LogFolder() string { return filepath.Dir(s.path) }

// OpenLogFolder shows that folder in Explorer.
func (s *CDPService) OpenLogFolder() error { return openFolder(s.LogFolder()) }

// ── settings ────────────────────────────────────────────────────────────────────────────────────────────────────────

// GetConnSettings returns the connection settings.
func (s *CDPService) GetConnSettings() rbv.ConnSettings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Connection
}

// DefaultConn returns the settings a new install starts with (the Settings page's "Restore defaults").
func (s *CDPService) DefaultConn() rbv.ConnSettings { return rbv.DefaultConnSettings() }

// SaveConnSettings validates and saves. "Start with Windows" is applied at once; if the tunnel is running and a
// setting it uses changed, it is restarted with the new values.
func (s *CDPService) SaveConnSettings(c rbv.ConnSettings) (string, error) {
	c.Access = s.GetConnSettings().Access // changed only on the Home page (SetAccessMode), never by a stale form
	return s.saveConn(c)
}

func (s *CDPService) saveConn(c rbv.ConnSettings) (string, error) {
	c.Host = strings.TrimSpace(c.Host)
	if err := rbv.ValidateSavedSettings(c); err != nil {
		return "", err
	}
	s.mu.Lock()
	old := s.cfg.Connection
	s.cfg.Connection = c
	err := s.cfg.Save(s.path)
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	msg := "Settings saved."
	if old.StartWithWindows != c.StartWithWindows {
		if err := setStartWithWindows(c.StartWithWindows); err != nil {
			s.log("warn", "app", "start with Windows: %v", err)
			msg += " Could not change 'Start with Windows': " + err.Error()
		} else {
			s.log("info", "app", "start with Windows: %v", c.StartWithWindows)
		}
	}
	tunnelChanged := old.Host != c.Host || old.SSHPort != c.SSHPort || old.IdentityFile != c.IdentityFile ||
		old.SSHPath != c.SSHPath || old.RemotePort != c.RemotePort || old.LocalPort != c.LocalPort ||
		old.KeepAliveSecs != c.KeepAliveSecs || old.RetrySecs != c.RetrySecs
	if tunnelChanged && s.tunnel.Running() {
		s.log("info", "tunnel", "settings changed: restarting the tunnel")
		if err := s.startTunnel(); err != nil {
			return msg, err
		}
		msg += " The tunnel restarted with the new settings."
	}
	s.log("info", "app", "connection settings saved (host %s, server port %d, browser port %d)", c.Host, c.RemotePort, c.LocalPort)
	return msg, nil
}

// SSHPath finds ssh: the setting if given, else ssh on PATH, else Windows' own OpenSSH folder.
func (s *CDPService) SSHPath() string {
	c := s.GetConnSettings()
	if p := strings.TrimSpace(c.SSHPath); p != "" {
		return p
	}
	if p, err := exec.LookPath("ssh"); err == nil {
		return p
	}
	if root := os.Getenv("SystemRoot"); root != "" {
		p := filepath.Join(root, "System32", "OpenSSH", "ssh.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return "ssh"
}

// ── the RBV Browser ─────────────────────────────────────────────────────────────────────────────────────────────────

// BrowserState is the RBV Browser as the Connection page shows it.
type BrowserState struct {
	Running bool   `json:"running"`
	Browser string `json:"browser"`
	Port    int    `json:"port"`
	Tabs    int    `json:"tabs"`
	Profile string `json:"profile"`
	Error   string `json:"error"`
}

func (s *CDPService) rbvEndpoint() rbv.Endpoint {
	return rbv.Endpoint{Name: "RBV Browser", URL: fmt.Sprintf("http://127.0.0.1:%d", s.GetConnSettings().LocalPort)}
}

func (s *CDPService) rbvProfile() string {
	if p := strings.TrimSpace(s.GetConnSettings().BrowserProfile); p != "" {
		return p
	}
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base, _ = os.UserCacheDir()
	}
	return filepath.Join(base, "edge-rbv-debug") // the same profile the old shortcut used, so logins carry over
}

// RBVBrowser reports whether the RBV Browser answers on its debug port, and how many tabs it has.
func (s *CDPService) RBVBrowser() BrowserState {
	ep := s.rbvEndpoint()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	st := rbv.CheckEndpoint(ctx, ep)
	out := BrowserState{Running: st.Reachable, Browser: st.Browser, Port: s.GetConnSettings().LocalPort, Profile: s.rbvProfile(), Error: st.Error}
	if st.Reachable {
		if tabs, err := rbv.ListTabs(ctx, ep.URL); err == nil {
			out.Tabs = len(tabs)
		}
	}
	return out
}

// ensureRBVListed puts the RBV Browser in the Browsers list, so its tabs, screenshots and console work there too.
func (s *CDPService) ensureRBVListed() {
	ep := s.rbvEndpoint()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.cfg.Find(ep.URL); ok {
		return
	}
	for _, have := range s.cfg.Endpoints {
		if strings.EqualFold(have.Name, ep.Name) {
			return // a hand-made entry with this name on another port: leave it alone
		}
	}
	if s.cfg.Add(ep) == nil {
		_ = s.cfg.Save(s.path)
	}
}

// LaunchRBVBrowser starts Edge (or Chrome) on the debug port with the persistent RBV profile: logins stick between
// launches, and the user's main profile is never touched. --remote-allow-origins=* is what lets the server's rbv attach.
func (s *CDPService) LaunchRBVBrowser(startAddress string) (string, error) {
	s.rbvLaunchMu.Lock()
	defer s.rbvLaunchMu.Unlock()
	if s.RBVBrowser().Running {
		s.ensureRBVListed()
		return "The RBV Browser is already running.", nil
	}
	c := s.GetConnSettings()
	exe := strings.TrimSpace(c.BrowserPath)
	if exe == "" {
		var err error
		exe, err = rbv.FindBrowser(os.Getenv, func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && !info.IsDir()
		})
		if err != nil {
			s.log("error", "browser", "%v", err)
			return "", err
		}
	}
	profile := s.rbvProfile()
	if err := os.MkdirAll(profile, 0o700); err != nil {
		return "", err
	}
	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", c.LocalPort),
		"--remote-allow-origins=*",
		"--user-data-dir=" + profile,
		"--no-first-run",
		"--no-default-browser-check",
		// keep drawing while hidden or covered, so the live view and the agent's screenshots work with the browser
		// tucked away (Hide the browser); without it Chromium stops painting a window it thinks nobody can see
		"--disable-backgrounding-occluded-windows",
	}
	if a := strings.TrimSpace(startAddress); a != "" {
		u, err := rbv.NormalizeURL(a)
		if err != nil {
			return "", err
		}
		args = append(args, u)
	}
	cmd := exec.Command(exe, args...)
	if err := cmd.Start(); err != nil {
		s.log("error", "browser", "could not start %s: %v", exe, err)
		return "", fmt.Errorf("could not start %s: %w", exe, err)
	}
	go func() { _ = cmd.Wait() }()
	s.log("info", "browser", "starting the RBV Browser: %s (profile %s, port %d)", filepath.Base(exe), profile, c.LocalPort)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if st := s.RBVBrowser(); st.Running {
			s.ensureRBVListed()
			s.log("info", "browser", "RBV Browser answers on port %d (%s)", c.LocalPort, st.Browser)
			s.pushOverview()
			return "The RBV Browser is running.", nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	s.log("warn", "browser", "the browser started but port %d never answered", c.LocalPort)
	return "", fmt.Errorf("the browser started but its debug port %d did not answer. If an Edge window with the RBV profile was already open without debugging, close it and try again", c.LocalPort)
}

// CloseRBVBrowser asks the RBV Browser to close (like closing its window). The profile and its logins are kept.
func (s *CDPService) CloseRBVBrowser() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if !s.RBVBrowser().Running {
		return nil
	}
	err := rbv.CloseBrowser(ctx, s.rbvEndpoint().URL)
	s.log("info", "browser", "RBV Browser closed by the app")
	s.pushOverview()
	return err
}

// ── checks on the server ──────────────────────────────────────────────────────────────────────────────────────────────

// ServerOwner is the sshd session that holds the server port, as rbv tunnel status --json reports it.
type ServerOwner struct {
	PID         int    `json:"pid"`
	AgeSecs     int    `json:"ageSecs"`
	Title       string `json:"title"`
	Interactive bool   `json:"interactive"`
}

// ServerCheck is what the server itself says about the port the agent uses.
type ServerCheck struct {
	State     string       `json:"state"` // UP | NO_BROWSER | NO_TUNNEL | UNREACHABLE | ERROR
	Browser   string       `json:"browser"`
	Owner     *ServerOwner `json:"owner"`
	Port      int          `json:"port"`
	Detail    string       `json:"detail"`
	CheckedAt time.Time    `json:"checkedAt"`
}

func (s *CDPService) remote(ctx context.Context, command string) (string, int, error) {
	return rbv.RunRemote(ctx, s.GetConnSettings(), s.SSHPath(), command, prepareHidden)
}

// sshProblem turns ssh's own failure (exit 255) into one plain sentence.
func sshProblem(out string) string {
	for _, line := range strings.Split(out, "\n") {
		switch rbv.ClassifySSHLine(line) {
		case rbv.LineAuthFailed:
			return "The server refused this laptop's SSH key (the app cannot type a password)."
		case rbv.LineHostKey:
			return "ssh does not trust the server's host key yet. Use 'Open SSH terminal' once and answer yes."
		case rbv.LineNetwork:
			return "Cannot reach the server: " + strings.TrimPrefix(strings.TrimSpace(line), "ssh: ")
		}
	}
	if t := strings.TrimSpace(out); t != "" {
		return t
	}
	return "ssh could not connect."
}

// CheckServer asks the server (over a separate, short SSH login) whether its port reaches a browser. This is the real
// answer to "can the agent see my browser?": it is checked from the agent's side, not guessed from this laptop.
func (s *CDPService) CheckServer() ServerCheck {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := s.GetConnSettings()
	out, code, err := s.remote(ctx, fmt.Sprintf("RBV_PORT=%d %s tunnel status --json", c.RemotePort, c.RemoteRBV))
	chk := ServerCheck{Port: c.RemotePort, CheckedAt: time.Now()}
	switch {
	case err != nil:
		chk.State, chk.Detail = "ERROR", "Could not run ssh: "+err.Error()
	case code == 255:
		chk.State, chk.Detail = "UNREACHABLE", sshProblem(out)
	default:
		line := lastJSONLine(out)
		if line == "" || json.Unmarshal([]byte(line), &chk) != nil {
			chk.State = "ERROR"
			chk.Detail = "The server answered, but not with rbv's status. Is rbv at " + c.RemoteRBV + "? (" + firstLine(out) + ")"
		}
		chk.CheckedAt = time.Now()
	}
	switch chk.State {
	case "UP":
		chk.Detail = agentStart() + " can see your browser: the server's port " + fmt.Sprint(chk.Port) + " reaches " + chk.Browser + "."
	case "NO_BROWSER":
		chk.Detail = "The tunnel reaches the server, but no browser answers through it."
	case "NO_TUNNEL":
		chk.Detail = "Nothing is listening on the server's port " + fmt.Sprint(chk.Port) + ": the tunnel is not up."
	}
	s.mu.Lock()
	s.lastServer = chk
	s.mu.Unlock()
	lvl := "info"
	if chk.State != "UP" {
		lvl = "warn"
	}
	s.log(lvl, "server", "check from the server: %s. %s", chk.State, chk.Detail)
	s.pushOverview()
	return chk
}

func lastJSONLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "{") {
			return l
		}
	}
	return ""
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// ReleaseStale ends the sshd session holding the server port (rbv tunnel down). The server refuses if that session is an
// interactive terminal, so this can never close a window someone is typing in.
func (s *CDPService) ReleaseStale() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c := s.GetConnSettings()
	out, code, err := s.remote(ctx, fmt.Sprintf("RBV_PORT=%d %s tunnel down", c.RemotePort, c.RemoteRBV))
	if err != nil {
		return "", err
	}
	out = strings.TrimSpace(out)
	if code != 0 {
		if code == 255 {
			out = sshProblem(out)
		}
		s.log("warn", "server", "release refused (exit %d): %s", code, out)
		return "", errors.New(out)
	}
	s.log("info", "server", "release: %s", out)
	return out, nil
}

// ServerResult is the output of one command run on the server, for the server page's console.
type ServerResult struct {
	Command string    `json:"command"`
	Output  string    `json:"output"`
	Code    int       `json:"code"`
	Took    int64     `json:"tookMs"`
	At      time.Time `json:"at"`
}

// Only rbv's own arguments can be sent, from a small character set: no quotes, ; | & $ ` or redirection, so the
// console cannot become a general remote shell by accident.
var safeRBVArgs = regexp.MustCompile(`^[A-Za-z0-9 ._:/=,+@%-]*$`)

// RunRBV runs "rbv <args>" on the server and returns its output. RBV_PORT is set to the server port in Settings.
func (s *CDPService) RunRBV(args string) (ServerResult, error) {
	args = strings.TrimSpace(args)
	if strings.HasPrefix(args, "rbv ") {
		args = strings.TrimSpace(args[4:])
	}
	if args == "" {
		return ServerResult{}, errors.New("type an rbv command, for example: tunnel status")
	}
	if !safeRBVArgs.MatchString(args) {
		return ServerResult{}, errors.New("only plain rbv arguments can be sent (letters, digits, spaces and . _ : / = , + @ % -)")
	}
	c := s.GetConnSettings()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	start := time.Now()
	out, code, err := s.remote(ctx, fmt.Sprintf("RBV_PORT=%d %s %s", c.RemotePort, c.RemoteRBV, args))
	if err != nil {
		return ServerResult{}, err
	}
	if code == 255 && strings.TrimSpace(out) != "" && sshProblem(out) != strings.TrimSpace(out) {
		out = sshProblem(out) + "\n\n" + out
	}
	r := ServerResult{Command: "rbv " + args, Output: out, Code: code, Took: time.Since(start).Milliseconds(), At: time.Now()}
	s.log("info", "server", "rbv %s → exit %d (%d ms)", args, code, r.Took)
	return r, nil
}

// TestLogin checks that ssh can log in to the server without a password, and that rbv is there.
func (s *CDPService) TestLogin() ServerResult {
	c := s.GetConnSettings()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	out, code, err := s.remote(ctx, "echo login-ok; hostname; command -v "+c.RemoteRBV+" >/dev/null 2>&1 || test -x "+c.RemoteRBV+" && echo rbv-ok || echo rbv-missing")
	r := ServerResult{Command: "ssh " + c.Host, Code: code, Took: time.Since(start).Milliseconds(), At: time.Now()}
	switch {
	case err != nil:
		r.Output = "Could not run ssh (" + s.SSHPath() + "): " + err.Error()
	case code == 255:
		r.Output = sshProblem(out)
	case strings.Contains(out, "login-ok") && strings.Contains(out, "rbv-ok"):
		r.Output = "Logged in to " + strings.TrimSpace(strings.Split(out, "\n")[1]) + " without a password, and rbv is installed. The tunnel can run unattended."
	case strings.Contains(out, "login-ok"):
		r.Output = "Logged in, but rbv was not found at " + c.RemoteRBV + ". The tunnel works; the server checks will not."
	default:
		r.Output = firstLine(out)
	}
	s.log("info", "server", "login test: %s", r.Output)
	return r
}

// OpenSSHTerminal opens an ordinary console window running ssh to the server: the one place a host-key question or a
// password can be answered by hand. The tunnel itself never prompts.
func (s *CDPService) OpenSSHTerminal() error {
	c := s.GetConnSettings()
	args := []string{}
	if c.SSHPort > 0 {
		args = append(args, "-p", fmt.Sprint(c.SSHPort))
	}
	if strings.TrimSpace(c.IdentityFile) != "" {
		args = append(args, "-i", strings.TrimSpace(c.IdentityFile))
	}
	args = append(args, c.Host)
	s.log("info", "app", "opening an SSH terminal to %s", c.Host)
	return openConsole(s.SSHPath(), args)
}

// PublicKeys lists this laptop's SSH public keys (the .pub files in ~/.ssh), so one can be copied to the server's
// authorized_keys. Public keys are safe to show; private keys are never read.
func (s *CDPService) PublicKeys() []map[string]string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	matches, _ := filepath.Glob(filepath.Join(home, ".ssh", "*.pub"))
	out := []map[string]string{}
	for _, m := range matches {
		b, err := os.ReadFile(m)
		if err != nil || len(b) > 16<<10 {
			continue
		}
		out = append(out, map[string]string{"file": m, "key": strings.TrimSpace(string(b))})
	}
	return out
}

// ── the tunnel ──────────────────────────────────────────────────────────────────────────────────────────────────────

func (s *CDPService) initTunnel() {
	t := rbv.NewTunnel()
	t.Prepare = prepareHidden
	t.AfterStart = bindToApp
	t.OnStatus = func(st rbv.TunnelStatus) {
		s.mu.Lock()
		prev := s.lastTunState
		s.lastTunState = st.State
		s.mu.Unlock()
		if prev != st.State {
			lvl := "info"
			switch st.State {
			case rbv.TunRetrying:
				lvl = "warn"
			case rbv.TunNeedsFix:
				lvl = "error"
			}
			s.log(lvl, "tunnel", "%s: %s", st.State, st.Detail)
			if st.State == rbv.TunUp {
				go func() { time.Sleep(1500 * time.Millisecond); s.CheckServer() }() // confirm from the agent's side
			}
		}
		s.pushOverview()
	}
	t.OnLine = func(kind rbv.SSHLine, text string) {
		switch kind {
		case rbv.LineDebug, rbv.LineConnected:
			if s.GetConnSettings().Verbose {
				s.log("debug", "ssh", "%s", text)
			}
		case rbv.LineServerOpened:
			if s.GetConnSettings().ShowActivity {
				s.log("info", "activity", "the server opened a connection to your browser (%s, or a status check)", agent())
				if s.emit != nil {
					s.emit("server-activity", time.Now())
				}
			}
			if s.GetConnSettings().Verbose {
				s.log("debug", "ssh", "%s", text)
			}
		case rbv.LineAuthFailed, rbv.LineHostKey:
			s.log("error", "ssh", "%s", text)
		case rbv.LineNetwork, rbv.LineDropped, rbv.LineForwardBusy:
			s.log("warn", "ssh", "%s", text)
		default:
			s.log("info", "ssh", "%s", strings.TrimPrefix(text, "debug1: "))
		}
	}
	t.OnBusy = s.decideBusy
	s.tunnel = t
	go s.watchAccess(nil)
	s.initJourney()
}

// decideBusy runs when the server says its port is already taken. It asks the server who holds it:
//   - it reaches a browser: another SSH session (often the terminal you talk to the agent through, via a RemoteForward
//     line in ~/.ssh/config) already does the job. Wait, and take over if that session ends.
//   - it reaches no browser while this laptop's RBV Browser IS running: whatever holds it is not this laptop's live
//     session, so it is stale (a laptop that slept). With Auto-heal on, release it (never an interactive one).
func (s *CDPService) decideBusy(ctx context.Context) rbv.BusyVerdict {
	chk := s.CheckServer()
	switch chk.State {
	case "UP":
		return rbv.BusyCovered
	case "NO_TUNNEL":
		return rbv.BusyHealed // released in the meantime
	case "NO_BROWSER":
		if !s.GetConnSettings().AutoHeal {
			s.log("warn", "tunnel", "the server port is held by a forward that reaches no browser; Auto-heal is off")
			return rbv.BusyRetry
		}
		if !s.RBVBrowser().Running {
			s.log("info", "tunnel", "the server port reaches no browser, but the RBV Browser is closed here too: not treating it as stale")
			return rbv.BusyRetry
		}
		if chk.Owner != nil && chk.Owner.Interactive {
			s.log("warn", "tunnel", "the server port is held by an interactive SSH terminal (pid %d) that reaches no browser; leaving it alone", chk.Owner.PID)
			return rbv.BusyRetry
		}
		if _, err := s.ReleaseStale(); err == nil {
			return rbv.BusyHealed
		}
	}
	return rbv.BusyRetry
}

func (s *CDPService) startTunnel() error {
	c := s.GetConnSettings()
	ssh := s.SSHPath()
	if r := s.ensureRelay(c.LocalPort); r != nil {
		c.ViaPort = r.Port()
	}
	s.log("info", "tunnel", "starting: %s %s", ssh, strings.Join(rbv.TunnelArgs(c), " "))
	return s.tunnel.Start(c, ssh)
}

// ensureRelay starts the byte-counting relay once (it outlives tunnel restarts) and the sampler that sends "traffic"
// to the window. If it cannot listen, the tunnel goes straight to the browser and there is simply no traffic display.
func (s *CDPService) ensureRelay(browserPort int) *rbv.Relay {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.relay != nil {
		s.relay.SetTarget(browserPort)
		return s.relay
	}
	r, err := rbv.NewRelay(browserPort)
	if err != nil {
		go s.log("warn", "tunnel", "traffic meter unavailable (%v); forwarding straight to the browser", err)
		return nil
	}
	r.SetGate(accessGate{s})
	s.relay = r
	go s.sampleTraffic(r)
	return r
}

// sampleTraffic emits a "traffic" sample every 250 ms while anything is flowing or open, plus one quiet sample when
// it stops, so the window can animate the link without polling.
func (s *CDPService) sampleTraffic(r *rbv.Relay) {
	sm := r.Sampler()
	quiet := true
	for {
		time.Sleep(250 * time.Millisecond)
		t := sm.Sample()
		busy := t.ToBrowser > 0 || t.ToServer > 0 || t.Open > 0
		if (busy || !quiet) && s.emit != nil {
			s.emit("traffic", t)
		}
		quiet = !busy
		s.mu.Lock()
		s.lastTraffic = t
		closed := s.relay != r
		s.mu.Unlock()
		if closed {
			return
		}
	}
}

// GetTraffic is the latest traffic sample (for a window that opens mid-session).
func (s *CDPService) GetTraffic() rbv.Traffic {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastTraffic
}

// Connect is the one button: start the RBV Browser if it is not running (when that setting is on), then the tunnel.
// The server check runs by itself once the tunnel is up.
func (s *CDPService) Connect() (string, error) {
	c := s.GetConnSettings()
	if c.LaunchWithConnect && !s.RBVBrowser().Running {
		if _, err := s.LaunchRBVBrowser(""); err != nil {
			s.log("warn", "browser", "Connect could not start the RBV Browser: %v", err)
		}
	}
	if err := s.startTunnel(); err != nil {
		return "", err
	}
	return "Connecting to " + c.Host + "…", nil
}

// Disconnect stops the tunnel. The RBV Browser stays open.
func (s *CDPService) Disconnect() {
	s.log("info", "tunnel", "stopping (asked by the user)")
	s.tunnel.Stop()
	s.pushOverview()
}

// RestartTunnel stops and starts the tunnel with the current settings.
func (s *CDPService) RestartTunnel() error { return s.startTunnel() }

// ── the overview (Connection page, tray) ────────────────────────────────────────────────────────────────────────────

// Overview is everything the Connection page and the tray show.
type Overview struct {
	Tunnel   rbv.TunnelStatus `json:"tunnel"`
	Browser  BrowserState     `json:"browser"`
	Server   ServerCheck      `json:"server"`
	Host     string           `json:"host"`
	SSH      string           `json:"ssh"`
	Verdict  string           `json:"verdict"` // ok | partial | off | problem
	Headline string           `json:"headline"`
}

// GetOverview checks the browser now and combines it with the tunnel's and the server's last known state.
func (s *CDPService) GetOverview() Overview {
	o := Overview{Tunnel: s.tunnel.Status(), Browser: s.RBVBrowser(), Host: s.GetConnSettings().Host, SSH: s.SSHPath()}
	s.mu.Lock()
	o.Server = s.lastServer
	s.mu.Unlock()
	o.Verdict, o.Headline = verdict(o)
	return o
}

func verdict(o Overview) (string, string) {
	t := o.Tunnel.State
	switch {
	case t == rbv.TunNeedsFix:
		return "problem", "The tunnel stopped: " + o.Tunnel.Detail
	case (t == rbv.TunUp || t == rbv.TunCovered) && o.Browser.Running:
		return "ok", agentStart() + " can see your browser."
	case (t == rbv.TunUp || t == rbv.TunCovered) && !o.Browser.Running:
		return "partial", "The tunnel is up, but the RBV Browser is closed. Start it so " + agent() + " has something to see."
	case t == rbv.TunStopped && o.Browser.Running:
		return "off", "The RBV Browser is open, but the tunnel is off: " + agent() + " cannot see it yet."
	case t == rbv.TunStopped && o.Host == "":
		return "off", "No server address yet. Add it in Settings."
	case t == rbv.TunStopped:
		return "off", "Not connected. Press Connect."
	default:
		return "partial", o.Tunnel.Detail
	}
}

// pushOverview sends the overview to the window and the tray, at most every 300 ms (a burst of ssh lines must not
// flood the window with browser checks).
func (s *CDPService) pushOverview() {
	s.mu.Lock()
	if s.pushPending {
		s.mu.Unlock()
		return
	}
	s.pushPending = true
	s.mu.Unlock()
	go func() {
		time.Sleep(300 * time.Millisecond)
		s.mu.Lock()
		s.pushPending = false
		s.mu.Unlock()
		o := s.GetOverview()
		if s.emit != nil {
			s.emit("overview", o)
		}
		if s.onOverview != nil {
			s.onOverview(o)
		}
	}()
}

// SetOverviewHook lets main update the tray icon and tooltip on every change.
func (s *CDPService) SetOverviewHook(f func(Overview)) { s.onOverview = f }

// StartupConnect runs once at start: Auto-connect starts the tunnel (and the RBV Browser if that is on too).
func (s *CDPService) StartupConnect(force bool) {
	c := s.GetConnSettings()
	s.log("info", "app", "RBV Control %s started (config %s)", s.version, s.path)
	if !c.AutoConnect && !force {
		s.log("info", "app", "Auto-connect is off: press Connect when you want %s to see the browser", agent())
		s.pushOverview()
		return
	}
	if c.Host == "" {
		s.log("info", "app", "No server address yet: add it in Settings")
		s.pushOverview()
		return
	}
	if _, err := s.Connect(); err != nil {
		s.log("error", "tunnel", "could not start: %v", err)
	}
}

// ShutdownConn stops the tunnel and closes the RBV Browser: the browser belongs to the app (the user agreed to this when
// quitting; QuitNow has normally closed it already).
func (s *CDPService) ShutdownConn() {
	if s.tunnel != nil {
		s.tunnel.Stop()
	}
	s.mu.Lock()
	if s.relay != nil {
		s.relay.Close()
		s.relay = nil
	}
	s.mu.Unlock()
	if !s.updating.Load() { // an update restarts the app around the browser, it does not close it
		_ = s.CloseRBVBrowser()
	}
}
