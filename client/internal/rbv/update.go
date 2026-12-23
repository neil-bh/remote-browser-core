package rbv

// Updates come from the server, over the same SSH login the app already uses: `rbv client info` says which RBV Control
// build is there, `rbv client get` sends it. A copy that never passed through a browser carries no "downloaded from the
// internet" mark, so Windows does not warn about it, and it replaces the installed copy in place, at the same path, so
// Windows keeps treating it as the same app (taskbar and notification-area choices included).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Release is the build on the server, as `rbv client info` reports it.
type Release struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	BuiltAt string `json:"builtAt"`
}

// ParseRelease reads `rbv client info` output (its last JSON line).
func ParseRelease(out string) (Release, error) {
	var r Release
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err := json.Unmarshal([]byte(strings.TrimSpace(lines[len(lines)-1])), &r); err != nil {
		return r, fmt.Errorf("the server's answer was not understood: %s", firstLine(out))
	}
	if r.Version == "" || len(r.SHA256) != 64 || r.Size <= 0 {
		return r, errors.New("the server has no RBV Control build to offer")
	}
	return r, nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// NewerVersion reports whether version a is newer than b (dotted numbers; anything unreadable counts as 0, so a "dev"
// build is older than every release).
func NewerVersion(a, b string) bool {
	pa, pb := versionParts(a), versionParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	return false
}

func versionParts(v string) [3]int {
	var out [3]int
	for i, p := range strings.SplitN(strings.TrimPrefix(strings.TrimSpace(v), "v"), ".", 3) {
		n, _ := strconv.Atoi(strings.TrimFunc(p, func(r rune) bool { return r < '0' || r > '9' }))
		out[i] = n
	}
	return out
}

// RunRemoteToFile runs a command on the server over ssh and writes its output (bytes, not text) to dst.
func RunRemoteToFile(ctx context.Context, cfg ConnSettings, sshPath, remote, dst string, prepare func(*exec.Cmd)) error {
	if err := ValidateConnSettings(cfg); err != nil {
		return err
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, sshPath, RemoteArgs(cfg, remote)...)
	cmd.WaitDelay = 2 * time.Second
	if prepare != nil {
		prepare(cmd)
	}
	var errOut strings.Builder
	cmd.Stdout, cmd.Stderr = f, &errOut
	runErr := cmd.Run()
	if cerr := f.Close(); runErr == nil {
		runErr = cerr
	}
	if runErr != nil {
		return fmt.Errorf("fetching from the server failed: %v %s", runErr, firstLine(errOut.String()))
	}
	return nil
}

// VerifyFile checks a fetched file against the release: the same size and SHA-256, or it is refused.
func VerifyFile(path string, r Release) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	if n != r.Size {
		return fmt.Errorf("the download is %d bytes, the server said %d", n, r.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, r.SHA256) {
		return errors.New("the download does not match the server's checksum")
	}
	return nil
}
