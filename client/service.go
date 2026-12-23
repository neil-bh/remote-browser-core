package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	buildcfg "rbvcontrol/build"
	"rbvcontrol/internal/rbv"
)

// CDPService is the object the front end calls (Wails binds its exported methods as main.CDPService.*).
// Every method is a thin wrapper over internal/rbv, which holds the logic and the tests.
type CDPService struct {
	path string
	mu   sync.Mutex
	cfg  *rbv.Config

	// Quit handling: emit tells the window to ask; quit ends the app once the user has confirmed.
	quitting atomic.Bool
	emit     func(name string, data ...any)
	quit     func()

	// saveDialog asks the user where to save a file (the window's Save As dialog); nil before main attaches it.
	saveDialog func(suggested string) (string, error)

	// watchCancel stops the console and network stream of the page being watched.
	watchMu     sync.Mutex
	watchCancel context.CancelFunc

	version string // shown in Help > About

	// The connection side (service_conn.go): the in-app log, the tunnel to the server, the RBV Browser.
	logs         logBook
	tunnel       *rbv.Tunnel
	lastTraffic  rbv.Traffic
	relay        *rbv.Relay // byte-counting pass-through between ssh and the browser (traffic animation)
	lastServer   ServerCheck
	lastTunState string
	pushPending  bool
	onOverview   func(Overview)
	onAccess     func(AccessState)
	acc          access      // permission and the agent's activity (service_access.go)
	jr           journeyBook // what happens in the RBV Browser (service_journey.go)
	dk           dockState   // the docked side panel (service_dock.go)
	lv           liveRun     // the live view's stream (service_preview.go)
	up           updater     // updates from the server (service_update.go)
	updating     atomic.Bool // restarting into a new copy: the RBV Browser stays open
	rbvLaunchMu  sync.Mutex
}

// SetVersion records the build version for the About dialog.
func (s *CDPService) SetVersion(v string) { s.version = v }

// Brand is the build's brand.json, for the page.
func (s *CDPService) Brand() buildcfg.Config { return buildcfg.Current }

// AppVersion returns the build version.
func (s *CDPService) AppVersion() string { return s.version }

// Attach connects the service to the window (events, and asking the user) and to the app (quit and Save As). main calls
// it once the app exists.
func (s *CDPService) Attach(emit func(name string, data ...any), quit func(), saveDialog func(string) (string, error)) {
	s.emit, s.quit, s.saveDialog = emit, quit, saveDialog
}

// needsConfirm reports whether quitting should ask first: the RBV Browser is open (quitting closes it too) and the user
// has not said "don't ask again".
func (s *CDPService) needsConfirm() bool {
	return s.emit != nil && s.GetSettings().ConfirmQuit && s.RBVBrowser().Running
}

// RequestQuit is the one route for every way of quitting: tray › Quit, and the window's X when it does not hide to the
// tray. While the RBV Browser is open the window asks first, because quitting closes it as well.
func (s *CDPService) RequestQuit() {
	if s.quitting.Load() {
		return
	}
	if s.needsConfirm() {
		s.log("info", "app", "quit requested with the RBV Browser open: asking")
		s.emit("confirm-quit")
		return
	}
	s.QuitNow()
}

// IsQuitting reports whether the app has been told to close for good (after any confirmation).
func (s *CDPService) IsQuitting() bool { return s.quitting.Load() }

// ShouldQuit is Wails' last check before the app closes, a safety net for any route that skipped RequestQuit.
func (s *CDPService) ShouldQuit() bool {
	if s.quitting.Load() || !s.needsConfirm() {
		return true
	}
	s.emit("confirm-quit")
	return false
}

// QuitNow is the confirmed quit. The RBV Browser belongs to the app: a hidden one is put back on screen first (so it
// remembers a sensible place), then it is closed and the app quits. Sign-ins stay in its profile.
func (s *CDPService) QuitNow() {
	s.quitting.Store(true)
	s.log("info", "app", "quitting")
	s.StopLive()
	s.dk.mu.Lock()
	d := s.dk.d
	s.dk.mu.Unlock()
	if d != nil {
		d.ShowBrowser()
	}
	if err := s.CloseRBVBrowser(); err != nil {
		s.log("warn", "browser", "closing the RBV Browser: %v", err)
	}
	if s.quit != nil {
		s.quit()
	}
}

