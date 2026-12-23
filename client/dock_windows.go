//go:build windows

package main

// Docking on Windows. Every 50 ms, while docked:
//   - find the RBV Browser's window: the top-level Chromium window of the process that listens on the debug port;
//   - put the panel against its side (internal/rbv PlanDock), moving or resizing the browser only when it must and
//     only when no mouse button is held, so it never fights a drag;
//   - follow it: a moved or resized browser takes the panel along; a dragged panel takes the browser along;
//   - minimise with it, step aside while it is full screen, and come forward with it (z-order only, never focus).
// Rectangles are the visible bounds (DWM extended frame), so the two windows meet edge to edge on Windows 10 and 11.

import (
	"errors"
	"sync"
	"time"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"

	"rbvcontrol/internal/rbv"
)

var (
	user32                  = windows.NewLazySystemDLL("user32.dll")
	procGetWindowRect       = user32.NewProc("GetWindowRect")
	procSetWindowPos        = user32.NewProc("SetWindowPos")
	procShowWindow          = user32.NewProc("ShowWindow")
	procIsIconic            = user32.NewProc("IsIconic")
	procIsZoomed            = user32.NewProc("IsZoomed")
	procGetWindow           = user32.NewProc("GetWindow")
	procGetWindowTextLength = user32.NewProc("GetWindowTextLengthW")
	procMonitorFromWindow   = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfo      = user32.NewProc("GetMonitorInfoW")
	procGetDpiForWindow     = user32.NewProc("GetDpiForWindow")
	procGetAsyncKeyState    = user32.NewProc("GetAsyncKeyState")
	procGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	iphlpapi                = windows.NewLazySystemDLL("iphlpapi.dll")
	procGetExtendedTcpTable = iphlpapi.NewProc("GetExtendedTcpTable")
)

const (
	swpNoSize        = 0x0001
	swpNoMove        = 0x0002
	swpNoZOrder      = 0x0004
	swpNoActivate    = 0x0010
	swpNoOwnerZOrder = 0x0200
	swRestore        = 9
	swShowNoActivate = 4
	swShowMinNoActiv = 7
	gwOwner          = 4
	vkLButton        = 0x01
	monitorNearest   = 2
	monitorNull      = 0
	swMaximize       = 3
	smXVirtual       = 76
	smCXVirtual      = 78
)

// onAnyScreen is false for a window that lies wholly outside every monitor.
func onAnyScreen(h windows.HWND) bool {
	m, _, _ := procMonitorFromWindow.Call(uintptr(h), monitorNull)
	return m != 0
}

// offScreen is a place just to the right of every monitor, for a window of r's size.
func offScreen(r rbv.Rect) rbv.Rect {
	x, _, _ := procGetSystemMetrics.Call(smXVirtual)
	w, _, _ := procGetSystemMetrics.Call(smCXVirtual)
	l := int(int32(x)) + int(int32(w)) + 400
	return rbv.Rect{L: l, T: r.T, R: l + r.W(), B: r.B}
}

type monitorInfo struct {
	Size    uint32
	Monitor windows.Rect
	Work    windows.Rect
	Flags   uint32
}

func toRect(r windows.Rect) rbv.Rect {
	return rbv.Rect{L: int(r.Left), T: int(r.Top), R: int(r.Right), B: int(r.Bottom)}
}

func windowRect(h windows.HWND) rbv.Rect {
	var r windows.Rect
	procGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&r)))
	return toRect(r)
}

// frameRect is the visible part of a window (without the invisible resize border Windows 10/11 adds).
func frameRect(h windows.HWND) rbv.Rect {
	var r windows.Rect
	if windows.DwmGetWindowAttribute(h, windows.DWMWA_EXTENDED_FRAME_BOUNDS, unsafe.Pointer(&r), uint32(unsafe.Sizeof(r))) == nil && r.Right > r.Left {
		return toRect(r)
	}
	return windowRect(h)
}

// setFrameRect places a window so that its visible part is exactly r.
func setFrameRect(h windows.HWND, r rbv.Rect) {
	wr, fr := windowRect(h), frameRect(h)
	l, t, rr, b := fr.L-wr.L, fr.T-wr.T, wr.R-fr.R, wr.B-fr.B
	procSetWindowPos.Call(uintptr(h), 0, uintptr(r.L-l), uintptr(r.T-t), uintptr(r.W()+l+rr), uintptr(r.H()+t+b),
		swpNoZOrder|swpNoActivate|swpNoOwnerZOrder)
}

