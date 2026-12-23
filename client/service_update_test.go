package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	buildcfg "rbvcontrol/build"
	"rbvcontrol/internal/rbv"
)

// The whole update path with the real `rbv client` (server/bin/rbv) behind a stand-in ssh that runs the remote command
// here: the check finds the newer build, the fetch is verified, the installed copy is replaced in place, and the app
// starts the new copy without closing the RBV Browser.
func TestUpdateFromTheServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	rel := t.TempDir()
	exe := []byte("#!/bin/sh\necho started \"$@\" > \"$(dirname \"$0\")/started.txt\"\n")
	sum := sha256.Sum256(exe)
	_ = os.WriteFile(filepath.Join(rel, "RBVControl.exe"), exe, 0o755)
	_ = os.WriteFile(filepath.Join(rel, "RBVControl.json"), []byte(fmt.Sprintf(`{"version":"0.12.0","sha256":"%s","size":%d,"builtAt":"x"}`, hex.EncodeToString(sum[:]), len(exe))), 0o644)

	dir := t.TempDir()
	ssh := filepath.Join(dir, "ssh")
	_ = os.WriteFile(ssh, []byte("#!/bin/sh\nfor a; do last=\"$a\"; done\nRBV_CLIENT_RELEASE='"+rel+"' exec sh -c \"$last\"\n"), 0o755)
	rbvBin := serverRBV(t)

	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	in := defaultInstaller()
	_ = os.MkdirAll(in.dir, 0o700)
	_ = os.WriteFile(in.exe(), []byte("old copy"), 0o755)

	// The release page cannot be reached here: the server is the fallback, and says so.
	defer func(u, p string) { latestURL, assetPrefix = u, p }(latestURL, assetPrefix)
	latestURL, assetPrefix = "http://127.0.0.1:1/latest.json", "http://127.0.0.1:1/"

	s := newTestService(t, ssh, 1)
	c := s.GetConnSettings()
	c.RemoteRBV = rbvBin
	if _, err := s.SaveConnSettings(c); err != nil {
		t.Fatal(err)
	}
	s.SetVersion("0.11.0")
	st := s.CheckUpdate()
	if st.Error != "" || !st.Newer || st.Available != "0.12.0" || st.Source != "the server" {
		t.Fatalf("check: %+v", st)
	}
	if err := s.InstallUpdate(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(in.exe()); string(b) != string(exe) {
		t.Fatalf("installed copy not replaced: %q", b)
	}
	if !s.updating.Load() {
		t.Fatal("an update must not close the RBV Browser")
	}
	s.SetVersion("0.12.0")
	if st := s.CheckUpdate(); st.Newer {
		t.Fatal("0.12.0 is not newer than itself")
	}
}

// GitHub and the server can each be ahead (a build reaches the server first); the newer is offered, GitHub on a tie.
func TestPickRelease(t *testing.T) {
	gh := rbv.Latest{Version: "1.4.0", SHA256: "a", Size: 1}
	srv := func(v string) rbv.Release { return rbv.Release{Version: v} }
	down := errors.New("down")
	cases := []struct {
		name       string
		gerr, serr error
		srvVer     string
		want, from string
		ghSet      bool
	}{
		{"server newer", nil, nil, "1.5.0", "1.5.0", "the server", false},
		{"github newer", nil, nil, "1.3.0", "1.4.0", "the release page", true},
		{"tie", nil, nil, "1.4.0", "1.4.0", "the release page", true},
		{"github down", down, nil, "1.3.0", "1.3.0", "the server", false},
		{"server down", nil, down, "", "1.4.0", "the release page", true},
	}
	for _, c := range cases {
		rel, g, from, err := pickRelease(gh, c.gerr, srv(c.srvVer), c.serr)
		if err != nil || rel.Version != c.want || from != c.from || (g != nil) != c.ghSet {
			t.Errorf("%s: %v %v %q %v", c.name, rel.Version, g != nil, from, err)
		}
	}
	if _, _, _, err := pickRelease(gh, down, srv(""), down); err == nil {
		t.Error("both down taken as an answer")
	}
}

// A release manifest that does not exist (404) quietly leaves the server as the source: no error.
func TestCheckWithNothingPublished(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts")
	}
	page := httptest.NewServer(http.NotFoundHandler())
	defer page.Close()
	defer func(u, p string) { latestURL, assetPrefix = u, p }(latestURL, assetPrefix)
	latestURL, assetPrefix = page.URL+"/latest.json", page.URL+"/"

	ssh := filepath.Join(t.TempDir(), "ssh")
	answer := fmt.Sprintf(`{"version":"0.12.0","sha256":"%s","size":10,"builtAt":"x"}`, strings.Repeat("a", 64))
	_ = os.WriteFile(ssh, []byte("#!/bin/sh\necho '"+answer+"'\n"), 0o755)
	s := newTestService(t, ssh, 1)
	s.SetVersion("0.11.0")
	if st := s.CheckUpdate(); st.Error != "" || !st.Newer || st.Source != "the server" {
		t.Fatalf("check: %+v", st)
	}
}

// The update settings come in pairs, and a committed releases/latest.json must be one this build would accept.
func TestCommittedManifest(t *testing.T) {
	c := buildcfg.Current
	if (c.UpdateManifestURL == "") != (c.UpdateAssetPrefix == "") {
		t.Fatal("brand.json: set both updateManifestURL and updateAssetPrefix, or neither")
	}
	data, err := os.ReadFile(filepath.Join("..", "releases", "latest.json"))
	if errors.Is(err, os.ErrNotExist) || c.UpdateAssetPrefix == "" {
		t.Skip("no release manifest to check")
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rbv.ParseLatest(data, c.UpdateAssetPrefix); err != nil {
		t.Fatal(err)
	}
}