func NewCDPService(path string) (*CDPService, error) {
	cfg, err := rbv.LoadConfig(path)
	if err != nil {
		return nil, err
	}
	s := &CDPService{path: path, cfg: cfg}
	s.pruneEndpoints()
	s.initTunnel()
	return s, nil
}

// pruneEndpoints drops browsers listed by earlier versions (the built-in browser, ones added by hand): the RBV Browser
// is the only browser the app works with now, so its page commands reach nothing else.
func (s *CDPService) pruneEndpoints() {
	want := s.rbvEndpoint()
	s.mu.Lock()
	defer s.mu.Unlock()
	keep := s.cfg.Endpoints[:0]
	for _, ep := range s.cfg.Endpoints {
		if ep.URL == want.URL {
			keep = append(keep, ep)
		}
	}
	if len(keep) != len(s.cfg.Endpoints) {
		s.cfg.Endpoints = keep
		_ = s.cfg.Save(s.path)
	}
}

// Endpoints checks every configured endpoint and returns its status (reachable or the short reason).
func (s *CDPService) Endpoints() []rbv.Status {
	s.mu.Lock()
	eps := append([]rbv.Endpoint(nil), s.cfg.Endpoints...)
	s.mu.Unlock()
	out := make([]rbv.Status, 0, len(eps))
	for _, ep := range eps {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		out = append(out, rbv.CheckEndpoint(ctx, ep))
		cancel()
	}
	return out
}

// GetSettings returns the Options choices.
func (s *CDPService) GetSettings() rbv.Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Settings
}

// SaveSettings stores the Options choices in the config file.
func (s *CDPService) SaveSettings(st rbv.Settings) error {
	if err := rbv.ValidateSettings(st); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Settings = st
	return s.cfg.Save(s.path)
}

// Tabs lists the open pages of one CONFIGURED endpoint. An unknown URL is refused, so the UI can
// only ask the browsers the user has added.
func (s *CDPService) Tabs(endpointURL string) ([]rbv.Tab, error) {
	s.mu.Lock()
	_, ok := s.cfg.Find(endpointURL)
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%s is not a configured endpoint", endpointURL)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return rbv.ListTabs(ctx, endpointURL)
}

// Screenshot returns a PNG of one page as a data URL the <img> tag can show directly. full takes the whole page.
func (s *CDPService) Screenshot(wsURL string, full bool) (string, error) {
	if err := s.checkPageURL(wsURL); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	b64, err := rbv.Capture(ctx, wsURL, full)
	if err != nil {
		return "", err
	}
	if _, err := base64.StdEncoding.DecodeString(b64); err != nil {
		return "", fmt.Errorf("screenshot was not valid base64: %w", err)
	}
	return "data:image/png;base64," + b64, nil
}

// builtInProfileDir is the throwaway profile folder for the built-in browser. It is never the user's own profile.
func (s *CDPService) builtInProfileDir() string {
	return filepath.Join(filepath.Dir(s.path), "browser-temp-profile")
}

// cleanupProfile deletes the built-in browser's profile folder. Any browser process still using the folder is ended
// first (its child processes can outlive the main one), then the delete is retried for up to about 10 seconds while
// Windows releases its files. A folder that still cannot be deleted is reported, with its path.
func (s *CDPService) cleanupProfile() error {
	profile := s.builtInProfileDir()
	var err error
	for i := 0; i < 20; i++ {
		if i%4 == 0 {
			killProfileProcesses(profile)
		}
		if err = os.RemoveAll(profile); err == nil {
			if _, statErr := os.Stat(profile); os.IsNotExist(statErr) {
				return nil
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if err == nil {
		err = fmt.Errorf("the folder still exists")
	}
	return err
}
