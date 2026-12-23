package brand

import (
	"bytes"
	"image/png"
	"testing"
)

func TestTrayIconHasTheStateColourInTheCorner(t *testing.T) {
	for state, want := range trayColours {
		img, err := png.Decode(bytes.NewReader(TrayIcon(state)))
		if err != nil {
			t.Fatalf("%s: %v", state, err)
		}
		b := img.Bounds()
		r, g, bl, _ := img.At(b.Max.X-15, b.Max.Y-15).RGBA()
		if uint8(r>>8) != want.R || uint8(g>>8) != want.G || uint8(bl>>8) != want.B {
			t.Errorf("%s: centre of dot is %d,%d,%d", state, r>>8, g>>8, bl>>8)
		}
	}
	if !bytes.Equal(TrayIcon("nonsense"), TrayIcon("stopped")) {
		t.Error("unknown state should look stopped")
	}
}
