package rbv

// The SSH reverse tunnel that carries this laptop's RBV Browser (127.0.0.1:9222) to the server, where the agent runs.
// It used to live in a separate window ("RBV Browser.bat" running ssh -N -R in a loop). It now runs inside the app:
// one supervised ssh.exe with no console window, its output read line by line into the app's log, its state worked
// out from what ssh says, and a reconnect loop that knows the difference between "try again shortly" (network),
// "someone else already carries the port" (another SSH session) and "this will never work until you fix something"
// (keys, host key). Platform-neutral; the Windows-only part (hiding the console) is injected through Prepare.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	buildcfg "rbvcontrol/build"
)

// ConnSettings are the connection choices, saved in the config file and edited on the Settings page.
type ConnSettings struct {
	Host               string `json:"host"`               // what you would type after "ssh": user@address or an ssh-config alias
	SSHPort            int    `json:"sshPort"`            // 0 = ssh's default (22, or the alias's own Port)
	IdentityFile       string `json:"identityFile"`       // "" = ssh's defaults and agent
	SSHPath            string `json:"sshPath"`            // "" = ssh on PATH (Windows ships it in System32\OpenSSH)
	RemotePort         int    `json:"remotePort"`         // the port the agent uses on the server (rbv's RBV_PORT, 9222)
	LocalPort          int    `json:"localPort"`          // the RBV Browser's debug port on this laptop (9222)
	KeepAliveSecs      int    `json:"keepAliveSecs"`      // ServerAliveInterval: how fast a dead link is noticed
	RetrySecs          int    `json:"retrySecs"`          // first wait before reconnecting (doubles, up to 60 s)
	AutoConnect        bool   `json:"autoConnect"`        // start the tunnel when the app opens
	LaunchWithConnect  bool   `json:"launchWithConnect"`  // Connect also starts the RBV Browser if it is not running
	AutoHeal           bool   `json:"autoHeal"`           // release a stale forward left on the server, then retry
	RemoteRBV          string `json:"remoteRbv"`          // the rbv command on the server
	Verbose            bool   `json:"verbose"`            // show ssh's debug lines in the log
	BrowserProfile     string `json:"browserProfile"`     // "" = %LOCALAPPDATA%\edge-rbv-debug (the shortcut's profile)
	BrowserPath        string `json:"browserPath"`        // "" = find Edge, then Chrome
	CloseBrowserOnQuit bool   `json:"closeBrowserOnQuit"` // no longer used (0.10): quitting always closes the RBV Browser, after asking
	StartWithWindows   bool   `json:"startWithWindows"`   // registered in HKCU\...\Run, starts in the tray
	CloseToTray        bool   `json:"closeToTray"`        // no longer used (0.12): the X quits
	ShowActivity       bool   `json:"showActivity"`       // flag each time the server opens a connection to the browser

	// Permission (the Home page): what the agent may do without asking.
	Access               string `json:"access"`               // "ask" (default): the agent asks first · "always" · "off"
	GrantMins            int    `json:"grantMins"`            // "Allow for a while" lasts this long (minutes)
	StartBrowserOnDemand bool   `json:"startBrowserOnDemand"` // start the RBV Browser when the agent is allowed in and it is closed

	// The browser journey: what happens in the RBV Browser, whoever does it (tabs, sites, sign-ins, downloads).
	Journey     bool `json:"journey"`     // record it
	JourneyDays int  `json:"journeyDays"` // keep it on disk this many days; 0 = only while the app runs

	// StartDocked: the window opens as the slim panel beside the RBV Browser (Undock gives the full window for now).
	StartDocked bool `json:"startDocked"`

	// The live view on Home (the browser's own screencast). It shows while the browser is hidden, or always.
	LiveAlways bool `json:"liveAlways"` // also while the browser is on screen
	LiveFPS    int  `json:"liveFps"`    // at most this many pictures a second: 1, 2, 5 or 10 (0 = paused)

	// ViaPort, when set, is the app's byte-counting relay (see Relay): ssh forwards there instead of straight to
	// LocalPort, and the relay passes everything on to LocalPort. Not saved; the app sets it for each start.
	ViaPort int `json:"-"`
}

// DefaultConnSettings is a new install: the build's server address (usually none yet), 9222 both ends.
func DefaultConnSettings() ConnSettings {
	return ConnSettings{
		Host: buildcfg.Current.DefaultServerAddress, RemotePort: 9222, LocalPort: 9222, KeepAliveSecs: 15, RetrySecs: 5,
		AutoConnect: true, LaunchWithConnect: true, AutoHeal: true, RemoteRBV: "~/.local/bin/rbv",
		ShowActivity: true,
		Access:       "ask", GrantMins: 60, StartBrowserOnDemand: true,
		Journey: true, JourneyDays: 7, StartDocked: true, LiveFPS: 2,
	}
}

