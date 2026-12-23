package rbv

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// writeServerFrame writes an unmasked server frame (servers never mask).
func writeServerFrame(w io.Writer, op byte, payload []byte) error {
	hdr := []byte{0x80 | op}
	n := len(payload)
	switch {
	case n < 126:
		hdr = append(hdr, byte(n))
	case n <= 0xFFFF:
		hdr = append(hdr, 126)
		hdr = binary.BigEndian.AppendUint16(hdr, uint16(n))
	default:
		hdr = append(hdr, 127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	_, err := w.Write(append(hdr, payload...))
	return err
}

// readClientFrame reads one masked client frame and returns its unmasked payload.
func readClientFrame(r *bufio.Reader) ([]byte, error) {
	var h [2]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return nil, err
	}
	n := uint64(h[1] & 0x7F)
	if n == 126 {
		var b [2]byte
		io.ReadFull(r, b[:])
		n = uint64(binary.BigEndian.Uint16(b[:]))
	}
	var mk [4]byte
	io.ReadFull(r, mk[:])
	p := make([]byte, n)
	io.ReadFull(r, p)
	for i := range p {
		p[i] ^= mk[i%4]
	}
	return p, nil
}

// fakeCDP is a page target: it completes the websocket upgrade, reads one captureScreenshot request,
// then sends an unrelated event, a ping, and the reply (a large payload, so the 16-bit length path runs).
func fakeCDP(t *testing.T, pngB64 string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("no hijack")
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		key := r.Header.Get("Sec-WebSocket-Key")
		io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: "+wsAccept(key)+"\r\n\r\n")

		// The client first asks for focus emulation (id 1), then the capture (id 2).
		req, err := readClientFrame(rw.Reader)
		if err != nil {
			t.Error(err)
			return
		}
		var focus struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		json.Unmarshal(req, &focus)
		if focus.Method != "Emulation.setFocusEmulationEnabled" || focus.ID != 1 {
			t.Errorf("unexpected first request: %s", req)
		}
		ack, _ := json.Marshal(map[string]any{"id": 1, "result": map[string]any{}})
		writeServerFrame(conn, 0x1, ack)

		req, err = readClientFrame(rw.Reader)
		if err != nil {
			t.Error(err)
			return
		}
		var got struct {
			ID     int    `json:"id"`
			Method string `json:"method"`
		}
		json.Unmarshal(req, &got)
		if got.Method != "Page.captureScreenshot" || got.ID != 2 {
			t.Errorf("unexpected request: %s", req)
		}
		writeServerFrame(conn, 0x1, []byte(`{"method":"Page.frameNavigated","params":{}}`))
		writeServerFrame(conn, 0x9, []byte("hi"))
		reply, _ := json.Marshal(map[string]any{"id": 2, "result": map[string]string{"data": pngB64}})
		writeServerFrame(conn, 0x1, reply)
		// Like a real browser: keep the socket open until the client closes it. Closing first would
		// reset the connection while the client's pong is in flight and discard the reply.
		for {
			if _, err := readClientFrame(rw.Reader); err != nil {
				return
			}
		}
	}))
}

func TestScreenshotRoundTripThroughFakeCDP(t *testing.T) {
	// A payload over 64 KiB forces the 64-bit length encoding; one a little over 126 bytes uses 16-bit.
	big := strings.Repeat("A", 70000)
	srv := fakeCDP(t, big)
	defer srv.Close()

	ws := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/page/T1"
	got, err := Screenshot(context.Background(), ws)
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if got != big {
		t.Fatalf("payload mismatch: got %d bytes, want %d", len(got), len(big))
	}
}

func TestScreenshotRefusesNonLoopback(t *testing.T) {
	if _, err := Screenshot(context.Background(), "ws://10.0.0.9:9222/devtools/page/X"); err == nil {
		t.Fatal("non-loopback screenshot was attempted")
	}
}

func TestWSAcceptMatchesRFC6455Example(t *testing.T) {
	// The example key and accept value from RFC 6455 section 1.3.
	if got := wsAccept("dGhlIHNhbXBsZSBub25jZQ=="); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("accept = %q", got)
	}
}
