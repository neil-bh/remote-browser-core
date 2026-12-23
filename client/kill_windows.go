//go:build windows

package main

import (
	"os/exec"
	"strings"
	"syscall"
)

// killProfileProcesses ends every process whose command line uses this profile folder. Edge keeps child processes
// (renderers, GPU, utility) after the main process exits, and they hold files in the profile, so deleting the folder
// fails until they are gone. Matching on the profile path catches children whose parent has already exited.
func killProfileProcesses(profile string) {
	safe := strings.ReplaceAll(profile, "'", "''")
	script := "Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -and $_.CommandLine.Contains('" +
		safe + "') } | ForEach-Object { Stop-Process -Id $_.ProcessId -Force -ErrorAction SilentlyContinue }"
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW: no console flash
	_ = cmd.Run()
}
