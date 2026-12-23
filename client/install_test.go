package main

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSplitLaunchArgs(t *testing.T) {
	la := splitLaunchArgs([]string{"-tray", "-after", "4242", "-upgraded", "-shot", "x.png"})
	if !la.upgraded || la.afterPID != 4242 || !reflect.DeepEqual(la.rest, []string{"-tray", "-shot", "x.png"}) {
		t.Fatalf("%+v", la)
	}
}

// The installed copy is replaced in place (the old one moved aside, as Windows allows for a running .exe), and the
// copies moved aside are cleaned up later.
func TestInstallerReplacesInPlace(t *testing.T) {
	in := installer{dir: filepath.Join(t.TempDir(), "RBV Control")}
	src := filepath.Join(t.TempDir(), "RBVControl.exe")
	_ = os.WriteFile(src, []byte("v1"), 0o700)
	if err := in.place(src); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(src, []byte("v2"), 0o700)
	if err := in.place(src); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(in.exe()); string(b) != "v2" {
		t.Fatalf("installed copy is %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(in.dir, "RBVControl.old.exe")); string(b) != "v1" {
		t.Fatalf("old copy is %q", b)
	}
	_ = os.WriteFile(src, []byte("v3"), 0o700)
	if err := in.place(src); err != nil { // the .old one is gone first, then replaced
		t.Fatal(err)
	}
	in.cleanOld()
	left, _ := filepath.Glob(filepath.Join(in.dir, "*"))
	if len(left) != 1 || !in.isInstalled(left[0]) {
		t.Fatalf("left behind: %v", left)
	}
}

func TestSplitLaunchArgsUninstall(t *testing.T) {
	la := splitLaunchArgs([]string{"-uninstall", "-quiet", "-purge"})
	if !la.uninstall || !la.quiet || !la.purge || len(la.rest) != 0 {
		t.Fatalf("%+v", la)
	}
}

// The Add/Remove Programs entry carries what Add/Remove Programs needs.
func TestUninstallEntry(t *testing.T) {
	exe := `C:\Users\n\AppData\Local\Programs\RBV Control\RBVControl.exe`
	s, d := uninstallEntry(exe, "1.2.0", 30000, "20261118")
	want := map[string]string{
		"DisplayName": "RBV Control", "DisplayVersion": "1.2.0", "Publisher": appPublisher,
		"UninstallString":      `"` + exe + `" -uninstall`,
		"QuietUninstallString": `"` + exe + `" -uninstall -quiet`,
		"DisplayIcon":          exe + ",0", "InstallDate": "20261118",
	}
	for k, v := range want {
		if s[k] != v {
			t.Errorf("%s = %q, want %q", k, s[k], v)
		}
	}
	if s["InstallLocation"] == "" || d["NoModify"] != 1 || d["NoRepair"] != 1 || d["EstimatedSize"] != 30000 {
		t.Fatalf("%v %v", s, d)
	}
}

// Uninstall empties the folder except the running uninstaller itself.
func TestRemoveAllBut(t *testing.T) {
	in := installer{dir: filepath.Join(t.TempDir(), "RBV Control")}
	_ = os.MkdirAll(filepath.Join(in.dir, "sub"), 0o700)
	for _, n := range []string{"RBVControl.exe", "RBVControl.old.exe", "sub/x"} {
		_ = os.WriteFile(filepath.Join(in.dir, n), []byte("x"), 0o700)
	}
	if left := in.removeAllBut(in.exe()); len(left) != 0 {
		t.Fatal(left)
	}
	got, _ := filepath.Glob(filepath.Join(in.dir, "*"))
	if len(got) != 1 || !in.isInstalled(got[0]) {
		t.Fatalf("left: %v", got)
	}
}

// The clean-up line keeps the folder in plain quotes (Go's own quoting would give cmd \" and remove nothing).
func TestRemoveFolderCmdLine(t *testing.T) {
	got := removeFolderCmdLine(`C:\Users\A B\AppData\Local\Programs\RBV Control`)
	want := `cmd.exe /c "for /l %i in (1,1,30) do (ping -n 2 127.0.0.1 >nul & rmdir /s /q "C:\Users\A B\AppData\Local\Programs\RBV Control" 2>nul & if not exist "C:\Users\A B\AppData\Local\Programs\RBV Control" exit)"`
	if got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
}
