package ui

import (
	"io/fs"
	"regexp"
	"testing"
)

// The hub may be published under a path prefix, where a URL that starts at the
// root of the host misses the hub.
func TestURLsAreRelative(t *testing.T) {
	rootURL := regexp.MustCompile(`(href|src)="/[^"]*"|\b(api|request|send|fetch)\(("[A-Z]+", )?"/[^"]*"`)
	files := 0
	err := fs.WalkDir(Files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files++
		content, err := fs.ReadFile(Files, path)
		if err != nil {
			return err
		}
		for _, match := range rootURL.FindAll(content, -1) {
			t.Errorf("%s: %s starts at the root of the host", path, match)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 5 {
		t.Errorf("found %d UI files, want index.html, the style sheet and the scripts", files)
	}
}