func isIconic(h windows.HWND) bool       { r, _, _ := procIsIconic.Call(uintptr(h)); return r != 0 }
func isZoomed(h windows.HWND) bool       { r, _, _ := procIsZoomed.Call(uintptr(h)); return r != 0 }
func showWindow(h windows.HWND, cmd int) { procShowWindow.Call(uintptr(h), uintptr(cmd)) }
func buttonDown() bool                   { r, _, _ := procGetAsyncKeyState.Call(vkLButton); return r&0x8000 != 0 }

// placeBelow puts window h directly under window above in the z-order, without activating anything.
func placeBelow(h, above windows.HWND) {
	procSetWindowPos.Call(uintptr(h), uintptr(above), 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpNoOwnerZOrder)
}

func monitorOf(h windows.HWND) (work, mon rbv.Rect) {
	m, _, _ := procMonitorFromWindow.Call(uintptr(h), monitorNearest)
	mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	procGetMonitorInfo.Call(m, uintptr(unsafe.Pointer(&mi)))
	return toRect(mi.Work), toRect(mi.Monitor)
}

func dpiOf(h windows.HWND) int {
	if procGetDpiForWindow.Find() != nil {
		return 96
	}
	r, _, _ := procGetDpiForWindow.Call(uintptr(h))
	if r == 0 {
		return 96
	}
	return int(r)
}

// listenerPID is the process listening on 127.0.0.1:port (IPv4): the RBV Browser's own browser process.
func listenerPID(port int) uint32 {
	var size uint32
	procGetExtendedTcpTable.Call(0, uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, 3 /* TCP_TABLE_OWNER_PID_LISTENER */, 0)
	if size == 0 {
		return 0
	}
	buf := make([]byte, size+1024)
	size = uint32(len(buf))
	if r, _, _ := procGetExtendedTcpTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, windows.AF_INET, 3, 0); r != 0 {
		return 0
	}
	n := *(*uint32)(unsafe.Pointer(&buf[0]))
	const row = 24 // state, localAddr, localPort, remoteAddr, remotePort, owningPid: six DWORDs
	for i := uint32(0); i < n; i++ {
		off := 4 + int(i)*row
		if off+row > len(buf) {
			break
		}
		lp := *(*uint32)(unsafe.Pointer(&buf[off+8]))
		p := int(lp&0xff)<<8 | int(lp>>8&0xff) // network byte order in the low 16 bits
		if p == port {
			return *(*uint32)(unsafe.Pointer(&buf[off+20]))
		}
	}
	return 0
}

// browserWindow is the RBV Browser's frontmost normal window (a Chromium top-level window of that process, with a
// title, not a popup owned by another window).
func browserWindow(pid uint32, self windows.HWND) windows.HWND {
	if pid == 0 {
		return 0
	}
	var found windows.HWND
	cls := make([]uint16, 64)
	cb := windows.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		if h == self || !windows.IsWindowVisible(h) {
			return 1
		}
		var wp uint32
		if _, err := windows.GetWindowThreadProcessId(h, &wp); err != nil || wp != pid {
			return 1
		}
		if n, _ := windows.GetClassName(h, &cls[0], int32(len(cls))); windows.UTF16ToString(cls[:n]) != "Chrome_WidgetWin_1" {
			return 1
		}
		if o, _, _ := procGetWindow.Call(uintptr(h), gwOwner); o != 0 {
			return 1
		}
		if l, _, _ := procGetWindowTextLength.Call(uintptr(h)); l == 0 {
			return 1
		}
		// a tiny window is a popup or a bubble; a minimised one is measured by its restored size instead, since its
		// frame is a stub far off screen (skipping it lost the browser whenever it was minimised)
		if r := frameRect(h); !isIconic(h) && (r.W() < 200 || r.H() < 150) {
			return 1
		}
		found = h
		return 0 // the first in z-order is the frontmost
	})
	_ = windows.EnumWindows(cb, nil)
	return found
}

