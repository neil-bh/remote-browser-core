package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"rbvcontrol/internal/rbv"
)

// configured reports whether a browser address is in the list. Actions on a page only reach configured browsers.
func (s *CDPService) configured(endpointURL string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.cfg.Find(endpointURL)
	return ok
}

// checkPageURL allows a page command only on a page of a configured browser: the websocket must be loopback and
// must point at the host and port of an endpoint in the list. Anything else is refused, so the app never talks to an
// arbitrary local service.
func (s *CDPService) checkPageURL(wsURL string) error {
	if err := rbv.ValidateLoopbackWS(wsURL); err != nil {
		return err
	}
	u, err := url.Parse(wsURL)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ep := range s.cfg.Endpoints {
		if eu, err := url.Parse(ep.URL); err == nil && eu.Host == u.Host {
			return nil
		}
	}
	return errors.New("that page is not in a browser on the list")
}

// CloseTab closes one page of a configured browser.
func (s *CDPService) CloseTab(endpointURL, targetID string) error {
	if !s.configured(endpointURL) {
		return fmt.Errorf("%s is not a configured browser", endpointURL)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	return rbv.CloseTab(ctx, endpointURL, targetID)
}

// ReloadTab reloads one page.
func (s *CDPService) ReloadTab(wsURL string) error {
	if err := s.checkPageURL(wsURL); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return rbv.Reload(ctx, wsURL)
}

// HistoryStep moves a page back (-1) or forward (+1).
func (s *CDPService) HistoryStep(wsURL string, delta int) error {
	if err := s.checkPageURL(wsURL); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return rbv.Step(ctx, wsURL, delta)
}

// Eval runs a script in a page. It is off unless the user has turned "Allow scripts in pages" on in Options.
func (s *CDPService) Eval(wsURL, script string) (string, error) {
	if !s.GetSettings().AllowScript {
		return "", errors.New("running scripts in pages is off. Turn on 'Allow scripts in pages' in Options")
	}
	if err := s.checkPageURL(wsURL); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return rbv.Evaluate(ctx, wsURL, script)
}

// WatchPage starts the console and network stream for one page. Only one page is watched at a time: choosing another
// page, or closing the panel, stops the previous stream. Lines arrive as "cdp-entry" events.
func (s *CDPService) WatchPage(wsURL string) error {
	if err := s.checkPageURL(wsURL); err != nil {
		return err
	}
	s.StopWatch()
	ctx, cancel := context.WithCancel(context.Background())
	s.watchMu.Lock()
	s.watchCancel = cancel
	s.watchMu.Unlock()
	go func() {
		err := rbv.Watch(ctx, wsURL, func(e rbv.Entry) {
			if s.emit != nil {
				s.emit("cdp-entry", map[string]any{"target": wsURL, "entry": e})
			}
		})
		if err != nil && ctx.Err() == nil && s.emit != nil {
			s.emit("cdp-watch-ended", map[string]any{"target": wsURL, "error": err.Error()})
		}
	}()
	return nil
}

// StopWatch stops the stream started by WatchPage, if any.
func (s *CDPService) StopWatch() {
	s.watchMu.Lock()
	defer s.watchMu.Unlock()
	if s.watchCancel != nil {
		s.watchCancel()
		s.watchCancel = nil
	}
}

// SaveScreenshot writes a screenshot (a PNG data URL) to a file the user picks in the Save As dialog. It returns the
// path, or "" if the user cancelled.
func (s *CDPService) SaveScreenshot(dataURL, suggested string) (string, error) {
	if s.saveDialog == nil {
		return "", errors.New("the save dialog is not available")
	}
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		return "", errors.New("that is not a screenshot")
	}
	data, err := base64.StdEncoding.DecodeString(dataURL[len(prefix):])
	if err != nil {
		return "", err
	}
	path, err := s.saveDialog(suggested)
	if err != nil || path == "" {
		return "", err
	}
	if !strings.HasSuffix(strings.ToLower(path), ".png") {
		path += ".png"
	}
	return path, os.WriteFile(path, data, 0o600)
}

// GetWindowState returns where the window was last closed, or nil on the first run.
func (s *CDPService) GetWindowState() *rbv.WindowState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cfg.Window == nil {
		return nil
	}
	w := *s.cfg.Window
	return &w
}