var (
	safeHost   = regexp.MustCompile(`^[A-Za-z0-9._@:\[\]%-]+$`)
	safeRemote = regexp.MustCompile(`^[A-Za-z0-9._/~-]+$`)
)

// ValidateConnSettings refuses anything ssh would read as an option (a value starting with "-") or a remote command
// that is more than a path, so a typo in Settings can never become a different command line.
func ValidateConnSettings(c ConnSettings) error {
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("the server's address is empty (for example user@your-server)")
	}
	return ValidateSavedSettings(c)
}

// ValidateSavedSettings is the same check for what may be kept in the settings file: a new install has no address yet,
// and must still be able to save its other choices (the access mode above all).
func ValidateSavedSettings(c ConnSettings) error {
	h := strings.TrimSpace(c.Host)
	if h != "" && (strings.HasPrefix(h, "-") || !safeHost.MatchString(h)) {
		return fmt.Errorf("%q is not a host ssh can use (letters, digits, . @ : - only)", h)
	}
	for name, p := range map[string]int{"server port": c.RemotePort, "browser port": c.LocalPort} {
		if p < 1 || p > 65535 {
			return fmt.Errorf("%s %d is not a port number", name, p)
		}
	}
	if c.SSHPort < 0 || c.SSHPort > 65535 {
		return fmt.Errorf("SSH port %d is not a port number", c.SSHPort)
	}
	if c.KeepAliveSecs < 5 || c.KeepAliveSecs > 300 {
		return errors.New("keep-alive must be between 5 and 300 seconds")
	}
	if c.RetrySecs < 1 || c.RetrySecs > 300 {
		return errors.New("retry wait must be between 1 and 300 seconds")
	}
	for name, v := range map[string]string{"identity file": c.IdentityFile, "ssh path": c.SSHPath, "browser path": c.BrowserPath, "browser profile": c.BrowserProfile} {
		if strings.HasPrefix(strings.TrimSpace(v), "-") {
			return fmt.Errorf("the %s cannot start with '-'", name)
		}
	}
	switch c.Access {
	case "", "ask", "always", "off":
	default:
		return fmt.Errorf("access must be ask, always or off (not %q)", c.Access)
	}
	if c.GrantMins < 0 || c.GrantMins > 24*60 {
		return errors.New("the allow-for time must be between 1 minute and 24 hours")
	}
	if c.LiveFPS < 0 || c.LiveFPS > 10 {
		return errors.New("the live view rate must be 0 to 10 pictures a second")
	}
	if c.JourneyDays < 0 || c.JourneyDays > 365 {
		return errors.New("the journey can be kept for 0 to 365 days")
	}
	if !safeRemote.MatchString(c.RemoteRBV) {
		return errors.New("the rbv command on the server must be a plain path, for example ~/.local/bin/rbv")
	}
	return nil
}

// sshBase is what every ssh run shares: never prompt (there is no terminal to answer), give up on a dead address fast.
func sshBase(c ConnSettings) []string {
	args := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	if c.SSHPort > 0 {
		args = append(args, "-p", strconv.Itoa(c.SSHPort))
	}
	if strings.TrimSpace(c.IdentityFile) != "" {
		args = append(args, "-i", strings.TrimSpace(c.IdentityFile))
	}
	return args
}

// TunnelArgs is the ssh command line for the tunnel. -v is always on: the debug lines are how the app knows the
// forward is really up ("remote forward success") and when the server opens a connection through it. They reach the
// log only when Verbose is set.
func TunnelArgs(c ConnSettings) []string {
	args := append(sshBase(c), "-N", "-v",
		"-o", "ExitOnForwardFailure=yes",
		"-o", "ServerAliveInterval="+strconv.Itoa(c.KeepAliveSecs),
		"-o", "ServerAliveCountMax=3",
		"-R", fmt.Sprintf("%d:127.0.0.1:%d", c.RemotePort, forwardTo(c)))
	return append(args, strings.TrimSpace(c.Host))
}

func forwardTo(c ConnSettings) int {
	if c.ViaPort > 0 {
		return c.ViaPort
	}
	return c.LocalPort
}

// RemoteArgs runs one command on the server. ClearAllForwardings stops a RemoteForward line in ~/.ssh/config from being
// applied to a quick check (it would otherwise grab, or fight over, the very port being checked).
func RemoteArgs(c ConnSettings, remote string) []string {
	args := append(sshBase(c), "-o", "ClearAllForwardings=yes", "-T")
	return append(args, strings.TrimSpace(c.Host), remote)
}

