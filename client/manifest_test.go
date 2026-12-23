package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The build writes the manifest's identity from brand.json's instanceID, and changes nothing else.
func TestManifestIdentityFollowsBrand(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not on PATH")
	}
	src := filepath.Join("build", "windows", "wails.exe.manifest")
	committed, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	own := regexp.MustCompile(`<assemblyIdentity\b[^>]*?\sname="([^"]*)"`)
	def := own.FindStringSubmatch(string(committed))[1]
	gen := func(brand string) (string, error) {
		dir := t.TempDir()
		b, out := filepath.Join(dir, "brand.json"), filepath.Join(dir, "out.manifest")
		_ = os.WriteFile(b, []byte(brand), 0o600)
		if msg, err := exec.Command(node, "scripts/manifest.js", b, src, out).CombinedOutput(); err != nil {
			t.Log(string(msg))
			return "", err
		}
		got, err := os.ReadFile(out)
		return string(got), err
	}
	got, err := gen(`{"instanceID":"org.example.my-rbv"}`)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.Replace(string(committed), `name="`+def+`"`, `name="org.example.my-rbv"`, 1); got != want {
		t.Fatalf("manifest:\n%s", got)
	}
	if got, err = gen(`{}`); err != nil || got != string(committed) {
		t.Fatalf("no instanceID keeps the committed manifest: %v", err)
	}
	if _, err = gen(`{"instanceID":"a\"/><x"}`); err == nil {
		t.Fatal("an identity that would break the XML must be refused")
	}
}
