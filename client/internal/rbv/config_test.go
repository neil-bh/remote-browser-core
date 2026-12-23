package rbv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConfigRoundTripAndValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rbv-control", "config.json")

	// Missing file: default config, nothing written.
	c, err := LoadConfig(path)
	if err != nil || len(c.Endpoints) != 0 {
		t.Fatalf("default config wrong: %+v %v", c, err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("LoadConfig must not write the file")
	}

	if err := c.Add(Endpoint{Name: "Lab tunnel", URL: "http://127.0.0.1:9333"}); err != nil {
		t.Fatalf("add: %v", err)
	}
	if err := c.Add(Endpoint{Name: "lab tunnel", URL: "http://127.0.0.1:9444"}); err == nil {
		t.Error("duplicate name (case-insensitive) accepted")
	}
	if err := c.Add(Endpoint{Name: "Remote", URL: "http://10.1.2.3:9222"}); err == nil {
		t.Error("non-loopback endpoint accepted")
	}
	if err := c.Add(Endpoint{Name: "  ", URL: "http://127.0.0.1:9555"}); err == nil {
		t.Error("blank name accepted")
	}
	if err := c.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0o600 {
		t.Errorf("config mode %v, want 0600", info.Mode().Perm())
	}

	back, err := LoadConfig(path)
	if err != nil || len(back.Endpoints) != 1 {
		t.Fatalf("reload: %+v %v", back, err)
	}
	if err := back.Remove("Lab tunnel"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := back.Remove("Lab tunnel"); err == nil {
		t.Error("removing a missing endpoint should fail")
	}
	if _, ok := back.Find("http://127.0.0.1:9222"); ok {
		t.Error("the RBV Browser endpoint must not be pre-populated")
	}
}

func TestLoadConfigRefusesNonLoopbackEndpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"endpoints":[{"name":"bad","url":"http://203.0.113.7:9222"}]}`), 0o600)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("config with a non-loopback endpoint was accepted")
	}
}

func TestSettingsThemeAndWindowStateRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(path, []byte(`{"settings":{"theme":"purple"}}`), 0o600)
	c, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if c.Settings.Theme != "system" {
		t.Errorf("a bad theme must fall back to system, got %q", c.Settings.Theme)
	}
	if ValidateSettings(Settings{Theme: "neon"}) == nil {
		t.Error("an unknown theme was accepted")
	}
	c.Settings.Theme = "dark"
	c.Window = &WindowState{X: 10, Y: 20, Width: 1180, Height: 760}
	c.LastEndpoint = "http://127.0.0.1:9223"
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	back, _ := LoadConfig(path)
	if back.Settings.Theme != "dark" || back.Window == nil || back.Window.Width != 1180 || back.LastEndpoint != "http://127.0.0.1:9223" {
		t.Errorf("round trip lost data: %+v", back)
	}
}
