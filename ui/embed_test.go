package ui

import (
	"io/fs"
	"regexp"
	"strings"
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
	if files < 6 {
		t.Errorf("found %d UI files, want the pages, the style sheets and the scripts", files)
	}
}

func pages(t *testing.T) map[string]string {
	t.Helper()
	names, err := fs.Glob(Files, "*.html")
	if err != nil {
		t.Fatal(err)
	}
	if len(names) != 7 {
		t.Fatalf("found pages %v, want one per view", names)
	}
	contents := map[string]string{}
	for _, name := range names {
		content, err := fs.ReadFile(Files, name)
		if err != nil {
			t.Fatal(err)
		}
		contents[name] = string(content)
	}
	return contents
}

// Every page repeats the same sidebar, toolbar, and token dialog as markup.
func TestPagesShareTheirFrame(t *testing.T) {
	parts := map[string]*regexp.Regexp{
		"sidebar":      regexp.MustCompile(`(?s)<aside class="sidebar">.*?</aside>`),
		"toolbar":      regexp.MustCompile(`(?s)<div class="toolbar".*?</label>\s*</div>`),
		"token dialog": regexp.MustCompile(`(?s)<div class="modal-backdrop hidden" id="modal-token".*?</form>\s*</div>\s*</div>`),
	}
	contents := pages(t)
	for part, pattern := range parts {
		want := pattern.FindString(contents["index.html"])
		if want == "" {
			t.Fatalf("index.html has no %s", part)
		}
		for name, content := range contents {
			if got := pattern.FindString(content); got != want {
				t.Errorf("the %s of %s differs from that of index.html", part, name)
			}
		}
	}
	page := regexp.MustCompile(`<body data-page="([a-z]+)">`)
	for name, content := range contents {
		match := page.FindStringSubmatch(content)
		if match == nil || !strings.Contains(content, `data-nav="`+match[1]+`"`) {
			t.Errorf("%s does not name its link of the sidebar in data-page", name)
		}
	}
}

// Pages load only files that exist, and every style sheet and script is loaded by a page.
func TestPagesLoadTheirFiles(t *testing.T) {
	reference := regexp.MustCompile(`(?:<link rel="stylesheet" href|<script src)="([^"]+)"`)
	loaded := map[string]bool{}
	for name, content := range pages(t) {
		for _, match := range reference.FindAllStringSubmatch(content, -1) {
			loaded[match[1]] = true
			if _, err := fs.Stat(Files, match[1]); err != nil {
				t.Errorf("%s loads %s, which does not exist", name, match[1])
			}
		}
	}
	err := fs.WalkDir(Files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || strings.HasSuffix(path, ".html") {
			return err
		}
		if !loaded[path] {
			t.Errorf("no page loads %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
