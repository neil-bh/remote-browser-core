package rbv

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Endpoint is one CDP endpoint the app watches, e.g. the RBV debug browser on 127.0.0.1:9222.
// The URL is the only machine-specific value; it lives in the user's config file, never in code.
type Endpoint struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Status is what the app shows for one endpoint: whether it answers, and which browser it is.
type Status struct {
	Name      string `json:"name"`
	URL       string `json:"url"`
	Reachable bool   `json:"reachable"`
	Browser   string `json:"browser"`
	Error     string `json:"error"`
}

// ValidateEndpointURL accepts only an http:// URL on loopback, with an explicit port.
func ValidateEndpointURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("not a URL: %w", err)
	}
	if u.Scheme != "http" {
		return fmt.Errorf("endpoint must be http://, got %q", u.Scheme)
	}
	if u.Port() == "" {
		return errors.New("endpoint needs an explicit port, for example http://127.0.0.1:9222")
	}
	return requireLoopback(u.Hostname())
}

// CheckEndpoint asks /json/version whether the endpoint answers, and which browser it is.
func CheckEndpoint(ctx context.Context, ep Endpoint) Status {
	st := Status{Name: ep.Name, URL: ep.URL}
	if err := ValidateEndpointURL(ep.URL); err != nil {
		st.Error = err.Error()
		return st
	}
	body, err := getJSON(ctx, ep.URL, "/json/version")
	if err != nil {
		st.Error = shortError(err)
		return st
	}
	var v Version
	if err := json.Unmarshal(body, &v); err != nil {
		st.Error = "answered, but not with a CDP version document"
		return st
	}
	st.Reachable = true
	st.Browser = v.Browser
	return st
}

// shortError keeps the status line readable: the first line, without the long URL noise.
func shortError(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, ": "); i >= 0 && strings.Contains(msg, "dial") {
		return "nothing listening (connection refused or timed out)"
	}
	return msg
}

// Settings are the choices in the Options dialog. They are saved in the config file. Every default is the safe
// choice: nothing is brought to the front unless the user asks for it.
type Settings struct {
	Theme              string `json:"theme"`              // system | light | dark
	AllowScript        bool   `json:"allowScript"`        // the console panel may run JavaScript in a page
	StartMinimised     bool   `json:"startMinimised"`     // the built-in browser starts minimised
	NewTabInBackground bool   `json:"newTabInBackground"` // a new tab does not bring the browser forward
	ConfirmQuit        bool   `json:"confirmQuit"`        // ask before closing the app while the built-in browser has pages
	ConfirmClose       bool   `json:"confirmClose"`       // ask before the Close button shuts the built-in browser
	ConfirmRemove      bool   `json:"confirmRemove"`      // ask before removing an endpoint from the list
}

// DefaultSettings is what a new install (or a config file without a settings block) uses.
func DefaultSettings() Settings {
	return Settings{Theme: "system", AllowScript: false, StartMinimised: true, NewTabInBackground: true, ConfirmQuit: true, ConfirmClose: true, ConfirmRemove: true}
}

// ValidateSettings refuses values the app cannot act on.
func ValidateSettings(st Settings) error {
	switch st.Theme {
	case "system", "light", "dark":
		return nil
	}
	return fmt.Errorf("theme %q must be system, light or dark", st.Theme)
}

// WindowState is where the window was when the app last closed, so it opens in the same place.
type WindowState struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// DockPrefs remember the docked side panel between runs.
type DockPrefs struct {
	Docked bool   `json:"docked"`
	Width  int    `json:"width"` // the panel's width in DIPs (100% scaling pixels)
	Side   string `json:"side"`  // right | left
}

// Config is the app's saved list of endpoints and settings.
type Config struct {
	Endpoints    []Endpoint   `json:"endpoints"`
	Settings     Settings     `json:"settings"`
	Window       *WindowState `json:"window,omitempty"`
	Dock         *DockPrefs   `json:"dock,omitempty"`
	LastEndpoint string       `json:"lastEndpoint,omitempty"` // the browser selected when the app last closed
	Connection   ConnSettings `json:"connection"`             // the tunnel to the server and the RBV Browser (Settings page)
}

// DefaultConfigPath is %APPDATA%\rbv-control\config.json on Windows.
func DefaultConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "rbv-control", "config.json"), nil
}

// DefaultConfig is used when no config file exists yet: an empty list. Browsers are added by the user, or by the
// built-in browser, which adds itself on first launch.
func DefaultConfig() *Config {
	return &Config{Endpoints: []Endpoint{}, Settings: DefaultSettings(), Connection: DefaultConnSettings()}
}

// LoadConfig reads the config. A missing file gives the default config and writes nothing.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return DefaultConfig(), nil
	}
	if err != nil {
		return nil, err
	}
	c := Config{Settings: DefaultSettings(), Connection: DefaultConnSettings()} // missing blocks keep the defaults
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("config %s is not valid JSON: %w", path, err)
	}
	if ValidateSettings(c.Settings) != nil {
		c.Settings.Theme = "system"
	}
	if ValidateSavedSettings(c.Connection) != nil {
		c.Connection = DefaultConnSettings() // a hand-edited file cannot leave the tunnel unstartable
	}
	for _, ep := range c.Endpoints {
		if err := ValidateEndpointURL(ep.URL); err != nil {
			return nil, fmt.Errorf("config endpoint %q: %w", ep.Name, err)
		}
	}
	return &c, nil
}

// Save writes the config atomically (temp file, then rename) so a crash cannot leave half a file.
func (c *Config) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Add appends an endpoint after checking its name and URL. Names must be unique.
func (c *Config) Add(ep Endpoint) error {
	ep.Name = strings.TrimSpace(ep.Name)
	if ep.Name == "" {
		return errors.New("give the endpoint a name")
	}
	if err := ValidateEndpointURL(ep.URL); err != nil {
		return err
	}
	for _, have := range c.Endpoints {
		if strings.EqualFold(have.Name, ep.Name) {
			return fmt.Errorf("an endpoint called %q already exists", ep.Name)
		}
	}
	c.Endpoints = append(c.Endpoints, ep)
	return nil
}

// Remove deletes the endpoint with the given name.
func (c *Config) Remove(name string) error {
	for i, have := range c.Endpoints {
		if have.Name == name {
			c.Endpoints = append(c.Endpoints[:i], c.Endpoints[i+1:]...)
			return nil
		}
	}
	return fmt.Errorf("no endpoint called %q", name)
}

// Find returns the configured endpoint with this URL; tab listing is only allowed for these.
func (c *Config) Find(rawURL string) (Endpoint, bool) {
	for _, ep := range c.Endpoints {
		if ep.URL == rawURL {
			return ep, true
		}
	}
	return Endpoint{}, false
}
