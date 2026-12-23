//go:build windows

package main

// Add/Remove Programs: the installed copy keeps its HKCU Uninstall entry current on every start (so the version shown
// there is the one running), and "RBVControl.exe -uninstall" takes it all away again. No admin rights anywhere.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"rbvcontrol/internal/rbv"
)

var uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + appID

// registerInstalled writes the Add/Remove Programs entry and makes sure the Start menu entry is in place. Only the installed copy does this; a -portable copy leaves no trace.
func registerInstalled(version string) {
	in := defaultInstaller()
	exe, err := os.Executable()
	if err != nil || !in.isInstalled(exe) {
		return
	}
	exe = in.exe()
	var sizeKB uint32
	if fi, err := os.Stat(exe); err == nil {
		sizeKB = uint32((fi.Size() + 1023) / 1024)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, uninstallKey, registry.SET_VALUE|registry.QUERY_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	date, _, err := k.GetStringValue("InstallDate")
	if err != nil || date == "" {
		date = time.Now().Format("20060102")
	}
	strs, dwords := uninstallEntry(exe, version, sizeKB, date)
	for n, v := range strs {
		_ = k.SetStringValue(n, v)
	}
	for n, v := range dwords {
		_ = k.SetDWordValue(n, v)
	}
	ensureShortcut(exe)
}

func messageBox(text string, flags uint32) int32 {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(appDisplayName)
	r, _ := windows.MessageBox(0, t, c, flags)
	return r
}

const idYes = 6

// runUninstall removes RBV Control: the running copy, the Start menu and startup entries, the Add/Remove Programs
// entry and the install folder. Settings (%APPDATA%\rbv-control) stay unless purge; the RBV Browser's profile (its
// logins) is never touched.
func runUninstall(quiet, purge bool) {
	in := defaultInstaller()
	if in.dir == "" {
		return
	}
	if !quiet && messageBox("Remove RBV Control from this computer?\n\nYour settings and the RBV Browser's logins are kept.",
		windows.MB_YESNO|windows.MB_ICONQUESTION) != idYes {
		return
	}
	stopOtherCopies(in.dir)
	_ = setStartWithWindows(false)
	removeShortcuts()
	_ = registry.DeleteKey(registry.CURRENT_USER, uninstallKey)
	if purge {
		if p, err := rbv.DefaultConfigPath(); err == nil {
			_ = os.RemoveAll(filepath.Dir(p))
		}
		if d, err := os.UserConfigDir(); err == nil { // the window's WebView2 data (Wails names it after the exe)
			_ = os.RemoveAll(filepath.Join(d, "RBVControl.exe"))
		}
	}
	self, _ := os.Executable()
	in.removeAllBut(self)
	if !quiet { // before the clean-up starts: while the box is open this copy still holds its exe
		messageBox("RBV Control has been removed.", windows.MB_OK|windows.MB_ICONINFORMATION)
	}
	// This copy is still running from the folder: a short-lived cmd removes the rest once it has exited, retrying
	// for half a minute (an antivirus scan can hold the file a moment). The command line is written out by hand:
	// Go's own quoting turns the inner quotes into \", which cmd does not understand.
	cmd := exec.Command("cmd.exe")
	cmd.Dir = os.TempDir()
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow, CmdLine: removeFolderCmdLine(in.dir)}
	_ = cmd.Start()
}

// stopOtherCopies ends every RBV Control running from the install folder except this one (its ssh tunnel goes with it:
// the job object in platform_windows.go).
func stopOtherCopies(dir string) {
	safe := strings.ReplaceAll(dir, "'", "''")
	ps := "Get-Process | Where-Object { $_.Id -ne " + strconv.Itoa(os.Getpid()) + " -and $_.Path -and $_.Path.StartsWith('" +
		safe + "\\', 'OrdinalIgnoreCase') } | Stop-Process -Force -ErrorAction SilentlyContinue"
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	_ = cmd.Run()
}
