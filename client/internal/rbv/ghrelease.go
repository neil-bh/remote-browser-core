package rbv

// Updates from a published release manifest, for builds that name one (build/brand.json): the app reads latest.json,
// downloads exactly the URL it names (which must start with the build's asset prefix) and checks size and SHA-256
// before anything is swapped in. The server over SSH stays the fallback, and is the only source without a manifest.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const maxExeSize = 200 << 20

// testTransport lets tests trust their own TLS server; nil (the default transport) in the app.
var testTransport http.RoundTripper

var (
	hex64       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	dottedNums  = regexp.MustCompile(`^\d{1,4}\.\d{1,4}\.\d{1,4}$`) // exactly three parts, as NewerVersion compares
	errNotFound = errors.New("nothing published yet")
)

// Latest is the release manifest, latest.json.
type Latest struct {
	App     string `json:"app"`
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	Title   string `json:"notes_title"`
}

// ParseLatest checks latest.json the way the contract asks; anything off is "cannot check", never "up to date".
func ParseLatest(data []byte, assetPrefix string) (Latest, error) {
	var l Latest
	if err := json.Unmarshal(data, &l); err != nil {
		return l, errors.New("the release's latest.json was not understood")
	}
	l.SHA256 = strings.ToLower(l.SHA256)
	switch {
	case l.App != "rbv-control":
		return l, fmt.Errorf("the release's latest.json is for %q", l.App)
	case !dottedNums.MatchString(l.Version):
		return l, fmt.Errorf("the release's latest.json has version %q", l.Version)
	case !hex64.MatchString(l.SHA256):
		return l, errors.New("the release's latest.json has no proper SHA-256")
	case l.Size < 1<<20 || l.Size > maxExeSize:
		return l, fmt.Errorf("the release's latest.json gives an unlikely size (%d)", l.Size)
	case assetPrefix == "" || !strings.HasPrefix(l.URL, assetPrefix) || strings.ContainsAny(l.URL[len(assetPrefix):], "?#\\") ||
		strings.Contains(l.URL, ".."):
		return l, errors.New("the release's latest.json points somewhere other than the release downloads")
	}
	return l, nil
}

// AsRelease is the same build in the server's terms, for VerifyFile and the update state.
func (l Latest) AsRelease() Release {
	return Release{Version: l.Version, SHA256: l.SHA256, Size: l.Size}
}

// httpsOnly follows redirects (a release host may send the download to its storage host) but only to https, and not forever.
func httpsOnly(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout, Transport: testTransport, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return errors.New("refused a redirect away from https")
		}
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return nil
	}}
}

// FetchLatest reads latest.json (3 s). errNotFound when nothing is published yet.
func FetchLatest(ctx context.Context, url, assetPrefix string) (Latest, error) {
	if url == "" || assetPrefix == "" { // no published releases for this build
		return Latest{}, errNotFound
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Latest{}, err
	}
	resp, err := httpsOnly(3 * time.Second).Do(req)
	if err != nil {
		return Latest{}, fmt.Errorf("the release page could not be reached: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return Latest{}, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return Latest{}, fmt.Errorf("the release host answered %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return Latest{}, err
	}
	return ParseLatest(b, assetPrefix)
}

// DownloadVerified saves l.URL to dst, at most l.Size bytes, and checks size and SHA-256. On any failure dst is gone.
func DownloadVerified(ctx context.Context, l Latest, dst string) (err error) {
	defer func() {
		if err != nil {
			_ = os.Remove(dst)
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.URL, nil)
	if err != nil {
		return err
	}
	resp, err := httpsOnly(5 * time.Minute).Do(req)
	if err != nil {
		return fmt.Errorf("download of the release failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("the release host answered %d for the download", resp.StatusCode)
	}
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
	if err != nil {
		return err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(resp.Body, l.Size+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n != l.Size {
		return fmt.Errorf("the download is %d bytes, not the %d published", n, l.Size)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != l.SHA256 {
		return errors.New("the download's SHA-256 does not match the published one: not installed")
	}
	return nil
}

// IsNothingPublished says the error means there is no published release (so the server is asked instead).
func IsNothingPublished(err error) bool { return errors.Is(err, errNotFound) }
