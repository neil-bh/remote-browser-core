package main

// The live view on Home: a small, frequently refreshed picture of the RBV Browser's tab, so the user sees what the agent
// sees without opening anything. It reads the RBV Browser over its own local debug port, never through the tunnel, so
// it is not the agent's traffic and never counts as the agent in the journey.

import (
	"context"
	"fmt"
	"sync"
	"time"

	"rbvcontrol/internal/rbv"
)

// LivePreview is one refresh of the live view.
type LivePreview struct {
	Running bool      `json:"running"` // the RBV Browser answers on its debug port
	Tabs    []rbv.Tab `json:"tabs"`    // its pages, most recently used first
	Tab     *rbv.Tab  `json:"tab"`     // the page in the picture
	Image   string    `json:"image"`   // a JPEG data URL, or "" when the capture failed
	At      time.Time `json:"at"`
	Error   string    `json:"error"`
}

var previewMu sync.Mutex // one capture at a time, however many callers

// GetLivePreview pictures the RBV Browser's page tabID, or (with "" or a tab that has gone) its most recently used page,
// at most maxWidth pixels wide.
func (s *CDPService) GetLivePreview(tabID string, maxWidth int) LivePreview {
	previewMu.Lock()
	defer previewMu.Unlock()
	ep := s.rbvEndpoint()
	out := LivePreview{At: time.Now(), Tabs: []rbv.Tab{}}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	tabs, err := rbv.ListTabs(ctx, ep.URL)
	cancel()
	if err != nil {
		out.Error = "The RBV Browser is closed."
		return out
	}
	out.Running = true
	s.ensureRBVListed() // so Save and the Browsers page accept its pages
	out.Tabs = tabs
	tab := pickPreviewTab(tabs, tabID)
	if tab == nil {
		out.Error = "No pages are open."
		return out
	}
	out.Tab = tab
	if maxWidth < 200 {
		maxWidth = 200
	} else if maxWidth > 1600 {
		maxWidth = 1600
	}
	ctx, cancel = context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	b64, err := rbv.CapturePreview(ctx, tab.WSURL, maxWidth, 72)
	if err != nil {
		out.Error = "The page did not draw a picture (is the browser minimised?)"
		if ctx.Err() == nil {
			out.Error = "Could not take a picture of the page: " + err.Error()
		}
		return out
	}
	out.Image = "data:image/jpeg;base64," + b64
	return out
}

// pickPreviewTab is the chosen page, or the most recently used one (the debug port lists pages in that order).
func pickPreviewTab(tabs []rbv.Tab, id string) *rbv.Tab {
	for i := range tabs {
		if id != "" && tabs[i].ID == id {
			return &tabs[i]
		}
	}
	if len(tabs) == 0 {
		return nil
	}
	return &tabs[0]
}

// ── the live stream ─────────────────────────────────────────────────────────────────────────────────────────────────
// While the live view is showing, the app follows the RBV Browser's current tab (or the one picked) and streams its
// screencast: the browser sends a picture only when the page changes, at most LiveFPS a second. Each picture goes to
// the page as a "live-frame" event and is then dropped: nothing is kept, in memory or on disk, beyond the latest one.

// LiveState is what the live view says around the picture.
type LiveState struct {
	Running bool      `json:"running"`
	Tabs    []rbv.Tab `json:"tabs"`
	Tab     *rbv.Tab  `json:"tab"`
	FPS     int       `json:"fps"`
	Error   string    `json:"error"`
}

// LiveFrame is one picture.
type LiveFrame struct {
	Image  string    `json:"image"` // JPEG data URL
	TabID  string    `json:"tabId"`
	Width  int       `json:"width"`
	Height int       `json:"height"`
	At     time.Time `json:"at"`
}

type liveRun struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	tabID  string // "" = follow the tab in use
	width  int
}

// StartLive starts (or re-aims) the live stream: tabID "" follows the tab in use; width is the picture's width in
// pixels.
func (s *CDPService) StartLive(tabID string, width int) {
	s.lv.mu.Lock()
	defer s.lv.mu.Unlock()
	if width < 240 {
		width = 240
	} else if width > 1600 {
		width = 1600
	}
	if s.lv.cancel != nil && s.lv.tabID == tabID && abs(s.lv.width-width) < 120 {
		return // already streaming that
	}
	if s.lv.cancel != nil {
		s.lv.cancel()
	}
	s.lv.tabID, s.lv.width = tabID, width
	ctx, cancel := context.WithCancel(context.Background())
	s.lv.cancel = cancel
	go s.liveLoop(ctx, tabID, width)
}

