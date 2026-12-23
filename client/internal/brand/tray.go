package brand

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"
)

// Tray icon colours, one per connection state, so the notification-area icon says at a glance whether the agent can
// see the browser: green up, teal carried by another session, amber connecting or retrying, red needs a fix, grey off.
var trayColours = map[string]color.RGBA{
	"up":         {0x16, 0xa3, 0x4a, 0xff},
	"covered":    {0x0d, 0x94, 0x88, 0xff},
	"connecting": {0xf5, 0x9e, 0x0b, 0xff},
	"retrying":   {0xf5, 0x9e, 0x0b, 0xff},
	"needs-fix":  {0xdc, 0x26, 0x26, 0xff},
	"stopped":    {0x8a, 0x8a, 0x8a, 0xff},
}

var (
	trayMu    sync.Mutex
	trayCache = map[string][]byte{}
)

// TrayIcon returns the app icon with a status dot in the bottom-right corner, as PNG bytes. Unknown states get grey.
func TrayIcon(state string) []byte {
	trayMu.Lock()
	defer trayMu.Unlock()
	if b, ok := trayCache[state]; ok {
		return b
	}
	col, ok := trayColours[state]
	if !ok {
		col = trayColours["stopped"]
	}
	base, err := png.Decode(bytes.NewReader(Icon64))
	if err != nil {
		return Icon64
	}
	b := base.Bounds()
	img := image.NewRGBA(b)
	draw.Draw(img, b, base, b.Min, draw.Src)
	// A dot of radius 13 with a 3 px white ring, so it reads on light and dark taskbars.
	cx, cy := b.Max.X-15, b.Max.Y-15
	white := color.RGBA{0xff, 0xff, 0xff, 0xff}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			dx, dy := x-cx, y-cy
			d2 := dx*dx + dy*dy
			if d2 <= 13*13 {
				img.Set(x, y, col)
			} else if d2 <= 16*16 {
				img.Set(x, y, white)
			}
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		return Icon64
	}
	trayCache[state] = out.Bytes()
	return trayCache[state]
}