// SSHLine is one line of ssh output, sorted into what it means for the tunnel.
type SSHLine int

const (
	LineOther         SSHLine = iota
	LineDebug                 // a -v line with nothing the app acts on
	LineConnected             // TCP connected, authenticating
	LineAuthenticated         // logged in
	LineForwardUp             // the server is now listening on the port: the tunnel is up
	LineForwardBusy           // the server port is already taken (another session, or a stale one)
	LineServerOpened          // the server opened a connection through the tunnel (the agent, or a status check)
	LineAuthFailed            // key refused: will not fix itself
	LineHostKey               // unknown or changed host key: will not fix itself
	LineNetwork               // cannot reach the server: try again
	LineDropped               // the link died: try again
)

// ClassifySSHLine reads one line of ssh's output (with -v).
func ClassifySSHLine(line string) SSHLine {
	l := strings.ToLower(line)
	switch {
	case strings.Contains(l, "remote forward success"):
		return LineForwardUp
	case strings.Contains(l, "remote port forwarding failed"), strings.Contains(l, "error: remote port forwarding"):
		return LineForwardBusy
	case strings.Contains(l, "client_request_forwarded_tcpip"):
		return LineServerOpened
	case strings.Contains(l, "permission denied"), strings.Contains(l, "too many authentication failures"),
		strings.Contains(l, "no more authentication methods"):
		return LineAuthFailed
	case strings.Contains(l, "host key verification failed"), strings.Contains(l, "remote host identification has changed"),
		strings.Contains(l, "no ed25519 host key is known"), strings.Contains(l, "host key is known for") && strings.Contains(l, "no "):
		return LineHostKey
	case strings.Contains(l, "could not resolve hostname"), strings.Contains(l, "connection refused"),
		strings.Contains(l, "connection timed out"), strings.Contains(l, "network is unreachable"),
		strings.Contains(l, "no route to host"), strings.Contains(l, "operation timed out"):
		return LineNetwork
	case strings.Contains(l, "timeout, server") && strings.Contains(l, "not responding"),
		strings.Contains(l, "connection reset"), strings.Contains(l, "broken pipe"),
		strings.Contains(l, "closed by remote host"), strings.Contains(l, "client_loop: send disconnect"):
		return LineDropped
	case strings.Contains(l, "authenticated to"):
		return LineAuthenticated
	case strings.Contains(l, "connection established"):
		return LineConnected
	case strings.HasPrefix(l, "debug1:"), strings.HasPrefix(l, "debug2:"), strings.HasPrefix(l, "debug3:"):
		return LineDebug
	}
	return LineOther
}

// Tunnel states, as the window shows them.
const (
	TunStopped    = "stopped"    // not running (never started, or stopped)
	TunConnecting = "connecting" // ssh is running, the forward is not confirmed yet
	TunUp         = "up"         // the server is listening on the port, through this app
	TunCovered    = "covered"    // another SSH session already carries the port; this app waits to take over
	TunRetrying   = "retrying"   // waiting before the next attempt
	TunNeedsFix   = "needs-fix"  // stopped on an error that retrying cannot fix (key, host key)
)

// TunnelStatus is the tunnel's state for the window, the tray and the log.
type TunnelStatus struct {
	State        string    `json:"state"`
	Detail       string    `json:"detail"`
	Fix          string    `json:"fix"`          // what to do, for needs-fix
	Since        time.Time `json:"since"`        // when this state began
	UpSince      time.Time `json:"upSince"`      // when the current up period began (zero if not up)
	Attempts     int       `json:"attempts"`     // attempts since the last time it was up
	NextTry      time.Time `json:"nextTry"`      // when retrying: the next attempt
	PID          int       `json:"pid"`          // the running ssh, 0 if none
	ServerOpens  int       `json:"serverOpens"`  // connections the server opened through this tunnel (this session)
	LastServerAt time.Time `json:"lastServerAt"` // the last one
	Command      string    `json:"command"`      // the ssh command line, for the log and for copying
}

// BusyVerdict is what the app decided after the server said the port was taken.
type BusyVerdict int

const (
	BusyRetry   BusyVerdict = iota // unknown: wait the normal time and try again
	BusyCovered                    // another live session carries it: wait longer, take over if it drops
	BusyHealed                     // a stale forward was released: try again now
)

