package main

// Updates: first from the published release manifest, if this build names one (internal/rbv/ghrelease.go), else (or
// when it cannot be reached or has nothing) from the server: the app asks `rbv client info` over its SSH login, and on
// Update fetches the build with `rbv client get`. Either way it checks size and SHA-256, puts it at the installed path
// and restarts into it. The RBV Browser stays open across the restart, and the tunnel comes back by itself.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	buildcfg "rbvcontrol/build"
	"rbvcontrol/internal/rbv"
)

// UpdateState is what Settings and Home show about updates.
type UpdateState struct {
	Current   string    `json:"current"`
	Available string    `json:"available"` // the version on the server, once checked
	Newer     bool      `json:"newer"`     // the server's build is newer than this copy
	Checked   time.Time `json:"checked"`
	Busy      string    `json:"busy"` // "checking" | "fetching" | "restarting" | ""
	Error     string    `json:"error"`
	Source    string    `json:"source"`    // where the offered build comes from: "the release page" or "the server"
	Installed bool      `json:"installed"` // this copy runs from the install folder
	Dir       string    `json:"dir"`
}

type updater struct {
	mu      sync.Mutex
	st      UpdateState
	rel     rbv.Release
	gh      *rbv.Latest     // set when the offered build is the release page's
	restart func() []string // extra flags for the restarted copy (main: -tray when the window is hidden)
}

// SetRestartArgs lets main say how the restarted copy should start.
func (s *CDPService) SetRestartArgs(f func() []string) {
	s.up.mu.Lock()
	s.up.restart = f
	s.up.mu.Unlock()
}

func (s *CDPService) updateState() UpdateState {
	s.up.mu.Lock()
	defer s.up.mu.Unlock()
	st := s.up.st
	st.Current = s.version
	in := defaultInstaller()
	st.Dir = in.dir
	if exe, err := os.Executable(); err == nil {
		st.Installed = in.isInstalled(exe)
	}
	return st
}

func (s *CDPService) setUpdate(f func(*UpdateState)) UpdateState {
	s.up.mu.Lock()
	f(&s.up.st)
	s.up.mu.Unlock()
	st := s.updateState()
	if s.emit != nil {
		s.emit("update", st)
	}
	return st
}

// GetUpdate is the last known update state.
func (s *CDPService) GetUpdate() UpdateState { return s.updateState() }

// latestURL and assetPrefix are the build's release manifest; empty = none (tests set them).
var latestURL, assetPrefix = buildcfg.Current.UpdateManifestURL, buildcfg.Current.UpdateAssetPrefix

// CheckUpdate asks the release manifest and the server at the same time and offers the newer of the two builds (either
// can be ahead). The release wins a tie.
func (s *CDPService) CheckUpdate() UpdateState {
	s.setUpdate(func(u *UpdateState) { u.Busy, u.Error = "checking", "" })
	type srvResult struct {
		rel rbv.Release
		err error
	}
	srvc := make(chan srvResult, 1)
	go func() { r, err := s.serverRelease(); srvc <- srvResult{r, err} }()
	gctx, gcancel := context.WithTimeout(context.Background(), 5*time.Second)
	l, gerr := rbv.FetchLatest(gctx, latestURL, assetPrefix)
	gcancel()
	srv := <-srvc
	if gerr != nil && !rbv.IsNothingPublished(gerr) {
		s.log("info", "app", "update check on the release page: %v", gerr)
	}
	rel, gh, source, err := pickRelease(l, gerr, srv.rel, srv.err)
	return s.setUpdate(func(u *UpdateState) {
		u.Busy, u.Checked = "", time.Now()
		if err != nil {
			u.Error = err.Error()
			return
		}
		s.up.rel, s.up.gh, u.Source = rel, gh, source
		u.Available, u.Newer, u.Error = rel.Version, rbv.NewerVersion(rel.Version, s.version), ""
	})
}

// pickRelease chooses between the release page's build and the server's: the newer one, the release page on a tie, whichever answered
// when only one did. gh is set only when the release page's build is the one offered.
func pickRelease(l rbv.Latest, gerr error, srv rbv.Release, serr error) (rbv.Release, *rbv.Latest, string, error) {
	switch {
	case gerr != nil && serr != nil:
		return rbv.Release{}, nil, "", serr
	case gerr != nil:
		return srv, nil, "the server", nil
	case serr != nil || !rbv.NewerVersion(srv.Version, l.Version):
		return l.AsRelease(), &l, "the release page", nil
	default:
		return srv, nil, "the server", nil
	}
}

