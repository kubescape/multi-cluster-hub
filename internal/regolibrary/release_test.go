package regolibrary_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/regolibrary"
)

const (
	frameworksFile = `[
		{"name":"NSA","description":" NSA advice ","typeTags":["compliance"],"ControlsIDs":["C-0002"],
		 "controls":[{"controlID":"C-0001","name":"x","rules":[{"name":"r"}]},{"controlID":"C-0002"}]},
		{"name":"security","typeTags":["security"],"controls":[{"controlID":"C-0001"}]}]`
	controlsFile = `[
		{"controlID":"C-0002","name":"Second","baseScore":4.0,"rules":[]},
		{"controlID":"C-0001","name":"First","baseScore":9}]`
	wantCatalogue = `{
  "version": "regolibrary/%s",
  "frameworks": [
    {
      "name": "NSA",
      "description": "NSA advice",
      "controls": [
        "C-0001",
        "C-0002"
      ]
    }
  ],
  "controls": [
    {
      "id": "C-0001",
      "name": "First",
      "severity": "Critical"
    },
    {
      "id": "C-0002",
      "name": "Second",
      "severity": "Medium"
    }
  ]
}
`
)

// releases stands in for regolibrary's releases on GitHub: latest redirects to the rolling tag v2.
type releases struct {
	*httptest.Server
	mu       sync.Mutex
	files    map[string]string // by tag/name, and the ref advertisement as "refs"
	requests int
	paths    []string
}

func sha(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func newReleases(t *testing.T) *releases {
	r := &releases{files: map[string]string{}}
	for _, tag := range []string{"v2", "v2.0.40"} {
		r.files[tag+"/frameworks"] = frameworksFile
		r.files[tag+"/controls"] = controlsFile
		r.files[tag+"/checksums.txt"] = sha(frameworksFile) + "  frameworks\n" + sha(controlsFile) + "  controls\n"
	}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.requests++
		r.paths = append(r.paths, req.URL.Path)
		if req.URL.Path == "/kubescape/regolibrary.git/info/refs" {
			refs, ok := r.files["refs"]
			if !ok || req.URL.Query().Get("service") != "git-upload-pack" {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-advertisement")
			fmt.Fprint(w, refs)
			return
		}
		if name, latest := strings.CutPrefix(req.URL.Path, "/kubescape/regolibrary/releases/latest/download/"); latest {
			http.Redirect(w, req, "/kubescape/regolibrary/releases/download/v2/"+name, http.StatusFound)
			return
		}
		file, ok := r.files[strings.TrimPrefix(req.URL.Path, "/kubescape/regolibrary/releases/download/")]
		if !ok {
			http.NotFound(w, req)
			return
		}
		fmt.Fprint(w, file)
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *releases) set(path, content string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if content == "" {
		delete(r.files, path)
	} else {
		r.files[path] = content
	}
}

func (r *releases) latest() string {
	return r.URL + "/kubescape/regolibrary/releases/latest/download"
}

func TestLoad(t *testing.T) {
	r := newReleases(t)
	for _, test := range []struct{ url, version, wantVersion, wantURL string }{
		{r.latest(), "", "v2", r.latest()},
		{r.latest() + "/", "v2.0.40", "v2.0.40", r.URL + "/kubescape/regolibrary/releases/download/v2.0.40"},
		{r.URL + "/kubescape/regolibrary/releases/download/v2.0.40", "", "v2.0.40", r.URL + "/kubescape/regolibrary/releases/download/v2.0.40"},
	} {
		got, err := regolibrary.Source{URL: test.url}.Load(t.Context(), test.version)
		if err != nil {
			t.Fatalf("Load(%s, %q): %v", test.url, test.version, err)
		}
		if got.Version != "regolibrary/"+test.wantVersion || got.URL != test.wantURL ||
			string(got.Data) != fmt.Sprintf(wantCatalogue, test.wantVersion) {
			t.Errorf("Load(%s, %q) = %s from %s:\n%s", test.url, test.version, got.Version, got.URL, got.Data)
		}
	}
}

func TestLoadWithoutChecksums(t *testing.T) {
	r := newReleases(t)
	r.set("v2/checksums.txt", "")
	if _, err := (regolibrary.Source{URL: r.latest()}).Load(t.Context(), ""); err != nil {
		t.Errorf("Load() of a release without checksums.txt: %v", err)
	}
}

func TestLoadFails(t *testing.T) {
	for name, test := range map[string]struct {
		path, content, version, want string
	}{
		"a changed file":           {"v2/controls", `[{"controlID":"C-0001","name":"Changed"}]`, "", "does not match the release's checksums.txt"},
		"a file the sums miss":     {"v2/checksums.txt", sha(controlsFile) + "  controls\n", "", "does not match the release's checksums.txt"},
		"a broken checksums file":  {"v2/checksums.txt", "not a checksum\n", "", "checksums.txt has a line"},
		"a missing file":           {"v2/controls", "", "", "controls: not found"},
		"a missing release":        {"", "", "v2.0.99", "v2.0.99/frameworks: not found"},
		"a version that is no tag": {"", "", "latest", `cannot load release "latest"`},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReleases(t)
			if test.path != "" {
				r.set(test.path, test.content)
			}
			_, err := regolibrary.Source{URL: r.latest()}.Load(t.Context(), test.version)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Load() error = %v, want one with %q", err, test.want)
			}
		})
	}
}

