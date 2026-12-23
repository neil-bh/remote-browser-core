package main

import (
	"testing"

	"rbvcontrol/internal/rbv"
)

func TestPickTabMatchesAddressOrTitle(t *testing.T) {
	tabs := []rbv.Tab{{ID: "1", Title: "Home", URL: "https://a.example/"}, {ID: "2", Title: "YouTube", URL: "https://youtube.com/x"}}
	if got, ok := pickTab(tabs, ""); !ok || got.ID != "1" {
		t.Errorf("empty match should take the first tab, got %+v", got)
	}
	if got, ok := pickTab(tabs, "youtube"); !ok || got.ID != "2" {
		t.Errorf("match by address/title failed: %+v", got)
	}
	if _, ok := pickTab(tabs, "nothing"); ok {
		t.Error("a non-matching text picked a tab")
	}
	if _, ok := pickTab(nil, ""); ok {
		t.Error("no tabs should give no pick")
	}
}

func TestCheckPageURLOnlyReachesConfiguredBrowsers(t *testing.T) {
	s := &CDPService{cfg: &rbv.Config{Endpoints: []rbv.Endpoint{{Name: "b", URL: "http://127.0.0.1:9223"}}}}
	if err := s.checkPageURL("ws://127.0.0.1:9223/devtools/page/T1"); err != nil {
		t.Errorf("a page of a listed browser was refused: %v", err)
	}
	if err := s.checkPageURL("ws://127.0.0.1:5555/devtools/page/T1"); err == nil {
		t.Error("a loopback port that is not a listed browser was accepted")
	}
	if err := s.checkPageURL("ws://203.0.113.7:9223/devtools/page/T1"); err == nil {
		t.Error("a non-loopback address was accepted")
	}
}
