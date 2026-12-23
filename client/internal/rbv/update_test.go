package rbv

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"0.11.0", "0.10.0", true}, {"0.10.0", "0.10.0", false}, {"0.9.9", "0.10.0", false}, {"1.0.0", "0.99.9", true}, {"0.11.0", "dev", true}, {"dev", "0.1.0", false}, {"v0.10.1", "0.10.0", true}} {
		if got := NewerVersion(c.a, c.b); got != c.want {
			t.Errorf("NewerVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestParseReleaseAndVerify(t *testing.T) {
	body := []byte("pretend exe")
	sum := sha256.Sum256(body)
	out := "some banner\n" + `{"version":"0.11.0","sha256":"` + hex.EncodeToString(sum[:]) + `","size":11,"builtAt":"2026-11-14T16:00:00Z"}` + "\n"
	r, err := ParseRelease(out)
	if err != nil || r.Version != "0.11.0" || r.Size != 11 {
		t.Fatalf("%+v %v", r, err)
	}
	p := filepath.Join(t.TempDir(), "x.exe")
	_ = os.WriteFile(p, body, 0o600)
	if err := VerifyFile(p, r); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(p, []byte("pretend exf"), 0o600)
	if err := VerifyFile(p, r); err == nil {
		t.Fatal("a changed file must be refused")
	}
	if _, err := ParseRelease(`{"error":"no build"}`); err == nil {
		t.Fatal("no build must be an error")
	}
}
