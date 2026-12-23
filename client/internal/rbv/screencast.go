package rbv

// The live view's stream: the page's own screencast. The browser sends a JPEG only when what is on screen changes, so a
// still page costs nothing, and it scales the picture itself. Nothing is written to disk anywhere: each frame replaces
// the one before.

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

// Frame is one picture from a page's screencast.
type Frame struct {
	Data   string // base64 JPEG
	Width  int    // the page's size in CSS pixels, for the picture's shape
	Height int
}

// Screencast streams one page until ctx ends or the page goes away. A frame is passed to emit at most once per minGap
// (the rate the user chose): each frame is shown at once but acknowledged only once that time is up, and the browser
// holds back the next one until it is. maxWidth and maxHeight bound the picture; quality is the JPEG quality, 1..100.
func Screencast(ctx context.Context, wsURL string, maxWidth, maxHeight, quality int, minGap time.Duration, emit func(Frame)) error {
	if err := ValidateLoopbackWS(wsURL); err != nil {
		return err
	}
	c, err := dialWS(ctx, wsURL)
	if err != nil {
		return err
	}
	_ = c.conn.SetDeadline(time.Time{})
	defer c.close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		select {
		case <-ctx.Done():
			_ = c.conn.Close()
		case <-stop:
		}
	}()
	write := func(id int, method string, params map[string]any) error {
		b, _ := json.Marshal(map[string]any{"id": id, "method": method, "params": params})
		return c.writeFrame(0x1, b)
	}
	if err := write(1, "Page.startScreencast", map[string]any{"format": "jpeg", "quality": quality, "maxWidth": maxWidth, "maxHeight": maxHeight, "everyNthFrame": 1}); err != nil {
		return err
	}
	next := 100
	for {
		msg, err := c.readMessage()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		var m struct {
			ID     int `json:"id"`
			Method string
			Error  *struct{ Message string }
			Params struct {
				Data      string
				SessionID int `json:"sessionId"`
				Metadata  struct {
					DeviceWidth  float64 `json:"deviceWidth"`
					DeviceHeight float64 `json:"deviceHeight"`
				}
			}
		}
		if json.Unmarshal(msg, &m) != nil {
			continue
		}
		if m.ID == 1 && m.Error != nil {
			return errors.New("the browser refused the live view: " + m.Error.Message)
		}
		if m.Method == "Inspector.detached" || m.Method == "Inspector.targetCrashed" {
			return errors.New("the page went away")
		}
		if m.Method != "Page.screencastFrame" {
			continue
		}
		emit(Frame{Data: m.Params.Data, Width: int(m.Params.Metadata.DeviceWidth), Height: int(m.Params.Metadata.DeviceHeight)})
		// hold the acknowledgement until the gap is up: the browser sends nothing more until then
		select {
		case <-time.After(minGap):
		case <-ctx.Done():
			return nil
		}
		next++
		if err := write(next, "Page.screencastFrameAck", map[string]any{"sessionId": m.Params.SessionID}); err != nil {
			return err
		}
	}
}
