//go:build !windows

package main

import "os/exec"

// killProfileProcesses is the non-Windows stand-in (used by the tests on Linux): it ends processes that use the profile.
func killProfileProcesses(profile string) {
	_ = exec.Command("pkill", "-f", "--", profile).Run()
}