type winDocker struct {
	svc *CDPService
	win *application.WebviewWindow

	mu      sync.Mutex
	stop    chan struct{}
	done    chan struct{}
	status  DockStatus
	saved   application.Rect
	hasSave bool

	// the hidden browser: its window, where it was, whether it was maximised, and its watcher
	parked       windows.HWND
	parkedRect   rbv.Rect
	parkedZoomed bool
	parkStop     chan struct{}
}

func (d *winDocker) isParked() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.parked != 0
}

func (d *winDocker) self() windows.HWND { return windows.HWND(uintptr(d.win.NativeWindow())) }

func (d *winDocker) findBrowser() windows.HWND {
	return browserWindow(listenerPID(d.svc.GetConnSettings().LocalPort), d.self())
}

// HideBrowser moves the browser window just past the edge of the screens. It is not minimised: a minimised window
// stops drawing, and the live view (and the agent) need it drawn. The browser is started with
// --disable-backgrounding-occluded-windows so it keeps drawing there.
func (d *winDocker) HideBrowser() error {
	h := d.findBrowser()
	if h == 0 {
		return errors.New("the RBV Browser is not open")
	}
	d.mu.Lock()
	if d.parked != 0 {
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	zoomed := isZoomed(h)
	if zoomed || isIconic(h) {
		showWindow(h, swShowNoActivate)
		if isZoomed(h) || isIconic(h) {
			showWindow(h, swRestore)
		}
	}
	r := frameRect(h)
	setFrameRect(h, offScreen(r))
	stop := make(chan struct{})
	d.mu.Lock()
	d.parked, d.parkedRect, d.parkedZoomed, d.parkStop = h, r, zoomed, stop
	d.mu.Unlock()
	d.set(func(s *DockStatus) { s.BrowserHidden = true })
	go d.parkWatch(h, stop)
	return nil
}

// parkWatch brings the browser back when the user asks for it another way (its taskbar button, Alt+Tab: it becomes
// the foreground window), notices it has been moved back on screen, or forgets it once it has closed.
func (d *winDocker) parkWatch(h windows.HWND, stop chan struct{}) {
	tk := time.NewTicker(200 * time.Millisecond)
	defer tk.Stop()
	lastFg := windows.GetForegroundWindow()
	for {
		select {
		case <-stop:
			return
		case <-tk.C:
		}
		switch {
		case !windows.IsWindow(h):
			d.unpark(false, "")
			return
		case onAnyScreen(h):
			d.unpark(false, "") // moved back by hand
			return
		}
		fg := windows.GetForegroundWindow()
		if fg == h && lastFg != h {
			d.unpark(true, "")
			return
		}
		lastFg = fg
	}
}

// ShowBrowser puts the hidden browser back where it was, maximised again if it was, and brings it forward.
func (d *winDocker) ShowBrowser() { d.unpark(true, "") }

func (d *winDocker) unpark(move bool, _ string) {
	d.mu.Lock()
	h, r, zoomed, stop := d.parked, d.parkedRect, d.parkedZoomed, d.parkStop
	d.parked, d.parkStop = 0, nil
	d.mu.Unlock()
	if h == 0 {
		return
	}
	if stop != nil {
		select {
		case <-stop:
		default:
			close(stop)
		}
	}
	if move && windows.IsWindow(h) {
		setFrameRect(h, r)
		if zoomed {
			showWindow(h, swMaximize)
		}
		procSetForegroundWindow.Call(uintptr(h))
	}
	d.set(func(s *DockStatus) { s.BrowserHidden = false })
}

// Rescue brings back a browser window that is off every screen while the app is not hiding it (the app was ended
// while the browser was hidden).
func (d *winDocker) Rescue() {
	if d.isParked() {
		return
	}
	h := d.findBrowser()
	if h == 0 || isIconic(h) || onAnyScreen(h) {
		return
	}
	work, _ := monitorOf(d.self())
	r := frameRect(h)
	w, ht := min(r.W(), work.W()), min(r.H(), work.H())
	setFrameRect(h, rbv.Rect{L: work.L + 40, T: work.T + 40, R: work.L + 40 + w, B: work.T + 40 + ht})
	d.svc.log("info", "browser", "the RBV Browser was off screen (left hidden by an earlier run): brought back")
}

func newDocker(svc *CDPService, win *application.WebviewWindow) docker {
	return &winDocker{svc: svc, win: win, status: DockStatus{Supported: true, Side: "right"}}
}

func (d *winDocker) Status() DockStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status
}

