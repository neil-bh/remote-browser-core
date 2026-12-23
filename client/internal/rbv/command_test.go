package rbv

import "testing"

func TestParseCommand(t *testing.T) {
	cases := []struct {
		args []string
		want Command
	}{
		{nil, Command{Kind: "gui"}},
		{[]string{"-open", "youtube.com"}, Command{Kind: "open", URL: "https://youtube.com"}},
		{[]string{"-shot", "C:\\tmp\\page"}, Command{Kind: "shot", Out: "C:\\tmp\\page.png"}},
		{[]string{"-shot", "a.PNG", "-match", "yt", "-full", "-endpoint", "RBV Browser"}, Command{Kind: "shot", Out: "a.PNG", Match: "yt", Full: true, Endpoint: "RBV Browser"}},
	}
	for _, c := range cases {
		got, err := ParseCommand(c.args)
		if err != nil {
			t.Errorf("ParseCommand(%q): %v", c.args, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseCommand(%q) = %+v, want %+v", c.args, got, c.want)
		}
	}
}

func TestParseCommandRefusesMistakes(t *testing.T) {
	bad := [][]string{
		{"-open", "javascript:alert(1)"},
		{"-open", "x", "-shot", "y.png"},
		{"-match", "yt"},
		{"-open"},
		{"stray"},
		{"-bogus"},
	}
	for _, args := range bad {
		if c, err := ParseCommand(args); err == nil {
			t.Errorf("ParseCommand(%q) accepted: %+v", args, c)
		}
	}
}
