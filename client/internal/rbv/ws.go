// Package rbv holds the platform-neutral logic of the RBV control app: the CDP endpoint list, the
// tab listing and the screenshot. It has no GUI imports so it runs under `go test` on any machine.
package rbv

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// wsGUID is the fixed GUID from RFC 6455 section 1.3.
const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

// maxFrame caps one websocket frame. A full-page PNG from Chrome is far below this.
const maxFrame = 64 << 20

// wsConn is a minimal RFC 6455 client: text frames out (masked, as the spec requires), messages in.
// It exists only because the standard library has no websocket client and the lab avoids new modules.
type wsConn struct {
	conn net.Conn
	r    *bufio.Reader
}

// wsAccept is the Sec-WebSocket-Accept value the server must return for a given client key.
func wsAccept(key string) string {
	sum := sha1.Sum([]byte(key + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// dialWS opens a ws:// connection and completes the HTTP upgrade. Only ws:// is accepted: CDP
// endpoints on this machine are loopback and plain.
func dialWS(ctx context.Context, raw string) (*wsConn, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "ws" {
		return nil, fmt.Errorf("unsupported websocket scheme %q", u.Scheme)
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":80"
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(10 * time.Second)
	if dl, ok := ctx.Deadline(); ok {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	raw16 := make([]byte, 16)
	if _, err := rand.Read(raw16); err != nil {
		conn.Close()
		return nil, err
	}
	key := base64.StdEncoding.EncodeToString(raw16)
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n", u.RequestURI(), u.Host, key)
	if _, err := io.WriteString(conn, req); err != nil {
		conn.Close()
		return nil, err
	}
	r := bufio.NewReader(conn)
	resp, err := http.ReadResponse(r, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		conn.Close()
		return nil, fmt.Errorf("websocket upgrade refused: HTTP %d", resp.StatusCode)
	}
	if resp.Header.Get("Sec-WebSocket-Accept") != wsAccept(key) {
		conn.Close()
		return nil, errors.New("websocket upgrade: bad Sec-WebSocket-Accept")
	}
	return &wsConn{conn: conn, r: r}, nil
}

// writeFrame sends one masked frame with the given opcode.
func (c *wsConn) writeFrame(op byte, payload []byte) error {
	n := len(payload)
	hdr := []byte{0x80 | op}
	switch {
	case n < 126:
		hdr = append(hdr, 0x80|byte(n))
	case n <= 0xFFFF:
		hdr = append(hdr, 0x80|126)
		hdr = binary.BigEndian.AppendUint16(hdr, uint16(n))
	default:
		hdr = append(hdr, 0x80|127)
		hdr = binary.BigEndian.AppendUint64(hdr, uint64(n))
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	hdr = append(hdr, mask...)
	out := make([]byte, 0, len(hdr)+n)
	out = append(out, hdr...)
	for i, b := range payload {
		out = append(out, b^mask[i%4])
	}
	_, err := c.conn.Write(out)
	return err
}

// readFrame reads one frame. Server frames are unmasked; a masked frame is still decoded correctly.
func (c *wsConn) readFrame() (op byte, fin bool, payload []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(c.r, h[:]); err != nil {
		return 0, false, nil, err
	}
	fin = h[0]&0x80 != 0
	op = h[0] & 0x0F
	masked := h[1]&0x80 != 0
	n := uint64(h[1] & 0x7F)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(c.r, b[:]); err != nil {
			return 0, false, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(c.r, b[:]); err != nil {
			return 0, false, nil, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	if n > maxFrame {
		return 0, false, nil, fmt.Errorf("websocket frame too large: %d bytes", n)
	}
	var mk [4]byte
	if masked {
		if _, err = io.ReadFull(c.r, mk[:]); err != nil {
			return 0, false, nil, err
		}
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(c.r, payload); err != nil {
		return 0, false, nil, err
	}
	if masked {
		for i := range payload {
			payload[i] ^= mk[i%4]
		}
	}
	return op, fin, payload, nil
}

// readMessage returns the next complete data message, answering pings and skipping pongs.
func (c *wsConn) readMessage() ([]byte, error) {
	var msg []byte
	for {
		op, fin, p, err := c.readFrame()
		if err != nil {
			return nil, err
		}
		switch op {
		case 0x9: // ping
			if err := c.writeFrame(0xA, p); err != nil {
				return nil, err
			}
			continue
		case 0xA: // pong
			continue
		case 0x8: // close
			return nil, errors.New("websocket closed by the browser")
		}
		msg = append(msg, p...)
		if fin {
			return msg, nil
		}
	}
}

// close sends a close frame and shuts the socket.
func (c *wsConn) close() {
	_ = c.writeFrame(0x8, nil)
	_ = c.conn.Close()
}
