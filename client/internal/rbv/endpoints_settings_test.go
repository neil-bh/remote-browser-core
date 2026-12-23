package rbv

import (
	"os"
	"path/filepath"
	"testing"
)

// A config written before settings existed keeps the safe defaults, and saved settings survive a reload.
func TestSettingsDefaultsAndRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"endpoints":[]}`), 0o600)
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Settings != DefaultSettings() {
		t.Fatalf("missing settings block should keep defaults, got %+v", c.Settings)
	}
	c.Settings.ConfirmQuit = false
	c.Settings.StartMinimised = false
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if back.Settings.ConfirmQuit || back.Settings.StartMinimised || !back.Settings.ConfirmClose {
		t.Errorf("saved settings not kept: %+v", back.Settings)
	}
}