func TestLoadChecksConversion(t *testing.T) {
	r := newReleases(t)
	r.set("v2/checksums.txt", "")
	r.set("v2/frameworks", `[{"name":"Empty","typeTags":["compliance"]}]`)
	if _, err := (regolibrary.Source{URL: r.latest()}).Load(t.Context(), ""); err == nil || !strings.Contains(err.Error(), `"Empty" has no name, no controls`) {
		t.Errorf("Load() of a framework without controls error = %v", err)
	}
	r.set("v2/frameworks", `{"name":"not a list"}`)
	if _, err := (regolibrary.Source{URL: r.latest()}).Load(t.Context(), ""); err == nil || !strings.Contains(err.Error(), "not a list of frameworks") {
		t.Errorf("Load() of a framework object error = %v", err)
	}
}

func TestVersionOnlyForALatestURL(t *testing.T) {
	r := newReleases(t)
	pinned := r.URL + "/kubescape/regolibrary/releases/download/v2.0.40"
	if regolibrary.TakesVersion(pinned) || !regolibrary.TakesVersion(r.latest()+"/") {
		t.Error("TakesVersion() is wrong")
	}
	before := r.requests
	if _, err := (regolibrary.Source{URL: pinned}).Load(t.Context(), "v2.0.40"); err == nil {
		t.Error("Load() of a version from a pinned URL succeeded")
	}
	if r.requests != before {
		t.Errorf("Load() of a version it cannot load made %d requests", r.requests-before)
	}
}

func TestCatalogue(t *testing.T) {
	var frameworks []regolibrary.Framework
	var controls []regolibrary.Control
	if err := json.Unmarshal([]byte(frameworksFile), &frameworks); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(controlsFile), &controls); err != nil {
		t.Fatal(err)
	}
	got, err := regolibrary.Catalogue("regolibrary/v1.2.3", frameworks, controls)
	if err != nil || string(got) != fmt.Sprintf(wantCatalogue, "v1.2.3") {
		t.Errorf("Catalogue() = %s, %v", got, err)
	}
	if _, err := regolibrary.Catalogue("regolibrary/v1.2.3", frameworks, []regolibrary.Control{{Name: "no ID"}}); err == nil {
		t.Error("Catalogue() of a control without an ID succeeded")
	}
}

// pktLines writes a smart-HTTP ref advertisement as git-upload-pack serves it.
func pktLines(lines ...string) string {
	pkt := func(line string) string { return fmt.Sprintf("%04x%s", len(line)+4, line) }
	result := pkt("# service=git-upload-pack\n") + "0000"
	for i, line := range lines {
		if i == 0 {
			line = strings.Replace(line, "\n", "\x00multi_ack side-band-64k\n", 1)
		}
		result += pkt(line)
	}
	return result + "0000"
}