// StopLive ends the stream (the view is hidden, or the window is).
func (s *CDPService) StopLive() {
	s.lv.mu.Lock()
	defer s.lv.mu.Unlock()
	if s.lv.cancel != nil {
		s.lv.cancel()
		s.lv.cancel = nil
	}
}

// SetLiveRate saves the live view's rate (0 = paused, else 1..10 a second) and applies it at once.
func (s *CDPService) SetLiveRate(fps int) error {
	c := s.GetConnSettings()
	c.LiveFPS = fps
	if err := rbv.ValidateSavedSettings(c); err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg.Connection.LiveFPS = fps
	err := s.cfg.Save(s.path)
	s.mu.Unlock()
	s.lv.mu.Lock()
	running, tabID, width := s.lv.cancel != nil, s.lv.tabID, s.lv.width
	s.lv.mu.Unlock()
	if running {
		s.StopLive()
		s.StartLive(tabID, width)
	}
	return err
}

// SetLiveAlways saves whether the live view also shows while the browser is on screen.
func (s *CDPService) SetLiveAlways(on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cfg.Connection.LiveAlways = on
	return s.cfg.Save(s.path)
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func (s *CDPService) liveEmit(name string, v any) {
	if s.emit != nil {
		s.emit(name, v)
	}
}

// liveLoop re-reads the tab list every 1.5 s, (re)starts the screencast when the tab to show changes or the stream
// ended, and reports the state when it changes.
func (s *CDPService) liveLoop(ctx context.Context, pinned string, width int) {
	fps := s.GetConnSettings().LiveFPS
	var (
		castID   string
		castStop context.CancelFunc
		castDone chan struct{}
		lastKey  string
	)
	stopCast := func() {
		if castStop != nil {
			castStop()
			castStop, castID = nil, ""
		}
	}
	defer stopCast()
	report := func(st LiveState) {
		st.FPS = fps
		key := fmt.Sprintf("%v|%s|%v", st.Running, st.Error, st.Tab != nil)
		if st.Tab != nil {
			key += st.Tab.ID + st.Tab.Title + st.Tab.URL
		}
		for _, t := range st.Tabs {
			key += "|" + t.ID + t.Title
		}
		if key != lastKey {
			lastKey = key
			s.liveEmit("live-state", st)
		}
	}
	for {
		tctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		tabs, err := rbv.ListTabs(tctx, s.rbvEndpoint().URL)
		cancel()
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			stopCast()
			report(LiveState{Tabs: []rbv.Tab{}, Error: "The RBV Browser is closed."})
		default:
			s.ensureRBVListed()
			tab := pickPreviewTab(tabs, pinned)
			if tab == nil {
				stopCast()
				report(LiveState{Running: true, Tabs: tabs, Error: "No pages are open."})
				break
			}
			ended := castDone != nil && isClosed(castDone)
			if fps > 0 && (tab.ID != castID || ended) {
				stopCast()
				cctx, ccancel := context.WithCancel(ctx)
				castStop, castID, castDone = ccancel, tab.ID, make(chan struct{})
				go s.cast(cctx, *tab, width, fps, castDone)
			}
			if fps == 0 {
				stopCast()
				if tab.ID != castID { // paused: one still picture of the tab, so the view is not empty
					castID = tab.ID
					go s.still(ctx, *tab, width)
				}
			}
			report(LiveState{Running: true, Tabs: tabs, Tab: tab})
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func isClosed(c chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// cast streams one tab. A still picture is taken first, because the screencast only sends once the page changes.
func (s *CDPService) cast(ctx context.Context, tab rbv.Tab, width, fps int, done chan struct{}) {
	defer close(done)
	s.still(ctx, tab, width)
	gap := time.Second / time.Duration(fps)
	err := rbv.Screencast(ctx, tab.WSURL, width, width*2, 70, gap, func(f rbv.Frame) {
		s.liveEmit("live-frame", LiveFrame{Image: "data:image/jpeg;base64," + f.Data, TabID: tab.ID, Width: f.Width, Height: f.Height, At: time.Now()})
	})
	if err != nil && ctx.Err() == nil {
		s.log("debug", "browser", "live view stream ended: %v", err)
	}
}

func (s *CDPService) still(ctx context.Context, tab rbv.Tab, width int) {
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if b64, err := rbv.CapturePreview(cctx, tab.WSURL, width, 72); err == nil && ctx.Err() == nil {
		s.liveEmit("live-frame", LiveFrame{Image: "data:image/jpeg;base64," + b64, TabID: tab.ID, At: time.Now()})
	}
}
