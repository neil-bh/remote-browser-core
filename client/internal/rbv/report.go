package rbv

// An optional "this version is installed" report, for whoever builds the app with a report URL (build/brand.json).
// Core builds have none, and nothing is sent.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"time"
)

var plainVersion = regexp.MustCompile(`^\d{1,4}(\.\d{1,4}){0,3}$`)

// ReportInstalled tells target this copy is installed. Only https is used. A development build ("dev") is not reported.
func ReportInstalled(ctx context.Context, target string, headers map[string]string, version, path string) error {
	u, err := url.Parse(target)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return fmt.Errorf("the report URL %q is not a plain https address", target)
	}
	return postReport(ctx, &http.Client{}, target, headers, version, path)
}

func postReport(ctx context.Context, c *http.Client, target string, headers map[string]string, version, path string) error {
	if !plainVersion.MatchString(version) {
		return fmt.Errorf("version %q is not a release", version)
	}
	body, _ := json.Marshal(map[string]any{"app": "rbv", "version": version, "path": path, "installed": true})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for n, v := range headers {
		req.Header.Set(n, v)
	}
	c.Timeout = 15 * time.Second
	// A redirect is not followed: the report goes to the configured host only.
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var out struct {
		OK    *bool  `json:"ok"`
		Error string `json:"error"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode < 200 || resp.StatusCode > 299 || (out.OK != nil && !*out.OK) {
		return fmt.Errorf("the report was answered %d %s", resp.StatusCode, out.Error)
	}
	return nil
}
