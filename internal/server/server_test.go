package server

import (
	"context"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/ui"
)

func TestHealthz(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		want   int
	}{
		{name: "healthy", method: http.MethodGet, path: "/healthz", want: http.StatusOK},
		{name: "wrong method", method: http.MethodPost, path: "/healthz", want: http.StatusMethodNotAllowed},
		{name: "unknown path", method: http.MethodGet, path: "/nope", want: http.StatusNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			NewHandler(Options{}).ServeHTTP(rec, httptest.NewRequest(tt.method, tt.path, nil))
			if rec.Code != tt.want {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
		})
	}
}

func TestServesTheUI(t *testing.T) {
	tests := []struct {
		path        string
		contentType string
		contains    string
	}{
		{path: "/", contentType: "text/html", contains: "<title>Kubescape Multi-Cluster Hub</title>"},
		{path: "/workload.html", contentType: "text/html", contains: "js/pages/workload.js"},
		{path: "/js/pages/clusters.js", contentType: "text/javascript", contains: "api/v1/clusters"},
		{path: "/css/components.css", contentType: "text/css", contains: ".badge"},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			rec := httptest.NewRecorder()
			NewHandler(Options{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tt.path, nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, tt.contentType) {
				t.Errorf("content type = %q, want %s", got, tt.contentType)
			}
			if !strings.Contains(rec.Body.String(), tt.contains) {
				t.Errorf("the body lacks %q", tt.contains)
			}
			if got := rec.Header().Get("Content-Security-Policy"); got != uiContentSecurityPolicy {
				t.Errorf("Content-Security-Policy = %q, want %q", got, uiContentSecurityPolicy)
			}
			if got := rec.Header().Get("X-Frame-Options"); got != "DENY" {
				t.Errorf("X-Frame-Options = %q, want DENY", got)
			}
		})
	}
}

// What the policy of the UI blocks: inline scripts, inline styles and event handler attributes.
var blockedByThePolicy = regexp.MustCompile(`(?i)<script(\s[^>]*)?>[^<\s]|<style|\sstyle=|\son[a-z]+=|javascript:`)

func TestTheUIKeepsToItsPolicy(t *testing.T) {
	err := fs.WalkDir(ui.Files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !(strings.HasSuffix(path, ".html") || strings.HasSuffix(path, ".js")) {
			return err
		}
		content, err := fs.ReadFile(ui.Files, path)
		if err != nil {
			return err
		}
		if found := blockedByThePolicy.Find(content); found != nil {
			t.Errorf("%s holds %q, which the Content-Security-Policy of the UI blocks", path, found)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRunServesUntilCancelled(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, listener, NewHandler(Options{})) }()

	resp, err := http.Get("http://" + listener.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || string(body) != "ok" {
		t.Errorf("got %d %q, want 200 \"ok\"", resp.StatusCode, body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("Run() = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}
