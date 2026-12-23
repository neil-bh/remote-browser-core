package rbv

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func latestJSON(app, ver, url, sum string, size int) []byte {
	return []byte(fmt.Sprintf(`{"app":%q,"version":%q,"url":%q,"sha256":%q,"size":%d,"notes_title":"t"}`, app, ver, url, sum, size))
}

const prefix = "https://example.com/releases/download/"

const okURL = prefix + "rbv-control-v1.4.0/RBVControl-1.4.0.exe"

func TestParseLatest(t *testing.T) {
	sum := strings.Repeat("ab", 32)
	if l, err := ParseLatest(latestJSON("rbv-control", "1.4.0", okURL, sum, 13<<20), prefix); err != nil || l.Version != "1.4.0" {
		t.Fatal(l, err)
	}
	bad := [][]byte{
		[]byte("not json"),
		latestJSON("tunnel-control", "1.4.0", okURL, sum, 13<<20),
		latestJSON("rbv-control", "1.4.0-beta", okURL, sum, 13<<20),
		latestJSON("rbv-control", "1.4.0.1", okURL, sum, 13<<20),
		latestJSON("rbv-control", "1.4.0", okURL, "abc", 13<<20),
		latestJSON("rbv-control", "1.4.0", okURL, sum, 10),
		latestJSON("rbv-control", "1.4.0", okURL, sum, 900<<20),
		latestJSON("rbv-control", "1.4.0", "https://evil.example/RBVControl.exe", sum, 13<<20),
		latestJSON("rbv-control", "1.4.0", "http://example.com/releases/download/x/y.exe", sum, 13<<20),
		latestJSON("rbv-control", "1.4.0", prefix+"../../other/x.exe", sum, 13<<20),
		latestJSON("rbv-control", "1.4.0", okURL+"?x=1", sum, 13<<20),
	}
	if _, err := ParseLatest(latestJSON("rbv-control", "1.4.0", okURL, sum, 13<<20), ""); err == nil {
		t.Error("accepted a download with no asset prefix set")
	}
	for _, b := range bad {
		if _, err := ParseLatest(b, prefix); err == nil {
			t.Errorf("accepted %s", b)
		}
	}
}

// Download: the bytes are checked against size and SHA-256 before anything uses them; a mismatch leaves no file.
func TestDownloadVerified(t *testing.T) {
	body := []byte(strings.Repeat("x", 1<<20+5))
	sum := sha256.Sum256(body)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/file", http.StatusFound)
			return
		}
		if r.URL.Path == "/plain" {
			http.Redirect(w, r, "http://"+r.Host+"/file", http.StatusFound)
			return
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	testTransport = srv.Client().Transport
	defer func() { testTransport = nil }()
	dst := filepath.Join(t.TempDir(), "new.exe")
	l := Latest{URL: srv.URL + "/redirect", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(body))}
	if err := DownloadVerified(context.Background(), l, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); len(b) != len(body) {
		t.Fatal("not saved")
	}
	for name, bad := range map[string]Latest{
		"sha":   {URL: srv.URL + "/file", SHA256: strings.Repeat("0", 64), Size: l.Size},
		"size":  {URL: srv.URL + "/file", SHA256: l.SHA256, Size: l.Size - 1},
		"plain": {URL: srv.URL + "/plain", SHA256: l.SHA256, Size: l.Size},
	} {
		if err := DownloadVerified(context.Background(), bad, dst); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if _, err := os.Stat(dst); err == nil {
			t.Errorf("%s: file left behind", name)
		}
	}
}

func TestFetchLatestNothingPublished(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	testTransport = srv.Client().Transport
	defer func() { testTransport = nil }()
	if _, err := FetchLatest(context.Background(), srv.URL+"/latest.json", prefix); !IsNothingPublished(err) {
		t.Fatal(err)
	}
}
