package rbv

// Docking: RBV Control as a slim panel that sits against the side of the RBV Browser window and moves with it. This
// file is only the geometry (platform-neutral, tested); dock_windows.go in the main package moves the real windows.
// All rectangles are the windows' visible bounds in physical screen pixels.

// Rect is a screen rectangle: left, top, right, bottom.
type Rect struct{ L, T, R, B int }

func (r Rect) W() int { return r.R - r.L }
func (r Rect) H() int { return r.B - r.T }

// DockIn is what the planner knows.
type DockIn struct {
	Browser Rect   // the browser window
	Work    Rect   // the work area of the browser's monitor (the screen minus the taskbar)
	Zoomed  bool   // the browser is maximised
	Width   int    // the panel's width
	Side    string // the side used last ("right" or "left"), so the panel does not flip about
}

// DockPlan is where both windows should be.
type DockPlan struct {
	Panel       Rect
	Browser     Rect
	MoveBrowser bool   // the browser must be restored and moved or resized to Browser
	Side        string // right | left
}

// MinBrowserWidth is the narrowest the planner will make the browser to fit the panel beside it.
const MinBrowserWidth = 480

// PlanDock puts the panel against the browser: on the side it was on, or the other side if only that fits, or (if
// neither fits, or the browser is maximised) by sliding or shrinking the browser so the pair fills the work area.
func PlanDock(in DockIn) DockPlan {
	w := in.Width
	if w > in.Work.W()-MinBrowserWidth {
		w = in.Work.W() - MinBrowserWidth
	}
	if w < 240 {
		w = 240
	}
	side := in.Side
	if side != "left" {
		side = "right"
	}
	b := in.Browser
	move := false
	fitsRight := b.R+w <= in.Work.R && b.L >= in.Work.L
	fitsLeft := b.L-w >= in.Work.L && b.R <= in.Work.R
	switch {
	case in.Zoomed || b.W()+w > in.Work.W():
		// maximised, or too wide for the panel to fit at all: the pair shares the work area
		move = true
		b = in.Work
		if side == "left" {
			b.L += w
		} else {
			b.R -= w
		}
	case side == "right" && fitsRight, side == "left" && fitsLeft:
	case side == "right" && fitsLeft:
		side = "left"
	case side == "left" && fitsRight:
		side = "right"
	default: // slide the browser away from the edge, just enough
		move = true
		if side == "right" {
			if d := b.R + w - in.Work.R; d > 0 {
				b.L, b.R = b.L-d, b.R-d
			}
			if b.L < in.Work.L {
				b.R, b.L = b.R+(in.Work.L-b.L), in.Work.L
			}
		} else {
			if d := in.Work.L - (b.L - w); d > 0 {
				b.L, b.R = b.L+d, b.R+d
			}
			if b.R > in.Work.R {
				b.L, b.R = b.L-(b.R-in.Work.R), in.Work.R
			}
		}
	}
	// keep the pair on the screen vertically
	if b.T < in.Work.T || b.B > in.Work.B {
		h := b.H()
		if h > in.Work.H() {
			h = in.Work.H()
		}
		if b.T < in.Work.T {
			b.T = in.Work.T
		}
		b.B = b.T + h
		if b.B > in.Work.B {
			b.B, b.T = in.Work.B, in.Work.B-h
		}
		move = true
	}
	p := Rect{L: b.R, T: b.T, R: b.R + w, B: b.B}
	if side == "left" {
		p = Rect{L: b.L - w, T: b.T, R: b.L, B: b.B}
	}
	return DockPlan{Panel: p, Browser: b, MoveBrowser: move, Side: side}
}

// Near is true when two rectangles are within tol pixels of each other on every edge.
func Near(a, b Rect, tol int) bool {
	abs := func(x int) int {
		if x < 0 {
			return -x
		}
		return x
	}
	return abs(a.L-b.L) <= tol && abs(a.T-b.T) <= tol && abs(a.R-b.R) <= tol && abs(a.B-b.B) <= tol
}