const (
	commitA = "3065a5550000000000000000000000000000000a"
	commitB = "3065a5550000000000000000000000000000000b"
	tagX    = "3065a5550000000000000000000000000000000c"
)

// refsOnV2 puts v2 on commit A with the numbered tags of a list, each a ref line "name commit".
func refsOnV2(tags ...string) string {
	lines := []string{commitA + " HEAD\n", commitA + " refs/heads/master\n"}
	for _, tag := range tags {
		name, commit, _ := strings.Cut(tag, " ")
		lines = append(lines, commit+" refs/tags/"+name+"\n")
	}
	return pktLines(lines...)
}

func TestLoadResolvesTheLatestTag(t *testing.T) {
	for name, test := range map[string]struct {
		refs, wantVersion, wantPath string
	}{
		"to the highest numbered tag on its commit": {
			// v2.0.40 is annotated: its tag object X peels to A. v2.0.41 is on another commit.
			refs:        refsOnV2("v2 "+commitA, "v2.0.39 "+commitA, "v2.0.40 "+tagX, "v2.0.40^{} "+commitA, "v2.0.41 "+commitB, "v10 "+commitA),
			wantVersion: "v2.0.40", wantPath: "/kubescape/regolibrary/releases/download/v2.0.40/frameworks",
		},
		"to the rolling tag without a numbered one on its commit": {
			refs:        refsOnV2("v2 "+commitA, "v2.0.41 "+commitB),
			wantVersion: "v2", wantPath: "/kubescape/regolibrary/releases/download/v2/frameworks",
		},
		"to the rolling tag when the refs fail": {
			wantVersion: "v2", wantPath: "/kubescape/regolibrary/releases/download/v2/frameworks",
		},
		"to the rolling tag when the refs are not pkt-lines": {
			refs:        "not refs",
			wantVersion: "v2", wantPath: "/kubescape/regolibrary/releases/download/v2/frameworks",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReleases(t)
			if test.refs != "" {
				r.set("refs", test.refs)
			}
			got, err := regolibrary.Source{URL: r.latest(), GitHub: r.URL}.Load(t.Context(), "")
			if err != nil {
				t.Fatal(err)
			}
			if got.Version != "regolibrary/"+test.wantVersion || got.URL != r.latest() ||
				string(got.Data) != fmt.Sprintf(wantCatalogue, test.wantVersion) {
				t.Errorf("Load() = %s from %s:\n%s", got.Version, got.URL, got.Data)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if !slices.Contains(r.paths, test.wantPath) || !slices.Contains(r.paths, "/kubescape/regolibrary.git/info/refs") {
				t.Errorf("requests = %v; want the refs and %s", r.paths, test.wantPath)
			}
		})
	}
}

func TestLoadChecksTheResolvedRelease(t *testing.T) {
	r := newReleases(t)
	r.set("refs", refsOnV2("v2 "+commitA, "v2.0.40 "+commitA))
	r.set("v2.0.40/controls", `[{"controlID":"C-0001","name":"Changed"}]`)
	if _, err := (regolibrary.Source{URL: r.latest(), GitHub: r.URL}).Load(t.Context(), ""); err == nil ||
		!strings.Contains(err.Error(), "v2.0.40/controls does not match") {
		t.Errorf("Load() of a resolved release with a changed file error = %v", err)
	}
}

// Only a GitHub releases URL names a repository whose refs can name the release.
func TestLoadAsksRefsOnlyOfGitHub(t *testing.T) {
	r := newReleases(t)
	r.set("refs", refsOnV2("v2 "+commitA, "v2.0.40 "+commitA))
	for _, source := range []regolibrary.Source{
		{URL: r.latest()},
		{URL: r.latest(), GitHub: r.URL + "/kubescape"},
		{URL: r.URL + "/kubescape/regolibrary/releases/download/v2.0.40", GitHub: r.URL},
	} {
		if _, err := source.Load(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if slices.Contains(r.paths, "/kubescape/regolibrary.git/info/refs") {
		t.Errorf("requests = %v; want no refs", r.paths)
	}
}
