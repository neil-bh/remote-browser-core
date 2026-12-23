//go:build live

package rbv

import (
	"context"
	"os"
	"testing"
	"time"
)

// TestLiveEndpoint talks to a real browser's CDP endpoint. Run it only when the user's RBV browser is
// up: go test -tags live -run TestLiveEndpoint ./internal/rbv . It prints counts and the browser name
// only. It never prints tab titles or URLs and never takes a screenshot.
func TestLiveEndpoint(t *testing.T) {
	url := os.Getenv("RBV_CDP_URL")
	if url == "" {
		url = "http://127.0.0.1:9222"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := CheckEndpoint(ctx, Endpoint{Name: "live", URL: url})
	if !st.Reachable {
		t.Fatalf("endpoint not reachable: %s", st.Error)
	}
	tabs, err := ListTabs(ctx, url)
	if err != nil {
		t.Fatalf("ListTabs: %v", err)
	}
	t.Logf("browser=%s pages=%d", st.Browser, len(tabs))
}
