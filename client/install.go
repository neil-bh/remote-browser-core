package main

// One installed copy, at one path. Windows remembers a program's taskbar and notification-area choices by the path of
// its .exe, so every version unzipped to a new folder looked like a new app. Now the first run of any copy puts it at
// %LOCALAPPDATA%\Programs\RBV Control\RBVControl.exe (replacing the copy there, even while it runs), adds a Start menu
// entry, and carries on from there. Updates from the server land at the same path. Run with -portable (or RBV_PORTABLE=1)
// to skip this. The installed copy registers itself in Add/Remove Programs (appreg_windows.go) and removes itself with
// -uninstall.

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	buildcfg "rbvcontrol/build"
)

type installer struct{ dir string }

func defaultInstaller() installer {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		return installer{}
	}
	return installer{dir: filepath.Join(base, "Programs", "RBV Control")}
}

func (in installer) exe() string { return filepath.Join(in.dir, "RBVControl.exe") }

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// isInstalled reports whether exe is the installed copy.
func (in installer) isInstalled(exe string) bool { return in.dir != "" && samePath(exe, in.exe()) }

// place copies src into the install folder and swaps it in.
func (in installer) place(src string) error {
	if err := os.MkdirAll(in.dir, 0o700); err != nil {
		return err
	}
	tmp := filepath.Join(in.dir, "RBVControl.new.exe")
	if err := copyFile(src, tmp); err != nil {
		return err
	}
	return in.swapIn(tmp)
}

// swapIn makes newPath the installed copy. The copy already there may be running: Windows lets a running .exe be
// renamed (not deleted), so it is moved aside and removed at a later start.
func (in installer) swapIn(newPath string) error {
	dst := in.exe()
	if _, err := os.Stat(dst); err == nil {
		aside := filepath.Join(in.dir, "RBVControl.old.exe")
		if os.Remove(aside) != nil {
			if _, err := os.Stat(aside); err == nil { // still running from there: pick another name
				aside = filepath.Join(in.dir, "RBVControl.old-"+strconv.FormatInt(time.Now().UnixNano(), 36)+".exe")
			}
		}
		if err := os.Rename(dst, aside); err != nil {
			return err
		}
		if err := os.Rename(newPath, dst); err != nil {
			_ = os.Rename(aside, dst)
			return err
		}
		return nil
	}
	return os.Rename(newPath, dst)
}

// cleanOld removes copies moved aside by earlier updates (any still running stays until next time).
func (in installer) cleanOld() {
	if in.dir == "" {
		return
	}
	old, _ := filepath.Glob(filepath.Join(in.dir, "RBVControl.old*.exe"))
	for _, p := range old {
		_ = os.Remove(p)
	}
	_ = os.Remove(filepath.Join(in.dir, "RBVControl.new.exe"))
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil { // a plain copy: the browser's "downloaded" mark does not come along
		out.Close()
		return err
	}
	return out.Close()
}

// launchArgs are the start-up flags only this file understands, taken out before the command line is parsed:
// -upgraded (a new copy was just put in place), -after <pid> (wait for the copy being replaced to exit), -portable,
// -uninstall (with -quiet: no questions; -purge: settings too).
type launchArgs struct {
	upgraded, portable      bool
	uninstall, quiet, purge bool
	afterPID                int
	rest                    []string
}

func splitLaunchArgs(args []string) launchArgs {
	var la launchArgs
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-upgraded":
			la.upgraded = true
		case "-portable":
			la.portable = true
		case "-uninstall":
			la.uninstall = true
		case "-quiet":
			la.quiet = true
		case "-purge":
			la.purge = true
		case "-after":
			if i+1 < len(args) {
				la.afterPID, _ = strconv.Atoi(args[i+1])
				i++
			}
		default:
			la.rest = append(la.rest, args[i])
		}
	}
	return la
}

// selfInstall runs first. A copy started from anywhere but the install folder installs itself there and starts the
// installed copy (which takes over from an older one still running); it returns true when this process should just
// exit. Anything that goes wrong leaves it running from where it is.
func selfInstall(la launchArgs) bool {
	in := defaultInstaller()
	if runtime.GOOS != "windows" || la.portable || os.Getenv("RBV_PORTABLE") != "" || in.dir == "" {
		return false
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	if in.isInstalled(exe) {
		return false
	}
	if err := in.place(exe); err != nil {
		return false
	}
	// -after: the installed copy waits for this one to exit before taking over.
	cmd := exec.Command(in.exe(), append(append([]string{}, la.rest...), "-upgraded", "-after", strconv.Itoa(os.Getpid()))...)
	return cmd.Start() == nil
}

// waitForExit waits (up to d) for the copy being replaced to end, so this one can take the single-instance lock.
func waitForExit(pid int, d time.Duration) {
	if pid <= 0 {
		return
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	done := make(chan struct{})
	go func() { _, _ = p.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(d):
	}
}

// removeAllBut deletes everything in the install folder except keep (the running uninstaller, which Windows will not
// let go of until it exits). It reports what it could not remove.
func (in installer) removeAllBut(keep string) []string {
	var left []string
	entries, _ := os.ReadDir(in.dir)
	for _, e := range entries {
		p := filepath.Join(in.dir, e.Name())
		if keep != "" && samePath(p, keep) {
			continue
		}
		if err := os.RemoveAll(p); err != nil {
			left = append(left, p)
		}
	}
	return left
}

// The Add/Remove Programs entry (HKCU, per user, no admin).
const appDisplayName = "RBV Control"

// The publisher and Add/Remove Programs key come from build/brand.json.
var appID, appPublisher = buildcfg.Current.AppID, buildcfg.Current.Publisher

// uninstallEntry is what goes under HKCU\...\Uninstall\<appID>. installDate is kept from an earlier entry.
func uninstallEntry(exe, version string, sizeKB uint32, installDate string) (strs map[string]string, dwords map[string]uint32) {
	q := `"` + exe + `"`
	strs = map[string]string{
		"DisplayName":          appDisplayName,
		"DisplayVersion":       version,
		"Publisher":            appPublisher,
		"InstallLocation":      filepath.Dir(exe),
		"DisplayIcon":          exe + ",0",
		"UninstallString":      q + " -uninstall",
		"QuietUninstallString": q + " -uninstall -quiet",
		"InstallDate":          installDate,
	}
	dwords = map[string]uint32{"NoModify": 1, "NoRepair": 1, "EstimatedSize": sizeKB}
	return
}

// removeFolderCmdLine is the cmd.exe line that removes the install folder after the uninstaller has exited: up to 30
// tries a second apart, stopping once it is gone. cmd /c strips only the outermost quotes, so the inner ones survive.
func removeFolderCmdLine(dir string) string {
	q := `"` + dir + `"`
	return `cmd.exe /c "for /l %i in (1,1,30) do (ping -n 2 127.0.0.1 >nul & rmdir /s /q ` + q +
		` 2>nul & if not exist ` + q + ` exit)"`
}
