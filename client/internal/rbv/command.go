package rbv

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// Command is one action asked for on the command line, either at first start or handed to a running copy.
//
//	RBVControl.exe                         open the window
//	RBVControl.exe -open youtube.com       open the address in a new tab of the built-in browser (starts it if needed)
//	RBVControl.exe -shot out.png           save a screenshot of the built-in browser's first tab to out.png
//	RBVControl.exe -shot out.png -match yt -full -endpoint "RBV Browser"
type Command struct {
	Kind     string // gui | open | shot
	URL      string // open: the address (checked with NormalizeURL)
	Out      string // shot: the PNG file to write
	Match    string // shot: the tab whose address or title contains this text (default: the first tab)
	Full     bool   // shot: the whole page, not just the visible part
	Endpoint string // shot: a configured browser's name or address (default: the built-in browser)
	Tray     bool   // start hidden in the notification area (used by "Start with Windows")
}

// ParseCommand reads the arguments after the program name. Nothing is run here; the caller decides what to do.
func ParseCommand(args []string) (Command, error) {
	fs := flag.NewFlagSet("RBVControl", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	open := fs.String("open", "", "open this address in a new tab of the built-in browser")
	shot := fs.String("shot", "", "save a screenshot to this PNG file")
	match := fs.String("match", "", "with -shot: the tab whose address or title contains this text")
	full := fs.Bool("full", false, "with -shot: the whole page, not just the visible part")
	endpoint := fs.String("endpoint", "", "with -shot: a configured browser's name or address")
	tray := fs.Bool("tray", false, "start hidden in the notification area")
	connect := fs.Bool("connect", false, "start the RBV Browser and the tunnel to the server")
	disconnect := fs.Bool("disconnect", false, "stop the tunnel to the server")
	if err := fs.Parse(args); err != nil {
		return Command{}, fmt.Errorf("%v (use -open <address> or -shot <file.png>)", err)
	}
	if fs.NArg() > 0 {
		return Command{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	switch {
	case *connect && *disconnect:
		return Command{}, errors.New("use -connect or -disconnect, not both")
	case *connect:
		return Command{Kind: "connect", Tray: *tray}, nil
	case *disconnect:
		return Command{Kind: "disconnect", Tray: *tray}, nil
	case *open != "" && *shot != "":
		return Command{}, errors.New("use -open or -shot, not both")
	case *open != "":
		addr, err := NormalizeURL(*open)
		if err != nil {
			return Command{}, err
		}
		return Command{Kind: "open", URL: addr}, nil
	case *shot != "":
		out := *shot
		if !strings.HasSuffix(strings.ToLower(out), ".png") {
			out += ".png"
		}
		return Command{Kind: "shot", Out: filepath.Clean(out), Match: *match, Full: *full, Endpoint: *endpoint}, nil
	case *match != "" || *full || *endpoint != "":
		return Command{}, errors.New("-match, -full and -endpoint only work with -shot")
	}
	return Command{Kind: "gui", Tray: *tray}, nil
}
