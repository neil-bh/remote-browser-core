//go:build windows

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	buildcfg "rbvcontrol/build"
)

func startMenuDir() string {
	return filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs")
}

// The Start menu entry sits at the top of the menu, or in the build's folder if it names one (build/brand.json).
func shortcutPath() string {
	return filepath.Join(startMenuDir(), buildcfg.Current.StartMenuFolder, appDisplayName+".lnk")
}

// ensureShortcut puts "RBV Control" in the Start menu, pointing at the installed copy (only when it is missing: making
// one takes PowerShell about a second).
func ensureShortcut(target string) {
	lnk := shortcutPath()
	if _, err := os.Stat(lnk); err == nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(lnk), 0o700)
	// The paths go in through the environment: any quote in a folder name stays data, never script.
	ps := "$s=(New-Object -ComObject WScript.Shell).CreateShortcut($env:RBV_LNK);$s.TargetPath=$env:RBV_TARGET;" +
		"$s.WorkingDirectory=$env:RBV_DIR;$s.Description='RBV Control';$s.Save()"
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", ps)
	cmd.Env = append(os.Environ(), "RBV_LNK="+lnk, "RBV_TARGET="+target, "RBV_DIR="+filepath.Dir(target))
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	_ = cmd.Run()
}

// removeShortcuts takes the Start menu entry away, and the build's folder if nothing else is in it.
func removeShortcuts() {
	_ = os.Remove(shortcutPath())
	if buildcfg.Current.StartMenuFolder != "" {
		_ = os.Remove(filepath.Dir(shortcutPath())) // fails, harmlessly, while something else is there
	}
}