// Tunnel supervises one ssh process at a time.
type Tunnel struct {
	// Prepare adjusts each ssh command before it starts (on Windows: no console window). AfterStart runs once it
	// has started (on Windows: put it in a job object, so ssh ends even if the app is killed).
	Prepare    func(*exec.Cmd)
	AfterStart func(*exec.Cmd)
	// OnStatus is called on every state change. OnLine receives each output line with its meaning.
	OnStatus func(TunnelStatus)
	OnLine   func(kind SSHLine, text string)
	// OnBusy decides what to do when the server port is already taken. Nil means BusyRetry.
	OnBusy func(ctx context.Context) BusyVerdict
	// Sleep waits between attempts; tests replace it.
	Sleep func(ctx context.Context, d time.Duration) bool

	mu      sync.Mutex
	st      TunnelStatus
	cancel  context.CancelFunc
	done    chan struct{}
	cfg     ConnSettings
	sshPath string
}

// NewTunnel returns a stopped tunnel.
func NewTunnel() *Tunnel {
	return &Tunnel{st: TunnelStatus{State: TunStopped, Since: time.Now()}}
}

// Status returns a copy of the current state.
func (t *Tunnel) Status() TunnelStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.st
}

// Running reports whether the supervisor is active (in any state but stopped and needs-fix).
func (t *Tunnel) Running() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cancel != nil
}

func (t *Tunnel) set(f func(*TunnelStatus)) {
	t.mu.Lock()
	prev := t.st.State
	f(&t.st)
	if t.st.State != prev {
		t.st.Since = time.Now()
	}
	st := t.st
	t.mu.Unlock()
	if t.OnStatus != nil {
		t.OnStatus(st)
	}
}

// Start begins (or restarts with new settings) the supervised tunnel. sshPath is the ssh executable to run.
func (t *Tunnel) Start(cfg ConnSettings, sshPath string) error {
	if err := ValidateConnSettings(cfg); err != nil {
		return err
	}
	t.Stop()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	t.mu.Lock()
	t.cancel, t.done, t.cfg, t.sshPath = cancel, done, cfg, sshPath
	t.st.Attempts, t.st.Fix = 0, ""
	t.st.Command = sshPath + " " + strings.Join(TunnelArgs(cfg), " ")
	t.mu.Unlock()
	go func() {
		defer close(done)
		t.loop(ctx)
	}()
	return nil
}

// Stop ends the tunnel and waits for ssh to exit.
func (t *Tunnel) Stop() {
	t.mu.Lock()
	cancel, done := t.cancel, t.done
	t.cancel, t.done = nil, nil
	t.mu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	<-done
	t.set(func(s *TunnelStatus) {
		s.State, s.Detail, s.PID, s.UpSince, s.NextTry = TunStopped, "Stopped.", 0, time.Time{}, time.Time{}
	})
}

