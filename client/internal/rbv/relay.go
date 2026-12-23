package rbv

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Relay sits between the tunnel and the RBV Browser: ssh forwards the server's port to the relay, not straight to the
// browser. It does three jobs:
//
//  1. Permission. Nothing reaches the browser unless the Gate allows it. Refused requests get a 403 that says why
//     ("ask", "denied", "off"), which rbv on the server turns into a plain message for the agent. The one exception is
//     GET /json/version (the browser's name only), so the server can still tell "browser closed" from "tunnel down".
//  2. A control channel. Requests under /rbv-control/ never reach the browser: the Gate answers them. rbv uses this
//     to say what it is about to do ("take a screenshot") and to wait for the user's answer.
//  3. A traffic meter: bytes each way and open connections, for the activity display.
//
// It is plain TCP once a connection is allowed, so CDP, its websockets and the Host header pass through untouched.
// It listens on 127.0.0.1 only, on a free port.
type Relay struct {
	ln     net.Listener
	target string
	gate   Gate

	toBrowser atomic.Int64 // server → browser (the agent's commands)
	toServer  atomic.Int64 // browser → server (answers, screenshots)
	lastSent  atomic.Int64 // unix nanoseconds of the last bytes the server sent to the browser
	open      atomic.Int64
	total     atomic.Int64

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	done  chan struct{}
}

// Gate decides who may use the browser. A nil Gate allows everything (the relay is then just a meter).
type Gate interface {
	Allowed() bool                                // may a connection pass straight through to the browser now?
	Control(path string, q url.Values) (int, any) // answer an /rbv-control/ request (status, JSON body)
	Refused(path string) string                   // a request was refused: return the access word; may ask the user
	EnsureBrowser(ctx context.Context) bool       // the browser is not answering: start it if allowed; true once it is up
}

// Traffic is one sample: bytes since the previous sample, plus the running state.
type Traffic struct {
	ToBrowser  int64   `json:"toBrowser"`  // bytes/s, server → browser
	ToServer   int64   `json:"toServer"`   // bytes/s, browser → server
	Open       int64   `json:"open"`       // connections open now
	Total      int64   `json:"total"`      // connections since the app started
	SumBrowser int64   `json:"sumBrowser"` // bytes, all time
	SumServer  int64   `json:"sumServer"`
	Secs       float64 `json:"secs"` // sample length
}

// NewRelay listens on 127.0.0.1:<free port> and forwards allowed connections to 127.0.0.1:targetPort.
func NewRelay(targetPort int) (*Relay, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	r := &Relay{ln: ln, target: "127.0.0.1:" + strconv.Itoa(targetPort), conns: map[net.Conn]struct{}{}, done: make(chan struct{})}
	go r.serve()
	return r, nil
}

// Port is where ssh should forward to.
func (r *Relay) Port() int { return r.ln.Addr().(*net.TCPAddr).Port }

// SetTarget changes the browser port for new connections.
func (r *Relay) SetTarget(port int) {
	r.mu.Lock()
	r.target = "127.0.0.1:" + strconv.Itoa(port)
	r.mu.Unlock()
}

// SetGate installs the permission check (nil = allow everything).
func (r *Relay) SetGate(g Gate) {
	r.mu.Lock()
	r.gate = g
	r.mu.Unlock()
}

func (r *Relay) serve() {
	for {
		c, err := r.ln.Accept()
		if err != nil {
			select {
			case <-r.done:
				return
			default:
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		go r.handle(c)
	}
}

func (r *Relay) track(c net.Conn, add bool) {
	r.mu.Lock()
	if add {
		r.conns[c] = struct{}{}
	} else {
		delete(r.conns, c)
	}
	r.mu.Unlock()
}

// readHead reads one HTTP request head (up to the blank line). CDP clients always speak first: a GET for /json/...
// or a websocket upgrade.
func readHead(br *bufio.Reader) ([]byte, string, string, error) {
	var head []byte
	for len(head) < 32<<10 {
		line, err := br.ReadSlice('\n')
		head = append(head, line...)
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return head, "", "", err
		}
		if len(line) <= 2 && strings.TrimSpace(string(line)) == "" && len(head) > 2 {
			first := strings.SplitN(string(head), "\r\n", 2)[0]
			f := strings.Fields(first)
			if len(f) < 2 {
				return head, "", "", errors.New("not an HTTP request")
			}
			return head, f[0], f[1], nil
		}
	}
	return head, "", "", errors.New("request head too large")
}

func writeJSON(c net.Conn, status int, body any, access string) {
	b, _ := json.Marshal(body)
	fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nX-RBV-Control: %s\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), len(b), access, b)
}

