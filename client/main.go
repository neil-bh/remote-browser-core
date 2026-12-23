// RBV Control: the laptop side of Remote Browser View, in one Windows app. It runs the RBV Browser (debug Edge) and
// the SSH tunnel that lets the agent on the server see it, checks the link from the server's side, keeps a live log, sits in
// the notification area, and still shows tabs, screenshots and a page's console. Go + Wails v3, WebView2 on Windows.
package main

import (
	"embed"
	"log"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	buildcfg "rbvcontrol/build"
	"rbvcontrol/internal/brand"
	"rbvcontrol/internal/rbv"
)

//go:embed frontend
var assets embed.FS

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// The undocked window's smallest size. Every page also fits the slim docked panel, so this can be small too.
const undockedMinW, undockedMinH = 360, 480

func main() {
	defaultPath, err := rbv.DefaultConfigPath()
	if err != nil {
		defaultPath = "config.json"
	}
	// One installed copy at one path (install.go): a copy started from anywhere else installs itself and hands over.
	la := splitLaunchArgs(os.Args[1:])
	if la.uninstall { // Add/Remove Programs (or a person) asked to remove it: nothing else starts
		runUninstall(la.quiet, la.purge)
		return
	}
	if selfInstall(la) {
		return
	}
	waitForExit(la.afterPID, 20*time.Second) // restarted by an update: let the old copy finish first
	defaultInstaller().cleanOld()
	go registerInstalled(version) // the Add/Remove Programs entry shows the version that is running

	// Command-line actions (-open, -shot). Parsed here, run once the window is ready.
	startCmd, cmdErr := rbv.ParseCommand(la.rest)

	svc, err := NewCDPService(defaultPath)
	if err != nil {
		log.Fatalf("cannot load %s: %v", defaultPath, err)
	}
	// A profile folder left by a killed or crashed run is removed before anything else starts.
	_ = svc.CleanStaleProfile()

	var win *application.WebviewWindow
	var dock docker
	saveWindow := func() {
		if win == nil {
			return
		}
		if dock != nil { // docked: remember the full-size window it came from, not the slim panel
			if x, y, w, h, ok := dock.Saved(); ok {
				_ = svc.SaveWindowState(x, y, w, h)
				return
			}
		}
		x, y := win.Position()
		w, h := win.Size()
		_ = svc.SaveWindowState(x, y, w, h)
	}

	app := application.New(application.Options{
		Name:        "RBV Control",
		Description: "Shows the RBV debug browser's tabs and a live screenshot",
		Icon:        brand.Icon256,
		Services:    []application.Service{application.NewService(svc)},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(assets),
		},
		// One copy at a time. A second launch with -open or -shot hands its command to this copy and exits.
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: buildcfg.Current.InstanceID,
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				args := data.Args
				if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
					args = args[1:] // the program's own path comes first
				}
				sla := splitLaunchArgs(args)
				if sla.upgraded { // a newer copy was just installed over this one: restart into it
					go func() {
						if err := svc.RestartIntoInstalled(); err != nil {
							svc.Notice("Could not restart into the new version: " + err.Error())
						}
					}()
					return
				}
				args = sla.rest
				cmd, err := rbv.ParseCommand(args)
				if win != nil && !cmd.Tray && cmd.Kind != "disconnect" {
					win.Show()
					win.Restore()
				}
				if err != nil {
					svc.Notice("Command not understood: " + err.Error())
					return
				}
				go svc.Handle(cmd)
			},
		},
		// Closing the app closes the built-in browser it started (and deletes its temporary profile) and stops the
		// tunnel. The RBV Browser stays open unless Settings says otherwise: it holds the user's logins.
		OnShutdown: func() {
			saveWindow()
			svc.ShutdownConn()
		},
		// If the built-in browser has pages open, the window asks before the app closes.
		ShouldQuit: svc.ShouldQuit,
	})

	emit := func(name string, data ...any) { app.Event.Emit(name, data...) }
	svc.Attach(emit, app.Quit, func(suggested string) (string, error) {
		return app.Dialog.SaveFile().SetFilename(suggested).AddFilter("PNG image", "*.png").PromptForSingleSelection()
	})
	svc.SetVersion(version)
	go svc.watchUpdates()

	// No menu bar: the window is the Home page plus an Advanced area, and its keyboard shortcuts live in the page
	// (Ctrl+K connect, Ctrl+1..6 Advanced pages, Ctrl+, settings, Esc back). The tray menu covers the rest.

	// Reopen where the window was. Off-screen or tiny saved sizes fall back to the defaults.
	opts := application.WebviewWindowOptions{
		Title:            "RBV Control " + version,
		Width:            1080,
		Height:           740,
		MinWidth:         undockedMinW,
		MinHeight:        undockedMinH,
		URL:              "/index.html",
		Hidden:           startCmd.Tray, // started by Windows: live in the tray until asked for
		BackgroundColour: application.NewRGB(246, 245, 242),
	}
	center := true
	if st := svc.GetWindowState(); st != nil && st.Width >= undockedMinW && st.Height >= undockedMinH {
		opts.Width, opts.Height = st.Width, st.Height
		if st.X >= 0 && st.Y >= 0 {
			opts.X, opts.Y = st.X, st.Y
			center = false
		}
	}
	if svc.GetConnSettings().StartDocked && !startCmd.Tray { // it is about to become the slim panel: open in that shape, not as a wide window that then jumps
		opts.Width, opts.MinWidth, opts.MinHeight = defaultDockWidth, 300, 420
		if opts.Height < 640 {
			opts.Height = 760
		}
		center = true
	}
	win = app.Window.NewWithOptions(opts)
	if center {
		win.Center()
	}
	dock = newDocker(svc, win)
	svc.SetRestartArgs(func() []string {
		if !win.IsVisible() {
			return []string{"-tray"} // it was in the tray: stay there
		}
		return nil
	})
	if svc.GetConnSettings().StartWithWindows {
		_ = setStartWithWindows(true) // keep the Run entry pointing at this (installed) copy
	}
	svc.SetDocker(dock)

	// The X (or Alt+F4) quits, as anyone expects: through the same question as tray › Quit (quitting closes the RBV
	// Browser too). The close is cancelled here and happens once the quit is confirmed. Minimise is a plain minimise.
	win.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		saveWindow()
		if svc.IsQuitting() {
			return
		}
		e.Cancel()
		go svc.RequestQuit()
	})

	// The notification-area icon: its dot is the connection state, its menu the everyday actions.
	tray := app.SystemTray.New()
	tray.SetIcon(brand.TrayIcon("stopped"))
	tray.SetTooltip("RBV Control: not connected")
	var dockOnce atomic.Bool // the start-up dock happens once: when the window is first ready, or first shown from the tray
	showWin := func() {
		win.Show()
		win.Restore()
		win.Focus()
		if dockOnce.CompareAndSwap(false, true) {
			go func() { time.Sleep(400 * time.Millisecond); svc.StartDockedIfChosen() }()
		}
	}
	tmenu := app.Menu.New()
	tmenu.Add("Open RBV Control").OnClick(func(*application.Context) { showWin() })
	stopItem := tmenu.Add("Stop " + agent() + " now").OnClick(func(*application.Context) { go svc.StopAgent() })
	stopItem.SetEnabled(svc.GetAccess().Granted)
	dockItem := tmenu.AddCheckbox("Dock beside the browser", false).OnClick(func(*application.Context) {
		go func() {
			if svc.GetDock().Docked {
				svc.UndockPanel()
			} else {
				showWin()
				_, _ = svc.DockPanel()
			}
		}()
	})
	hideItem := tmenu.AddCheckbox("Hide the browser (live view only)", false).OnClick(func(*application.Context) {
		go func() {
			if svc.GetDock().BrowserHidden {
				svc.ShowBrowser()
			} else if _, err := svc.HideBrowser(); err != nil {
				svc.Notice("Could not hide the browser: " + err.Error())
			}
		}()
	})
	tmenu.AddSeparator()
	modeItems := map[string]*application.MenuItem{}
	for _, m := range []struct{ mode, label string }{
		{"ask", agentStart() + " asks first"}, {"always", agentStart() + " may use it without asking"}, {"off", "Browser access off"},
	} {
		m := m
		modeItems[m.mode] = tmenu.AddRadio(m.label, svc.GetAccess().Mode == m.mode).OnClick(func(*application.Context) {
			go func() { _, _ = svc.SetAccessMode(m.mode) }()
		})
	}
	tmenu.AddSeparator()
	tmenu.Add("Quit").OnClick(func(*application.Context) { showWin(); go svc.RequestQuit() })
	tray.SetMenu(tmenu)
	tray.OnClick(showWin)
	lastTray := ""
	lastPending := ""
	svc.SetAccessHook(func(a AccessState) {
		for mode, item := range modeItems {
			item.SetChecked(mode == a.Mode)
		}
		stopItem.SetEnabled(a.Granted) // nothing to stop unless the agent is allowed in
		tmenu.Update()
		// A new question for the user: bring the window forward so the prompt is seen.
		if a.Pending != nil && a.Pending.ID != lastPending {
			lastPending = a.Pending.ID
			showWin()
			tray.SetTooltip("RBV Control: " + agent() + " is asking to " + a.Pending.What)
		}
		if a.Pending == nil {
			lastPending = ""
		}
	})
	svc.SetOverviewHook(func(o Overview) {
		if hidden := svc.GetDock().BrowserHidden; hideItem.Enabled() != (o.Browser.Running || hidden) {
			hideItem.SetEnabled(o.Browser.Running || hidden) // nothing to hide while the browser is closed
			tmenu.Update()
		}
		state := o.Tunnel.State
		if (state == "up" || state == "covered") && !o.Browser.Running && svc.GetAccess().Mode == "off" {
			state = "retrying" // amber: half the link is missing
		}
		if state != lastTray {
			tray.SetIcon(brand.TrayIcon(state))
			lastTray = state
		}
		tip := "RBV Control: " + o.Headline
		if !o.Tunnel.LastServerAt.IsZero() {
			tip += " " + agent() + " last looked " + o.Tunnel.LastServerAt.Format("15:04")
		}
		if r := []rune(tip); len(r) > 120 {
			tip = string(r[:119]) + "…"
		}
		tray.SetTooltip(tip)
	})

	// Auto-connect (or -connect) starts the RBV Browser and the tunnel as soon as the app runs, window or not.
	go func() {
		time.Sleep(800 * time.Millisecond)
		svc.StartupConnect(startCmd.Kind == "connect")
		time.Sleep(3 * time.Second)
		dock.Rescue() // a browser left off screen by a run that was ended while it was hidden
	}()

	svc.SetDockHook(func(st DockStatus) {
		dockItem.SetChecked(st.Docked)
		hideItem.SetChecked(st.BrowserHidden)
		tmenu.Update()
	})

	// A command given on the first launch runs once the page can hear the result.
	win.RegisterHook(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		if !startCmd.Tray && dockOnce.CompareAndSwap(false, true) { // not while starting hidden in the tray: then on first show
			go func() { time.Sleep(600 * time.Millisecond); svc.StartDockedIfChosen() }()
		}
		if cmdErr != nil {
			svc.Notice("Command not understood: " + cmdErr.Error())
			return
		}
		if startCmd.Kind != "gui" && startCmd.Kind != "connect" {
			go func() {
				time.Sleep(1500 * time.Millisecond)
				svc.Handle(startCmd)
			}()
		}
	})

	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
