package rbv

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// targets-live-scrubbed.json is a real /json/list from the RBV debug browser with every value
// replaced (titles, URLs, ids), so the shape and the types are real and no browsing data is committed.
func TestParseLiveTargetsKeepsOnlyThePage(t *testing.T) {
	data, err := os.ReadFile("testdata/targets-live-scrubbed.json")
	if err != nil {
		t.Fatal(err)
	}
	tabs, err := ParseTargets(data)
	if err != nil {
		t.Fatalf("ParseTargets: %v", err)
	}
	if len(tabs) != 1 {
		t.Fatalf("live list has one page; background_page and service_worker must be dropped, got %d: %+v", len(tabs), tabs)
	}
	if !strings.HasPrefix(tabs[0].WSURL, "ws://127.0.0.1:9222/devtools/page/") {
		t.Errorf("websocket URL not kept: %q", tabs[0].WSURL)
	}
}

// targets-synthetic-mixed.json is hand-written in the CDP shape (not captured): it checks order and filtering.
func TestParseTargetsOrderAndFilterSynthetic(t *testing.T) {
	data, err := os.ReadFile("testdata/targets-synthetic-mixed.json")
	if err != nil {
		t.Fatal(err)
	}
	tabs, err := ParseTargets(data)
	if err != nil {
		t.Fatalf("ParseTargets: %v", err)
	}
	if len(tabs) != 2 || tabs[0].Title != "Example Design" || tabs[1].Title != "Home Assistant" {
		t.Fatalf("order or filtering wrong: %+v", tabs)
	}
}

func TestParseTargetsRejectsNonJSON(t *testing.T) {
	if _, err := ParseTargets([]byte("<html>Verify you are human</html>")); err == nil {
		t.Fatal("expected an error for a non-JSON body")
	}
}

func TestCheckEndpointReadsBrowserName(t *testing.T) {
	version, err := os.ReadFile("testdata/version-live-scrubbed.json")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			http.NotFound(w, r)
			return
		}
		w.Write(version)
	}))
	defer srv.Close()

	st := CheckEndpoint(context.Background(), Endpoint{Name: "RBV Browser", URL: srv.URL})
	if !st.Reachable || !strings.HasPrefix(st.Browser, "Edg/") || st.Error != "" {
		t.Fatalf("unexpected status: %+v", st)
	}
}

func TestCheckEndpointNothingListening(t *testing.T) {
	// Grab a free loopback port, then close it so nothing listens there.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + l.Addr().String()
	l.Close()

	st := CheckEndpoint(context.Background(), Endpoint{Name: "closed", URL: url})
	if st.Reachable {
		t.Fatalf("closed port reported reachable: %+v", st)
	}
	if st.Error == "" {
		t.Fatal("expected a short error for a closed port")
	}
}

func TestValidateEndpointURL(t *testing.T) {
	cases := map[string]bool{
		"http://127.0.0.1:9222":   true,
		"http://localhost:9222":   true,
		"http://[::1]:9222":       true,
		"http://192.0.2.20:922":   false, // not loopback
		"http://example.com:9222": false,
		"https://127.0.0.1:9222":  false, // CDP is plain HTTP here
		"http://127.0.0.1":        false, // no explicit port
		"ftp://127.0.0.1:9222":    false,
	}
	for raw, want := range cases {
		err := ValidateEndpointURL(raw)
		if (err == nil) != want {
			t.Errorf("ValidateEndpointURL(%q) err=%v, want ok=%v", raw, err, want)
		}
	}
}

func TestValidateLoopbackWS(t *testing.T) {
	if err := ValidateLoopbackWS("ws://127.0.0.1:9222/devtools/page/X"); err != nil {
		t.Errorf("loopback websocket refused: %v", err)
	}
	if err := ValidateLoopbackWS("ws://10.0.0.5:9222/devtools/page/X"); err == nil {
		t.Error("non-loopback websocket accepted")
	}
	if err := ValidateLoopbackWS("wss://127.0.0.1:9222/x"); err == nil || !strings.Contains(err.Error(), "ws://") {
		t.Errorf("wss scheme should be refused, got %v", err)
	}
}