func (d *winDocker) Saved() (int, int, int, int, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.saved.X, d.saved.Y, d.saved.Width, d.saved.Height, d.hasSave && d.status.Docked
}

func (d *winDocker) set(f func(*DockStatus)) {
	d.mu.Lock()
	old := d.status
	f(&d.status)
	st := d.status
	d.mu.Unlock()
	if st != old {
		d.svc.dockChanged(st)
	}
}

func (d *winDocker) Start(widthDIP int, side string) error {
	d.mu.Lock()
	if d.stop != nil {
		d.mu.Unlock()
		return nil
	}
	if d.win.NativeWindow() == nil {
		d.mu.Unlock()
		return errors.New("the window is not ready yet")
	}
	if b := d.win.Bounds(); b.Width >= 600 {
		d.saved, d.hasSave = b, true
	} else if st := d.svc.GetWindowState(); st != nil && st.Width >= 600 && st.Height >= 400 {
		// it opened as the panel: undocking goes back to the full window it had last time
		d.saved, d.hasSave = application.Rect{X: st.X, Y: st.Y, Width: st.Width, Height: st.Height}, true
	}
	d.stop, d.done = make(chan struct{}), make(chan struct{})
	stop, done := d.stop, d.done
	d.mu.Unlock()
	d.win.SetMinSize(300, 420)
	if d.win.IsMaximised() {
		d.win.UnMaximise()
	}
	// the panel's shape at once, so it looks right even before the browser is found (or while it is closed)
	if b := d.win.Bounds(); b.Width > widthDIP+40 {
		d.win.SetSize(widthDIP, max(b.Height, 640))
	}
	d.set(func(s *DockStatus) {
		s.Docked, s.Attached, s.Side, s.Note = true, false, side, "Looking for the RBV Browser…"
	})
	go d.loop(widthDIP, side, stop, done)
	return nil
}

func (d *winDocker) Stop() {
	d.mu.Lock()
	stop, done := d.stop, d.done
	d.stop = nil
	saved, has := d.saved, d.hasSave
	d.mu.Unlock()
	if stop == nil {
		return
	}
	close(stop)
	<-done
	self := windows.HWND(uintptr(d.win.NativeWindow()))
	if isIconic(self) {
		showWindow(self, swRestore)
	}
	d.win.SetMinSize(undockedMinW, undockedMinH)
	if has {
		d.win.SetBounds(saved)
	} else {
		d.win.SetSize(1080, 740)
		d.win.Center()
	}
	d.set(func(s *DockStatus) { s.Docked, s.Attached, s.Note = false, false, "" })
}