// serverRelease asks the server (`rbv client info` over SSH) which build it keeps.
func (s *CDPService) serverRelease() (rbv.Release, error) {
	c := s.GetConnSettings()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, code, err := s.remote(ctx, c.RemoteRBV+" client info")
	if err == nil && code == 255 {
		err = errors.New(sshProblem(out))
	}
	if err != nil {
		return rbv.Release{}, err
	}
	return rbv.ParseRelease(out)
}

// InstallUpdate fetches the server's build, checks it, swaps it in and restarts into it.
func (s *CDPService) InstallUpdate() error {
	st := s.CheckUpdate()
	if st.Error != "" {
		return errors.New(st.Error)
	}
	if !st.Newer {
		return fmt.Errorf("this copy (%s) is already the newest; %s has %s", s.version, st.Source, st.Available)
	}
	s.up.mu.Lock()
	rel, gh, src := s.up.rel, s.up.gh, s.up.st.Source
	s.up.mu.Unlock()
	if !rbv.NewerVersion(rel.Version, s.version) { // another check may have changed the offer meanwhile
		return fmt.Errorf("this copy (%s) is already the newest; %s has %s", s.version, src, rel.Version)
	}
	in := defaultInstaller()
	if in.dir == "" {
		return errors.New("no install folder (LOCALAPPDATA is not set)")
	}
	if err := os.MkdirAll(in.dir, 0o700); err != nil {
		return err
	}
	s.setUpdate(func(u *UpdateState) { u.Busy = "fetching" })
	tmp := filepath.Join(in.dir, "RBVControl.new.exe")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	from := "the server"
	var err error
	if gh != nil {
		from = "the release page"
		err = rbv.DownloadVerified(ctx, *gh, tmp)
	} else {
		c := s.GetConnSettings()
		err = rbv.RunRemoteToFile(ctx, c, s.SSHPath(), c.RemoteRBV+" client get", tmp, prepareHidden)
	}
	if err == nil {
		err = rbv.VerifyFile(tmp, rel)
	}
	if err == nil {
		err = in.swapIn(tmp)
	}
	if err != nil {
		_ = os.Remove(tmp)
		s.setUpdate(func(u *UpdateState) { u.Busy, u.Error = "", err.Error() })
		s.log("error", "app", "update to %s from %s failed: %v", rel.Version, from, err)
		return err
	}
	s.log("info", "app", "updated to %s from %s; restarting", rel.Version, from)
	s.setUpdate(func(u *UpdateState) { u.Busy = "restarting" })
	return s.RestartIntoInstalled()
}

// RestartIntoInstalled ends this copy and starts the installed one, which waits for this one to exit. Unlike a quit,
// the RBV Browser is left open.
func (s *CDPService) RestartIntoInstalled() error {
	in := defaultInstaller()
	if in.dir == "" {
		return errors.New("no install folder")
	}
	s.up.mu.Lock()
	f := s.up.restart
	s.up.mu.Unlock()
	args := []string{"-after", strconv.Itoa(os.Getpid())}
	if f != nil {
		args = append(args, f()...)
	}
	s.updating.Store(true)
	s.quitting.Store(true)
	s.StopLive()
	s.dk.mu.Lock()
	d := s.dk.d
	s.dk.mu.Unlock()
	if d != nil {
		d.ShowBrowser()
	}
	if err := exec.Command(in.exe(), args...).Start(); err != nil {
		s.updating.Store(false)
		s.quitting.Store(false)
		return err
	}
	if s.quit != nil {
		s.quit()
	}
	return nil
}

// watchUpdates checks for a newer build soon after start, then every six hours, and each time sends the optional
// installed report. Start after an update counts as a start.
func (s *CDPService) watchUpdates() {
	time.Sleep(20 * time.Second)
	for {
		if st := s.CheckUpdate(); st.Newer {
			s.log("info", "app", "RBV Control %s is ready, from %s (this is %s)", st.Available, st.Source, s.version)
		}
		s.reportInstalled()
		time.Sleep(6 * time.Hour)
	}
}

func (s *CDPService) reportInstalled() {
	target := buildcfg.Current.ReportURL
	exe, err := os.Executable()
	if err != nil || target == "" || !defaultInstaller().isInstalled(exe) {
		return // no report configured, or a portable or development copy
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := rbv.ReportInstalled(ctx, target, buildcfg.Current.ReportHeaders, s.version, exe); err != nil {
		s.log("warn", "app", "could not report that this copy is installed: %v", err)
	}
}