func (t *Tunnel) sleep(ctx context.Context, d time.Duration) bool {
	if t.Sleep != nil {
		return t.Sleep(ctx, d)
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

// attempt is what one run of ssh ended with.
type attempt struct {
	wasUp    bool
	busy     bool
	auth     bool
	hostKey  bool
	network  string
	lastLine string
	exitErr  error
}

func (t *Tunnel) loop(ctx context.Context) {
	t.mu.Lock()
	cfg, sshPath := t.cfg, t.sshPath
	t.mu.Unlock()
	wait := time.Duration(cfg.RetrySecs) * time.Second
	for ctx.Err() == nil {
		t.set(func(s *TunnelStatus) {
			s.State, s.Detail, s.NextTry = TunConnecting, "Connecting to "+cfg.Host+"…", time.Time{}
			s.Attempts++
		})
		a := t.runOnce(ctx, cfg, sshPath)
		if ctx.Err() != nil {
			return
		}
		if a.wasUp {
			wait = time.Duration(cfg.RetrySecs) * time.Second // it worked: the next drop starts the backoff again
		}
		switch {
		case a.auth:
			t.needsFix("The server refused this laptop's SSH key.",
				"Use Settings › Connection › Test login. The key this app uses must be in ~/.ssh/authorized_keys on the server, and ssh must log in without a password (the app cannot type one).")
			return
		case a.hostKey:
			t.needsFix("ssh does not trust the server's host key yet (or it changed).",
				"Click 'Open SSH terminal', connect once and answer 'yes' to the host-key question, then Connect again.")
			return
		case a.busy:
			v := BusyRetry
			if t.OnBusy != nil {
				t.set(func(s *TunnelStatus) { s.Detail = "The server port is taken. Asking the server who holds it…" })
				v = t.OnBusy(ctx)
			}
			switch v {
			case BusyHealed:
				t.retryIn(ctx, 2*time.Second, "Released a stale forward on the server. Reconnecting…")
				continue
			case BusyCovered:
				if !t.waitState(ctx, TunCovered, 30*time.Second, "Another SSH session already carries the tunnel, and it reaches this browser. "+buildcfg.Current.AgentStart()+" can see it. This app takes over if that session drops.") {
					return
				}
				continue
			}
			if !t.retryIn(ctx, wait, "The server port is taken by another session that does not reach this browser.") {
				return
			}
		default:
			why := "The connection ended."
			if a.network != "" {
				why = a.network
			} else if a.lastLine != "" {
				why = a.lastLine
			}
			if !t.retryIn(ctx, wait, why) {
				return
			}
		}
		if !a.wasUp {
			wait *= 2
			if wait > 60*time.Second {
				wait = 60 * time.Second
			}
		}
	}
}

func (t *Tunnel) needsFix(detail, fix string) {
	t.mu.Lock()
	cancel := t.cancel
	t.cancel, t.done = nil, nil // the loop is ending by itself; Start begins a new one
	t.mu.Unlock()
	if cancel != nil {
		defer cancel()
	}
	t.set(func(s *TunnelStatus) {
		s.State, s.Detail, s.Fix, s.PID, s.UpSince, s.NextTry = TunNeedsFix, detail, fix, 0, time.Time{}, time.Time{}
	})
}

func (t *Tunnel) retryIn(ctx context.Context, d time.Duration, why string) bool {
	return t.waitState(ctx, TunRetrying, d, why)
}

func (t *Tunnel) waitState(ctx context.Context, state string, d time.Duration, why string) bool {
	t.set(func(s *TunnelStatus) {
		s.State, s.Detail, s.PID, s.UpSince, s.NextTry = state, why, 0, time.Time{}, time.Now().Add(d)
	})
	return t.sleep(ctx, d)
}

func (t *Tunnel) runOnce(ctx context.Context, cfg ConnSettings, sshPath string) attempt {
	var a attempt
	cmd := exec.CommandContext(ctx, sshPath, TunnelArgs(cfg)...)
	cmd.WaitDelay = 3 * time.Second
	if t.Prepare != nil {
		t.Prepare(cmd)
	}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	if err := cmd.Start(); err != nil {
		pw.Close()
		a.network = "Could not start ssh (" + sshPath + "): " + err.Error()
		if t.OnLine != nil {
			t.OnLine(LineOther, a.network)
		}
		return a
	}
	if t.AfterStart != nil {
		t.AfterStart(cmd)
	}
	t.set(func(s *TunnelStatus) { s.PID = cmd.Process.Pid })
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait(); pw.Close() }()

	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		kind := ClassifySSHLine(line)
		if t.OnLine != nil {
			t.OnLine(kind, line)
		}
		switch kind {
		case LineForwardUp:
			a.wasUp = true
			t.set(func(s *TunnelStatus) {
				s.State, s.Detail, s.Attempts, s.UpSince = TunUp,
					fmt.Sprintf("The server is listening on port %d, carried to this browser's port %d.", cfg.RemotePort, cfg.LocalPort), 0, time.Now()
			})
		case LineServerOpened:
			t.set(func(s *TunnelStatus) { s.ServerOpens++; s.LastServerAt = time.Now() })
		case LineForwardBusy:
			a.busy = true
		case LineAuthFailed:
			a.auth = true
		case LineHostKey:
			a.hostKey = true
		case LineNetwork:
			a.network = strings.TrimPrefix(line, "ssh: ")
		case LineAuthenticated:
			t.set(func(s *TunnelStatus) {
				s.Detail = "Logged in to the server. Asking it to listen on port " + strconv.Itoa(cfg.RemotePort) + "…"
			})
		}
		if kind != LineDebug && kind != LineServerOpened && strings.TrimSpace(line) != "" {
			a.lastLine = strings.TrimPrefix(line, "debug1: ")
		}
	}
	a.exitErr = <-waited
	return a
}

// RunRemote runs one command on the server and returns its output and exit code. A code of -1 means ssh itself failed
// to run; 255 is ssh's own "could not connect or log in".
func RunRemote(ctx context.Context, cfg ConnSettings, sshPath, remote string, prepare func(*exec.Cmd)) (string, int, error) {
	if err := ValidateConnSettings(cfg); err != nil {
		return "", -1, err
	}
	cmd := exec.CommandContext(ctx, sshPath, RemoteArgs(cfg, remote)...)
	cmd.WaitDelay = 2 * time.Second
	if prepare != nil {
		prepare(cmd)
	}
	out, err := cmd.CombinedOutput()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
			err = nil
		} else {
			return string(out), -1, err
		}
	}
	return string(out), code, nil
}
