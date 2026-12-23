package main

import (
	"os"
	"strings"
	"testing"

	buildcfg "rbvcontrol/build"
	"rbvcontrol/internal/rbv"
)

// Tests expect the neutral wording, whatever brand.json this copy is built with.
func TestMain(m *testing.M) {
	buildcfg.Current.AgentName = ""
	os.Exit(m.Run())
}

func TestAgentName(t *testing.T) {
	was := buildcfg.Current.AgentName
	t.Cleanup(func() { buildcfg.Current.AgentName = was })
	o := Overview{Browser: BrowserState{Running: true}}
	o.Tunnel.State = rbv.TunUp
	for name, want := range map[string][2]string{"": {"The agent", "the agent"}, "Robo": {"Robo", "Robo"}} {
		buildcfg.Current.AgentName = name
		if _, h := verdict(o); h != want[0]+" can see your browser." {
			t.Errorf("headline: %q", h)
		}
		if got := subject("agent"); got != want[0] {
			t.Errorf("journey subject: %q", got)
		}
		if got := subject("you"); got != "You" {
			t.Errorf("journey subject: %q", got)
		}
		s := newTestService(t, "ssh", 1)
		s.StopAgent()
		a := s.GetActivity()
		last := a[len(a)-1]
		if last.Text != "You stopped "+want[1] || !strings.HasPrefix(last.Detail, want[0]+" will have to ask") {
			t.Errorf("activity: %q / %q", last.Text, last.Detail)
		}
	}
}
