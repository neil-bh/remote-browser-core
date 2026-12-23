// Package buildcfg holds the settings fixed when the app is built (brand.json beside this file). A fork or a private
// build changes that one file (and the emblem pictures) instead of the code.
package buildcfg

import (
	_ "embed"
	"encoding/json"
	"strings"
	"unicode"
)

//go:embed brand.json
var raw []byte

// Config is brand.json. Every field may be empty: that switches the thing off or leaves the plain default.
type Config struct {
	Publisher       string `json:"publisher"`       // shown in Add/Remove Programs, the exe's details and About
	AgentName       string `json:"agentName"`       // how the app names the agent; "" = "the agent"
	StartMenuFolder string `json:"startMenuFolder"` // "" = the shortcut sits at the top of the Start menu
	AppID           string `json:"appID"`           // the Add/Remove Programs key
	InstanceID      string `json:"instanceID"`      // the single-instance lock's name
	// Both empty = updates come only from your own server over SSH.
	UpdateManifestURL    string `json:"updateManifestURL"` // a latest.json for released builds
	UpdateAssetPrefix    string `json:"updateAssetPrefix"` // every download URL in it must start with this
	DefaultServerAddress string `json:"defaultServerAddress"`
	// ReportURL, when set (https only), is told "this version is installed here"; ReportHeaders go with it.
	ReportURL     string            `json:"reportURL"`
	ReportHeaders map[string]string `json:"reportHeaders"`
}

// Current is the embedded brand.json.
var Current = load()

func load() Config {
	var c Config
	if err := json.Unmarshal(raw, &c); err != nil {
		panic("build/brand.json: " + err.Error())
	}
	if c.AppID == "" {
		c.AppID = "RBVControl"
	}
	if c.InstanceID == "" {
		c.InstanceID = "io.github.neil-bh.rbv-control"
	}
	c.AgentName = cleanName(c.AgentName)
	return c
}

// cleanName drops control characters and keeps a name short enough for a menu line.
func cleanName(s string) string {
	s = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s))
	if r := []rune(s); len(r) > 40 {
		s = strings.TrimSpace(string(r[:40]))
	}
	return s
}

// Agent is the agent as user-facing text names it in the middle of a sentence.
func (c Config) Agent() string {
	if c.AgentName != "" {
		return c.AgentName
	}
	return "the agent"
}

// AgentStart is Agent at the start of a sentence.
func (c Config) AgentStart() string {
	if c.AgentName != "" {
		return c.AgentName
	}
	return "The agent"
}
