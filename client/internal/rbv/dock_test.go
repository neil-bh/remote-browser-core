package rbv

import "testing"

var work = Rect{0, 0, 1920, 1040}

func TestPlanDockSitsBeside(t *testing.T) {
	p := PlanDock(DockIn{Browser: Rect{100, 50, 1300, 900}, Work: work, Width: 400})
	if p.MoveBrowser || p.Side != "right" || p.Panel != (Rect{1300, 50, 1700, 900}) {
		t.Fatalf("%+v", p)
	}
	// no room on the right: the left, without moving the browser
	p = PlanDock(DockIn{Browser: Rect{600, 50, 1800, 900}, Work: work, Width: 400})
	if p.MoveBrowser || p.Side != "left" || p.Panel != (Rect{200, 50, 600, 900}) {
		t.Fatalf("%+v", p)
	}
	// stays left while it still fits there
	p = PlanDock(DockIn{Browser: Rect{500, 50, 1200, 900}, Work: work, Width: 400, Side: "left"})
	if p.Side != "left" || p.MoveBrowser {
		t.Fatalf("%+v", p)
	}
}

func TestPlanDockMaximisedShares(t *testing.T) {
	p := PlanDock(DockIn{Browser: work, Work: work, Zoomed: true, Width: 400})
	if !p.MoveBrowser || p.Browser != (Rect{0, 0, 1520, 1040}) || p.Panel != (Rect{1520, 0, 1920, 1040}) {
		t.Fatalf("%+v", p)
	}
	p = PlanDock(DockIn{Browser: work, Work: work, Zoomed: true, Width: 400, Side: "left"})
	if p.Browser != (Rect{400, 0, 1920, 1040}) || p.Panel != (Rect{0, 0, 400, 1040}) {
		t.Fatalf("%+v", p)
	}
}

func TestPlanDockSlidesTheBrowser(t *testing.T) {
	// 1300 wide, centred: neither side fits, so it slides left just enough
	p := PlanDock(DockIn{Browser: Rect{300, 100, 1600, 900}, Work: work, Width: 400})
	if !p.MoveBrowser || p.Browser != (Rect{220, 100, 1520, 900}) || p.Panel != (Rect{1520, 100, 1920, 900}) {
		t.Fatalf("%+v", p)
	}
}

func TestPlanDockKeepsItOnScreen(t *testing.T) {
	p := PlanDock(DockIn{Browser: Rect{100, -20, 1000, 1100}, Work: work, Width: 400})
	if !p.MoveBrowser || p.Browser.T != 0 || p.Browser.B != 1040 || p.Panel.T != 0 || p.Panel.B != 1040 {
		t.Fatalf("%+v", p)
	}
	// a tiny screen: the panel gives way so the browser keeps a usable width
	p = PlanDock(DockIn{Browser: Rect{0, 0, 800, 600}, Work: Rect{0, 0, 800, 600}, Zoomed: true, Width: 400})
	if p.Browser.W() < MinBrowserWidth || p.Panel.W() != 320 {
		t.Fatalf("%+v", p)
	}
}

func TestNear(t *testing.T) {
	if !Near(Rect{0, 0, 10, 10}, Rect{1, -1, 11, 9}, 2) || Near(Rect{0, 0, 10, 10}, Rect{5, 0, 10, 10}, 2) {
		t.Fatal("Near")
	}
}
