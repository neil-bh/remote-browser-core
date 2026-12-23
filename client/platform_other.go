//go:build !windows

package main

import (
	"errors"
	"os/exec"
)

// Stand-ins so the service builds and its tests run on Linux. The app itself only ships for Windows.
func prepareHidden(*exec.Cmd)            {}
func bindToApp(*exec.Cmd)                {}
func setStartWithWindows(bool) error     { return errors.New("only on Windows") }
func openFolder(dir string) error        { return exec.Command("xdg-open", dir).Start() }
func openConsole(string, []string) error { return errors.New("only on Windows") }