func (d *winDocker) loop(widthDIP int, side string, stop, done chan struct{}) {
	defer close(done)
	self := windows.HWND(uintptr(d.win.NativeWindow()))
	tk := time.NewTicker(50 * time.Millisecond)
	defer tk.Stop()
	var (
		target                windows.HWND
		lastFind              time.Time
		lastSelf, lastBrowser rbv.Rect
		lastFg                windows.HWND
		minimisedByUs         bool // the panel was minimised because the browser was
		browserMinByUs        bool // the browser was minimised because the panel was
		asideByUs             bool // the panel stepped aside for a full-screen browser
		widthPx               = widthDIP * dpiOf(self) / 96
		savedWidth, savedSide = widthDIP, side
	)
	detach := func(note string) {
		target, lastSelf, lastBrowser = 0, rbv.Rect{}, rbv.Rect{}
		d.set(func(s *DockStatus) { s.Attached, s.Note = false, note })
	}
	for {
		select {
		case <-stop:
			if (minimisedByUs || asideByUs) && isIconic(self) {
				showWindow(self, swShowNoActivate)
			}
			return
		case <-tk.C:
		}
		if d.isParked() { // the browser is hidden: the panel stays where it is until it comes back
			target, lastSelf, lastBrowser = 0, rbv.Rect{}, rbv.Rect{}
			continue
		}
		// find (or re-find) the browser window: when it went away, and every second in case another of its windows
		// came to the front
		if target == 0 || !windows.IsWindow(target) || !windows.IsWindowVisible(target) || time.Since(lastFind) > time.Second {
			lastFind = time.Now()
			h := browserWindow(listenerPID(d.svc.GetConnSettings().LocalPort), self)
			if h == 0 {
				if target != 0 || d.Status().Note != "The RBV Browser is closed. The panel docks again when it opens." {
					detach("The RBV Browser is closed. The panel docks again when it opens.")
				}
				continue
			}
			if h != target {
				target, lastSelf, lastBrowser = h, rbv.Rect{}, rbv.Rect{}
			}
			if !isIconic(h) && !onAnyScreen(h) { // a minimised window sits off screen on purpose
				d.Rescue()
			}
		}
		// minimised together and restored together, whichever of the two the user minimised or restored
		selfMin, brMin := isIconic(self), isIconic(target)
		work, mon := monitorOf(target)
		full := !brMin && !isZoomed(target) && rbv.Near(frameRect(target), mon, 2) // F11, a video
		switch {
		case brMin && !selfMin:
			if browserMinByUs || minimisedByUs { // the user restored the panel: the browser comes back with it
				showWindow(target, swRestore)
				browserMinByUs, minimisedByUs = false, false
			} else if !d.svc.asking() { // the browser was minimised: the panel follows (unless a question is waiting)
				showWindow(self, swShowMinNoActiv)
				minimisedByUs = true
				continue
			} else {
				continue
			}
		case selfMin && !brMin:
			if asideByUs { // it stepped aside for a full-screen browser: back once that ends
				if full {
					continue
				}
				showWindow(self, swShowNoActivate)
				asideByUs = false
			} else if minimisedByUs || browserMinByUs { // the user restored the browser: the panel comes back with it
				showWindow(self, swShowNoActivate)
				minimisedByUs, browserMinByUs = false, false
			} else { // the panel was minimised: the browser follows
				showWindow(target, swShowMinNoActiv)
				browserMinByUs = true
				continue
			}
		case selfMin && brMin:
			continue
		}
		br := frameRect(target)
		if full { // the browser is full screen: step aside until it ends
			showWindow(self, swShowMinNoActiv)
			asideByUs = true
			continue
		}
		sr := frameRect(self)
		held := buttonDown()
		if lastSelf != (rbv.Rect{}) && !rbv.Near(sr, lastSelf, 1) && rbv.Near(br, lastBrowser, 1) {
			if sr.W() == lastSelf.W() && sr.H() == lastSelf.H() {
				// the panel was dragged: the browser comes along
				dx, dy := sr.L-lastSelf.L, sr.T-lastSelf.T
				br = rbv.Rect{L: br.L + dx, T: br.T + dy, R: br.R + dx, B: br.B + dy}
				setFrameRect(target, br)
			} else if sr.W() != lastSelf.W() && sr.W() >= 280 {
				widthPx = sr.W() // the panel was made wider or narrower: keep the new width
			}
		}
		if held && windows.GetForegroundWindow() == self {
			// the user is still dragging or sizing the panel: let them finish
			lastSelf, lastBrowser = frameRect(self), frameRect(target)
			continue
		}
		plan := rbv.PlanDock(rbv.DockIn{Browser: br, Work: work, Zoomed: isZoomed(target), Width: widthPx, Side: side})
		if plan.MoveBrowser && !held {
			if isZoomed(target) {
				showWindow(target, swRestore)
			}
			setFrameRect(target, plan.Browser)
		}
		if !rbv.Near(frameRect(self), plan.Panel, 1) {
			setFrameRect(self, plan.Panel)
		}
		side = plan.Side
		// come forward with the browser (and bring it forward with the panel), without taking focus
		if fg := windows.GetForegroundWindow(); fg != lastFg {
			switch fg {
			case target:
				placeBelow(self, target)
			case self:
				placeBelow(target, self)
			}
			lastFg = fg
		}
		lastSelf, lastBrowser = frameRect(self), frameRect(target)
		d.set(func(s *DockStatus) { s.Attached, s.Side, s.Note = true, side, "" })
		if dip := widthPx * 96 / dpiOf(self); (dip != savedWidth || side != savedSide) && !held {
			savedWidth, savedSide = dip, side
			go d.svc.dockMoved(dip, side)
		}
	}
}