// SaveWindowState remembers the window's place and size. Tiny sizes (a minimised window) are ignored.
func (s *CDPService) SaveWindowState(x, y, width, height int) error {
	if width < 200 || height < 200 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Window = &rbv.WindowState{X: x, Y: y, Width: width, Height: height}
	return s.cfg.Save(s.path)
}

// SetLastEndpoint remembers which browser the user had selected.
func (s *CDPService) SetLastEndpoint(endpointURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.LastEndpoint = endpointURL
	return s.cfg.Save(s.path)
}

// GetLastEndpoint returns the browser selected when the app last closed.
func (s *CDPService) GetLastEndpoint() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.LastEndpoint
}

// CleanStaleProfile deletes the throwaway "built-in browser" profile folder that versions before 0.10 could leave
// behind, so it does not sit on disk for ever. The built-in browser itself is gone: the RBV Browser is the only one.
func (s *CDPService) CleanStaleProfile() error {
	if _, err := os.Stat(s.builtInProfileDir()); err != nil {
		return nil
	}
	return s.cleanupProfile()
}

// Notice shows a message in the window's status bar.
func (s *CDPService) Notice(text string) {
	if s.emit != nil {
		s.emit("notice", text)
	}
}

// RunCommand carries out one command-line action and returns a message for the status bar.
func (s *CDPService) RunCommand(cmd rbv.Command) (string, error) {
	switch cmd.Kind {
	case "gui":
		return "", nil
	case "connect":
		return s.Connect()
	case "disconnect":
		s.Disconnect()
		return "Disconnected.", nil
	case "open":
		if !s.RBVBrowser().Running {
			return s.LaunchRBVBrowser(cmd.URL)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if _, err := rbv.NewTab(ctx, s.rbvEndpoint().URL, cmd.URL, s.GetSettings().NewTabInBackground); err != nil {
			return "", err
		}
		return "Opened " + cmd.URL + " in the RBV Browser", nil
	case "shot":
		s.ensureRBVListed()
		endpoint := s.rbvEndpoint().URL
		if cmd.Endpoint != "" {
			ep, ok := s.findEndpoint(cmd.Endpoint)
			if !ok {
				return "", fmt.Errorf("no browser called %q in the list", cmd.Endpoint)
			}
			endpoint = ep.URL
		}
		tabs, err := s.Tabs(endpoint)
		if err != nil {
			return "", err
		}
		tab, ok := pickTab(tabs, cmd.Match)
		if !ok {
			return "", errors.New("no open tab matches " + cmd.Match)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		b64, err := rbv.Capture(ctx, tab.WSURL, cmd.Full)
		if err != nil {
			return "", err
		}
		data, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return "", err
		}
		if err := os.MkdirAll(filepath.Dir(cmd.Out), 0o700); err != nil {
			return "", err
		}
		if err := os.WriteFile(cmd.Out, data, 0o600); err != nil {
			return "", err
		}
		return "Saved screenshot to " + cmd.Out, nil
	}
	return "", fmt.Errorf("unknown command %q", cmd.Kind)
}

// Handle runs a command from the command line of a second copy (or of this one at start) and reports the outcome.
func (s *CDPService) Handle(cmd rbv.Command) {
	msg, err := s.RunCommand(cmd)
	if err != nil {
		s.Notice("Command failed: " + err.Error())
		return
	}
	if msg != "" {
		s.Notice(msg)
	}
	if s.emit != nil {
		s.emit("refresh")
	}
}

func (s *CDPService) findEndpoint(nameOrURL string) (rbv.Endpoint, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ep, ok := s.cfg.Find(nameOrURL); ok {
		return ep, true
	}
	for _, ep := range s.cfg.Endpoints {
		if strings.EqualFold(ep.Name, nameOrURL) {
			return ep, true
		}
	}
	return rbv.Endpoint{}, false
}

// pickTab returns the first tab whose address or title contains match (case-insensitive), or the first tab if match is empty.
func pickTab(tabs []rbv.Tab, match string) (rbv.Tab, bool) {
	if len(tabs) == 0 {
		return rbv.Tab{}, false
	}
	if match == "" {
		return tabs[0], true
	}
	m := strings.ToLower(match)
	for _, t := range tabs {
		if strings.Contains(strings.ToLower(t.URL), m) || strings.Contains(strings.ToLower(t.Title), m) {
			return t, true
		}
	}
	return rbv.Tab{}, false
}
