package main

import (
	"os"
	"path/filepath"
	"testing"
)

// serverRBV is the server half's rbv: in RBV_SERVER_DIR, else ../server. A test that needs it is skipped without it.
func serverRBV(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("RBV_SERVER_DIR")
	if dir == "" {
		dir = "../server"
	}
	bin, err := filepath.Abs(filepath.Join(dir, "bin", "rbv"))
	if err == nil {
		_, err = os.Stat(bin)
	}
	if err != nil {
		t.Skipf("no server half at %s: set RBV_SERVER_DIR to its server/ directory", dir)
	}
	return bin
}
