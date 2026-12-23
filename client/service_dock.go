package main

// The docked side panel: RBV Control as a slim panel against the side of the RBV Browser window, moving, resizing,
// minimising and coming forward with it. The window work is platform code (dock_windows.go); the geometry is
// internal/rbv/dock.go. This file is the part the page talks to, and the remembered choice.

import (
	"errors"
	"sync"

	"rbvcontrol/internal/rbv"
)

// DockStatus is what the page shows about docking.
type DockStatus struct {
	Supported bool   `json:"supported"` // this platform can dock (Windows)
	Docked    bool   `json:"docked"`    // the user chose the docked panel
	Attached  bool   `json:"attached"`  // it is against the browser window right now
	Side      string `json:"side"`      // right | left
	Note      string `json:"note"`      // why it is not attached, in plain words
	// BrowserHidden: the RBV Browser is tucked away off screen (still running and drawing); the live view shows it.
	BrowserHidden bool `json:"browserHidden"`
}

// docker moves the real windows. Start and Stop are called from the page's thread of work, never concurrently.
type docker interface {
	Start(widthDIP int, side string) error
	Stop()
	Status() DockStatus
	// Saved is the window's place before it docked, so quitting while docked remembers the full-size window.
	Saved() (x, y, w, h int, ok bool)
	// HideBrowser tucks the RBV Browser away off screen, still running and drawing; ShowBrowser puts it back where it
	// was. Clicking it in the taskbar (or Alt+Tab) also brings it back.
	HideBrowser() error
	ShowBrowser()
	// Rescue brings back a browser window left off screen (the app was killed while the browser was hidden).
	Rescue()
}

type dockState struct {
	mu   sync.Mutex
	d    docker
	hook func(DockStatus)
}

// SetDockHook lets main.go mirror the state in the tray menu.
func (s *CDPService) SetDockHook(f func(DockStatus)) {
	s.dk.mu.Lock()
	s.dk.hook = f
	s.dk.mu.Unlock()
}

const defaultDockWidth = 380

// SetDocker is called once by main with the platform's docker.
func (s *CDPService) SetDocker(d docker) {
	s.dk.mu.Lock()
	s.dk.d = d
	s.dk.mu.Unlock()
}

func (s *CDPService) dockPrefs() rbv.DockPrefs {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := rbv.DockPrefs{Width: defaultDockWidth, Side: "right"}
	if s.cfg.Dock != nil {
		p = *s.cfg.Dock
	}
	if p.Width < 300 || p.Width > 640 {
		p.Width = defaultDockWidth
	}
	return p
}

func (s *CDPService) saveDockPrefs(f func(*rbv.DockPrefs)) {
	p := s.dockPrefs()
	f(&p)
	s.mu.Lock()
	s.cfg.Dock = &p
	_ = s.cfg.Save(s.path)
	s.mu.Unlock()
}

// GetDock is the docking state.
func (s *CDPService) GetDock() DockStatus {
	s.dk.mu.Lock()
	d := s.dk.d
	s.dk.mu.Unlock()
	if d == nil {
		return DockStatus{Note: "Docking is not available here."}
	}
	return d.Status()
}

// DockPanel turns the window into the panel beside the RBV Browser, and remembers that for the next start.
func (s *CDPService) DockPanel() (DockStatus, error) {
	s.dk.mu.Lock()
	d := s.dk.d
	s.dk.mu.Unlock()
	if d == nil {
		return DockStatus{Note: "Docking is not available here."}, nil
	}
	p := s.dockPrefs()
	if err := d.Start(p.Width, p.Side); err != nil {
		return d.Status(), err
	}
	s.saveDockPrefs(func(p *rbv.DockPrefs) { p.Docked = true })
	s.log("info", "app", "docked beside the RBV Browser")
	return d.Status(), nil
}

// UndockPanel gives the window back its full size and place.
func (s *CDPService) UndockPanel() DockStatus {
	s.dk.mu.Lock()
	d := s.dk.d
	s.dk.mu.Unlock()
	if d == nil {
		return DockStatus{}
	}
	d.Stop()
	s.saveDockPrefs(func(p *rbv.DockPrefs) { p.Docked = false })
	s.log("info", "app", "undocked")
	return d.Status()
}

// dockMoved is the docker reporting a width or side the user chose by hand, to remember.
func (s *CDPService) dockMoved(widthDIP int, side string) {
	s.saveDockPrefs(func(p *rbv.DockPrefs) {
		if widthDIP >= 300 && widthDIP <= 640 {
			p.Width = widthDIP
		}
		if side == "left" || side == "right" {
			p.Side = side
		}
	})
}

// dockChanged is the docker reporting a new state, for the page.
func (s *CDPService) dockChanged(st DockStatus) {
	if s.emit != nil {
		s.emit("dock", st)
	}
	s.dk.mu.Lock()
	h := s.dk.hook
	s.dk.mu.Unlock()
	if h != nil {
		h(st)
	}
}

// HideBrowser tucks the RBV Browser away; the page then shows the live view in its place.
func (s *CDPService) HideBrowser() (DockStatus, error) {
	s.dk.mu.Lock()
	d := s.dk.d
	s.dk.mu.Unlock()
	if d == nil {
		return DockStatus{}, errors.New("hiding the browser works on Windows")
	}
	if err := d.HideBrowser(); err != nil {
		return d.Status(), err
	}
	s.log("info", "browser", "RBV Browser hidden (still running; the live view shows it)")
	return d.Status(), nil
}

// ShowBrowser puts the hidden RBV Browser back where it was.
func (s *CDPService) ShowBrowser() DockStatus {
	s.dk.mu.Lock()
	d := s.dk.d
	s.dk.mu.Unlock()
	if d == nil {
		return DockStatus{}
	}
	d.ShowBrowser()
	return d.Status()
}

// StartDockedIfChosen docks at start-up unless Settings says to open the full window ("Start docked", on by default).
func (s *CDPService) StartDockedIfChosen() {
	if s.GetConnSettings().StartDocked {
		_, _ = s.DockPanel()
	}
}
