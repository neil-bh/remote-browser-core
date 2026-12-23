package rbv

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestReportNeedsHTTPS(t *testing.T) {
	for _, in := range []string{"", "http://example.com/r", "https://u:p@example.com/r", "file:///c:/x"} {
		if ReportInstalled(context.Background(), in, nil, "1.0.0", "x") == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

func TestPostReport(t *testing.T) {
	var got map[string]any
	var hdr string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Get("X-Test")
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	h := map[string]string{"X-Test": "1"}
	if err := postReport(context.Background(), &http.Client{}, srv.URL, h, "1.3.0", `C:\x\RBVControl.exe`); err != nil {
		t.Fatal(err)
	}
	if hdr != "1" || got["app"] != "rbv" || got["version"] != "1.3.0" || got["path"] != `C:\x\RBVControl.exe` || got["installed"] != true {
		t.Fatalf("%s %v", hdr, got)
	}
	if err := postReport(context.Background(), &http.Client{}, srv.URL, h, "dev", "x"); err == nil {
		t.Fatal("dev build reported")
	}
	deny := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte(`{"ok":false,"error":"owner only"}`))
	}))
	defer deny.Close()
	if err := postReport(context.Background(), &http.Client{}, deny.URL, h, "1.3.0", "x"); err == nil {
		t.Fatal("403 taken as success")
	}
}
