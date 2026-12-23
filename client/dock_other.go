//go:build !windows

package main

import (
	"errors"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Docking beside the browser is a Windows feature (it moves the RBV Browser's window). Elsewhere the page offers it
// as unavailable.
type noDocker struct{}

func newDocker(*CDPService, *application.WebviewWindow) docker { return noDocker{} }

func (noDocker) Start(int, string) error { return nil }
func (noDocker) Stop()                   {}
func (noDocker) Status() DockStatus {
	return DockStatus{Note: "Docking beside the browser works on Windows."}
}
func (noDocker) Saved() (int, int, int, int, bool) { return 0, 0, 0, 0, false }
func (noDocker) HideBrowser() error {
	return errors.New("hiding the browser works on Windows")
}
func (noDocker) ShowBrowser() {}
func (noDocker) Rescue()      {}