func (r *Relay) handle(in net.Conn) {
	r.mu.Lock()
	target, gate := r.target, r.gate
	r.mu.Unlock()

	_ = in.SetReadDeadline(time.Now().Add(15 * time.Second))
	br := bufio.NewReaderSize(in, 16<<10)
	head, method, target0, err := readHead(br)
	_ = in.SetReadDeadline(time.Time{})
	if err != nil {
		in.Close()
		return
	}
	u, _ := url.Parse(target0)
	path := ""
	if u != nil {
		path = u.Path
	}

	if gate != nil && strings.HasPrefix(path, "/rbv-control/") {
		status, body := gate.Control(path, u.Query())
		access := ""
		if m, ok := body.(map[string]any); ok {
			access, _ = m["access"].(string)
		}
		writeJSON(in, status, body, access)
		in.Close()
		return
	}
	if gate != nil && !gate.Allowed() {
		if method == "GET" && strings.TrimSuffix(path, "/") == "/json/version" {
			r.versionOnly(in, target)
			return
		}
		access := gate.Refused(path)
		writeJSON(in, http.StatusForbidden, map[string]any{"app": "RBV Control", "access": access, "message": RefusalText(access)}, access)
		in.Close()
		return
	}

	out, err := net.DialTimeout("tcp", target, 3*time.Second)
	if err != nil && gate != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		if gate.EnsureBrowser(ctx) {
			out, err = net.DialTimeout("tcp", target, 3*time.Second)
		}
		cancel()
	}
	if err != nil {
		in.Close() // the browser is closed: the server sees the connection drop, exactly as without the relay
		return
	}
	r.open.Add(1)
	r.total.Add(1)
	r.track(in, true)
	r.track(out, true)
	n, werr := out.Write(head)
	r.toBrowser.Add(int64(n))
	r.lastSent.Store(time.Now().UnixNano())
	if werr == nil {
		var wg sync.WaitGroup
		wg.Add(2)
		pump := func(dst net.Conn, src io.Reader, cnt *atomic.Int64) {
			defer wg.Done()
			io.Copy(countingWriter{dst, cnt, r, cnt == &r.toBrowser}, src)
			// half-close so the other side sees EOF; then let the other pump finish
			if tc, ok := dst.(*net.TCPConn); ok {
				tc.CloseWrite()
			} else {
				dst.Close()
			}
		}
		go pump(out, br, &r.toBrowser) // br: whatever the client sent after the head is already buffered there
		go pump(in, out, &r.toServer)
		wg.Wait()
	}
	in.Close()
	out.Close()
	r.track(in, false)
	r.track(out, false)
	r.open.Add(-1)
}

// versionOnly answers GET /json/version for a client that has no access yet: the browser's name and nothing else,
// so the server can still tell "browser closed" from "tunnel down". Asked fresh from the browser, then closed.
func (r *Relay) versionOnly(in net.Conn, target string) {
	defer in.Close()
	cl := http.Client{Timeout: 3 * time.Second}
	res, err := cl.Get("http://" + target + "/json/version")
	if err != nil {
		msg := "the RBV Browser is not running"
		fmt.Fprintf(in, "HTTP/1.1 503 Service Unavailable\r\nContent-Type: text/plain\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s", len(msg), msg)
		return
	}
	defer res.Body.Close()
	var v map[string]any
	if json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&v) != nil {
		v = map[string]any{}
	}
	delete(v, "webSocketDebuggerUrl") // useless without access; no need to hand it out
	writeJSON(in, http.StatusOK, v, "version-only")
}

// RefusalText is what rbv shows the agent for each refusal.
func RefusalText(access string) string {
	switch access {
	case "off":
		return "Browser access is switched off in RBV Control on the laptop."
	case "denied":
		return "The user declined browser access in RBV Control."
	default:
		return "RBV Control is asking the user to allow browser access."
	}
}

type countingWriter struct {
	w      io.Writer
	n      *atomic.Int64
	r      *Relay
	fromIn bool // the server → browser direction: stamps lastSent
}

func (c countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n.Add(int64(n))
	if c.fromIn && n > 0 {
		c.r.lastSent.Store(time.Now().UnixNano())
	}
	return n, err
}

// LastSent is when the server last sent anything to the browser through the relay (zero if never). The app uses it to
// tell what the agent did in the browser from what the user did.
func (r *Relay) LastSent() time.Time {
	if n := r.lastSent.Load(); n != 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// Sampler turns the running counters into per-second samples.
type Sampler struct {
	r            *Relay
	lastB, lastD int64
	lastAt       time.Time
}

func (r *Relay) Sampler() *Sampler { return &Sampler{r: r, lastAt: time.Now()} }

func (s *Sampler) Sample() Traffic {
	now := time.Now()
	b, d := s.r.toBrowser.Load(), s.r.toServer.Load()
	secs := now.Sub(s.lastAt).Seconds()
	if secs <= 0 {
		secs = 1
	}
	t := Traffic{
		ToBrowser: int64(float64(b-s.lastB) / secs), ToServer: int64(float64(d-s.lastD) / secs),
		Open: s.r.open.Load(), Total: s.r.total.Load(), SumBrowser: b, SumServer: d, Secs: secs,
	}
	s.lastB, s.lastD, s.lastAt = b, d, now
	return t
}

// CutAll ends every open connection (access revoked, or "Stop the agent now"). The relay keeps listening.
func (r *Relay) CutAll() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for c := range r.conns {
		c.Close()
		n++
	}
	return n / 2 // each relayed connection is tracked as its two sides
}

// Close stops listening and cuts every open connection.
func (r *Relay) Close() {
	select {
	case <-r.done:
		return
	default:
	}
	close(r.done)
	r.ln.Close()
	r.CutAll()
}
