package main

import (
	"testing"

	"rbvcontrol/internal/rbv"
)

type fakeDocker struct {
	started, stopped int
	width            int
	side             string
	st               DockStatus
}

func (f *fakeDocker) Start(w int, side string) error {
	f.started++
	f.width, f.side = w, side
	f.st = DockStatus{Supported: true, Docked: true, Attached: true, Side: side}
	return nil
}
func (f *fakeDocker) Stop()                             { f.stopped++; f.st.Docked, f.st.Attached = false, false }
func (f *fakeDocker) Status() DockStatus                { return f.st }
func (f *fakeDocker) Saved() (int, int, int, int, bool) { return 0, 0, 0, 0, false }
func (f *fakeDocker) HideBrowser() error                { f.st.BrowserHidden = true; return nil }
func (f *fakeDocker) ShowBrowser()                      { f.st.BrowserHidden = false }
func (f *fakeDocker) Rescue()                           {}

func TestDockStartsDockedAndRemembersShape(t *testing.T) {
	s := newTestService(t, "", 1)
	if !s.GetConnSettings().StartDocked {
		t.Fatal("start docked must be the default")
	}
	f := &fakeDocker{st: DockStatus{Supported: true}}
	s.SetDocker(f)
	if st, err := s.DockPanel(); err != nil || !st.Docked || f.width != defaultDockWidth || f.side != "right" {
		t.Fatalf("dock: %+v %v %+v", st, err, f)
	}
	s.dockMoved(450, "left") // the user made it wider and it moved to the left
	s.UndockPanel()

	// the next start docks again (undocking is for now, not for good), at the width and side it had
	s2, _ := NewCDPService(s.path)
	f2 := &fakeDocker{}
	s2.SetDocker(f2)
	s2.StartDockedIfChosen()
	if f2.started != 1 || f2.width != 450 || f2.side != "left" {
		t.Fatalf("must dock at start, 450 px on the left: %+v", f2)
	}

	// Settings › "Open docked beside the browser" off: it opens as the full window
	c := s2.GetConnSettings()
	c.StartDocked = false
	if _, err := s2.SaveConnSettings(c); err != nil {
		t.Fatal(err)
	}
	s3, _ := NewCDPService(s.path)
	f3 := &fakeDocker{}
	s3.SetDocker(f3)
	s3.StartDockedIfChosen()
	if f3.started != 0 {
		t.Fatal("start docked is off: must not dock at start")
	}
}

// Browsers listed by earlier versions (the built-in one, hand-added ones) are dropped at start: the RBV Browser is the
// only browser the app works with, so its page commands can reach nothing else.
func TestOldBrowsersAreDropped(t *testing.T) {
	s := newTestService(t, "", 9222)
	s.mu.Lock()
	s.cfg.Endpoints = append(s.cfg.Endpoints[:0],
		rbv.Endpoint{Name: "Built-in browser", URL: "http://127.0.0.1:9223"},
		rbv.Endpoint{Name: "RBV Browser", URL: "http://127.0.0.1:9222"},
		rbv.Endpoint{Name: "Chrome 9229", URL: "http://127.0.0.1:9229"})
	_ = s.cfg.Save(s.path)
	s.mu.Unlock()
	s2, err := NewCDPService(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if eps := s2.cfg.Endpoints; len(eps) != 1 || eps[0].URL != "http://127.0.0.1:9222" {
		t.Fatalf("kept %+v", eps)
	}
	if err := s2.checkPageURL("ws://127.0.0.1:9229/devtools/page/X"); err == nil {
		t.Fatal("a page of a dropped browser must be refused")
	}
}

// The live view's rate is saved and checked.
func TestLiveRateSaved(t *testing.T) {
	s := newTestService(t, "", 1)
	if s.GetConnSettings().LiveFPS != 2 || s.GetConnSettings().LiveAlways {
		t.Fatalf("defaults: %+v", s.GetConnSettings())
	}
	if err := s.SetLiveRate(5); err != nil || s.GetConnSettings().LiveFPS != 5 {
		t.Fatalf("rate 5: %v", err)
	}
	if err := s.SetLiveRate(30); err == nil {
		t.Fatal("30 a second must be refused")
	}
	s2, _ := NewCDPService(s.path)
	if s2.GetConnSettings().LiveFPS != 5 {
		t.Fatal("rate not kept")
	}
}
