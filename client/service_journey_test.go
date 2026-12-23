package main

import (
	"os"
	"strings"
	"testing"
	"time"

	"rbvcontrol/internal/rbv"
)

func TestJourneyKeptHighlightedAndReloaded(t *testing.T) {
	s := newTestService(t, "", 1)
	now := time.Now()
	s.onJourney(rbv.JourneyEntry{ID: 1, At: now, Who: "you", Kind: "site", Text: "went to bbc.co.uk", Site: "bbc.co.uk", URL: "https://www.bbc.co.uk/", Highlight: true})
	s.onJourney(rbv.JourneyEntry{ID: 2, At: now, Who: "you", Kind: "page", Text: "opened a page on bbc.co.uk", URL: "https://www.bbc.co.uk/news"})
	s.onJourney(rbv.JourneyEntry{ID: 2, At: now, Who: "you", Kind: "page", Text: "opened a page on bbc.co.uk", URL: "https://www.bbc.co.uk/news", Title: "BBC News"}) // the title arrives
	s.onJourney(rbv.JourneyEntry{ID: 3, At: now.AddDate(0, 0, -30), Who: "you", Kind: "site", Text: "went to old.test", Highlight: true})
	if j := s.GetJourney(); len(j) != 3 || j[1].Title != "BBC News" {
		t.Fatalf("journey: %+v", j)
	}
	var home []string
	for _, a := range s.GetActivity() {
		home = append(home, a.Who+": "+a.Text)
	}
	if strings.Join(home, " | ") != "you: You went to bbc.co.uk | you: You went to old.test" {
		t.Fatalf("home: %v", home)
	}

	// a restart reads it back, newest versions only, without the lines older than JourneyDays (7)
	s2, err := NewCDPService(s.path)
	if err != nil {
		t.Fatal(err)
	}
	j := s2.GetJourney()
	if len(j) != 2 || j[1].Title != "BBC News" {
		t.Fatalf("reloaded: %+v", j)
	}
	s2.jr.j.Handle(rbv.BrowserEvent{Kind: "signin", Tab: "x", URL: "https://a.test/", At: time.Now()})
	if got := s2.GetJourney(); got[len(got)-1].ID != 4 {
		t.Fatalf("ids must continue after the saved ones: %+v", got[len(got)-1])
	}

	// "only while the app runs": nothing on disk
	c := s2.GetConnSettings()
	c.JourneyDays = 0
	s2.SaveConnSettings(c)
	s3, _ := NewCDPService(s.path)
	if _, err := os.Stat(s3.journeyPath()); !os.IsNotExist(err) || len(s3.GetJourney()) != 0 {
		t.Fatalf("days=0 must leave no file (%v) and no list (%d)", err, len(s3.GetJourney()))
	}
}

func TestWhoDid(t *testing.T) {
	s := newTestService(t, "", 1)
	now := time.Now()
	if s.whoDid(now, "https://a.test/") != "you" {
		t.Fatal("nothing from the agent: you")
	}
	s.acc.mu.Lock()
	s.acc.lastAct, s.acc.lastActArg, s.acc.lastActAt = "goto", "https://www.a.test/page/", now.Add(-40*time.Second)
	s.acc.mu.Unlock()
	if s.whoDid(now, "https://a.test/page") != "agent" {
		t.Fatal("the page the agent asked for, loading slowly: the agent")
	}
	if s.whoDid(now, "https://b.test/") != "you" {
		t.Fatal("another page, long after the agent's command: you")
	}
	s.acc.mu.Lock()
	s.acc.lastAct, s.acc.lastActAt = "click", now.Add(-3*time.Second)
	s.acc.mu.Unlock()
	if s.whoDid(now, "https://b.test/") != "agent" {
		t.Fatal("just after the agent clicked: the agent")
	}
}

// An older file may name the agent differently; anything that is not "you" loads as "agent".
func TestJourneyLegacyWhoLoadsAsAgent(t *testing.T) {
	s := newTestService(t, "", 1)
	now := time.Now()
	s.onJourney(rbv.JourneyEntry{ID: 1, At: now, Who: "assistant", Kind: "page", Text: "a"})
	s.onJourney(rbv.JourneyEntry{ID: 2, At: now, Who: "you", Kind: "page", Text: "b"})
	s2, err := NewCDPService(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if j := s2.GetJourney(); len(j) != 2 || j[0].Who != "agent" || j[1].Who != "you" {
		t.Fatalf("reloaded: %+v", j)
	}
}
