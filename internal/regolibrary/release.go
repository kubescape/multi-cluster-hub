package regolibrary

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kubescape/go-logger"
	"github.com/kubescape/go-logger/helpers"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// LatestURL holds the files of regolibrary's latest release on GitHub, where the Kubescape CLI downloads them.
const LatestURL = "https://github.com/kubescape/regolibrary/releases/latest/download"

const (
	latestSuffix = "/releases/latest/download"
	// The frameworks file of a release has some 2 MiB.
	maxFileSize = 64 << 20
	timeout     = 2 * time.Minute
)

var (
	// ReleaseTag matches the tag of a numbered release, such as v2.0.39.
	ReleaseTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)
	// A rolling tag, such as GitHub's v2, names no single release.
	anyTag = regexp.MustCompile(`^v[0-9]+[0-9A-Za-z.+-]*$`)
)

// Source loads the catalogue from the files of a release at URL.
type Source struct {
	URL    string
	Client *http.Client
	// GitHub is where a releases URL names its repository. Empty means https://github.com.
	GitHub string
}

// TakesVersion tells whether the URL is that of a latest release, so that a version can name another release.
func TakesVersion(baseURL string) bool {
	return strings.HasSuffix(strings.TrimSuffix(baseURL, "/"), latestSuffix)
}

// Load fetches the frameworks and the controls of the release, checks them against the release's checksums.txt
// when it has one, and converts them. A version, such as v2.0.39, replaces the latest release of the URL.
func (s Source) Load(ctx context.Context, version string) (hub.Catalogue, error) {
	base := strings.TrimSuffix(s.URL, "/")
	if version != "" {
		if !TakesVersion(base) || !ReleaseTag.MatchString(version) {
			return hub.Catalogue{}, fmt.Errorf("cannot load release %q from %s", version, base)
		}
		base = strings.TrimSuffix(base, latestSuffix) + "/releases/download/" + version
	}
	configured := base
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	checksums, chain, err := s.checksums(ctx, base)
	if err != nil {
		return hub.Catalogue{}, err
	}
	tag := tagOf(chain)
	if repo, onGitHub := s.gitHubRepo(base); onGitHub && !ReleaseTag.MatchString(tag) {
		// GitHub's latest release is a rolling tag; its commit also carries the numbered tag of the same files.
		numbered, err := s.numberedTag(ctx, repo, tag)
		if err != nil {
			logger.L().Warning("cannot find the numbered regolibrary release, so the catalogue keeps the tag it was served under",
				helpers.String("tag", tag), helpers.Error(err))
		} else {
			tag, base = numbered, repo+"/releases/download/"+numbered
			if checksums, _, err = s.checksums(ctx, base); err != nil {
				return hub.Catalogue{}, err
			}
		}
	}
	frameworksFile, frameworksChain, err := s.file(ctx, base, "frameworks", checksums)
	if err != nil {
		return hub.Catalogue{}, err
	}
	controlsFile, _, err := s.file(ctx, base, "controls", checksums)
	if err != nil {
		return hub.Catalogue{}, err
	}
	if !ReleaseTag.MatchString(tag) {
		tag = tagOf(append(chain, frameworksChain...))
	}
	var frameworks []Framework
	if err := json.Unmarshal(frameworksFile, &frameworks); err != nil {
		return hub.Catalogue{}, fmt.Errorf("%s/frameworks is not a list of frameworks: %w", base, err)
	}
	var controls []Control
	if err := json.Unmarshal(controlsFile, &controls); err != nil {
		return hub.Catalogue{}, fmt.Errorf("%s/controls is not a list of controls: %w", base, err)
	}
	name := "regolibrary/" + tag
	data, err := Catalogue(name, frameworks, controls)
	if err != nil {
		return hub.Catalogue{}, fmt.Errorf("%s: %w", base, err)
	}
	return hub.Catalogue{Version: name, URL: configured, Data: data}, nil
}

// gitHubRepo returns https://github.com/<owner>/<repo> for a URL of that repository's releases.
func (s Source) gitHubRepo(base string) (string, bool) {
	gitHub := s.GitHub
	if gitHub == "" {
		gitHub = "https://github.com"
	}
	path, onGitHub := strings.CutPrefix(base, gitHub+"/")
	segments := strings.Split(path, "/")
	if !onGitHub || len(segments) < 3 || segments[0] == "" || segments[1] == "" || segments[2] != "releases" {
		return "", false
	}
	return gitHub + "/" + segments[0] + "/" + segments[1], true
}

// numberedTag returns the highest vX.Y.Z tag of the repository on the commit of tag, from the refs that
// git ls-remote reads: no API and no rate limit.
func (s Source) numberedTag(ctx context.Context, repo, tag string) (string, error) {
	advertisement, _, err := s.get(ctx, repo+".git/info/refs?service=git-upload-pack")
	if err != nil {
		return "", err
	}
	refs, err := parseRefs(advertisement)
	if err != nil {
		return "", fmt.Errorf("%s.git/info/refs: %w", repo, err)
	}
	commit, ok := refs["refs/tags/"+tag]
	if !ok {
		return "", fmt.Errorf("the repository has no tag %q", tag)
	}
	best := ""
	for ref, onCommit := range refs {
		candidate, isTag := strings.CutPrefix(ref, "refs/tags/")
		if isTag && onCommit == commit && ReleaseTag.MatchString(candidate) && (best == "" || newerTag(candidate, best)) {
			best = candidate
		}
	}
	if best == "" {
		return "", fmt.Errorf("no vX.Y.Z tag is on the commit of %s", tag)
	}
	return best, nil
}

// parseRefs reads a smart-HTTP ref advertisement and returns the commit of every ref, a tag peeled when annotated.
func parseRefs(data []byte) (map[string]string, error) {
	refs, peeled := map[string]string{}, map[string]string{}
	for len(data) > 0 {
		if len(data) < 4 {
			return nil, errors.New("a pkt-line is cut short")
		}
		length, err := strconv.ParseUint(string(data[:4]), 16, 16)
		if err != nil || (length != 0 && length < 4) || int(length) > len(data) {
			return nil, errors.New("a pkt-line has a wrong length")
		}
		if length == 0 {
			data = data[4:]
			continue
		}
		line := strings.TrimSuffix(string(data[4:length]), "\n")
		data = data[length:]
		line, _, _ = strings.Cut(line, "\x00")
		commit, ref, ok := strings.Cut(line, " ")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		if name, isPeeled := strings.CutSuffix(ref, "^{}"); isPeeled {
			peeled[name] = commit
		} else {
			refs[ref] = commit
		}
	}
	if len(refs) == 0 {
		return nil, errors.New("no refs")
	}
	for name, commit := range peeled {
		refs[name] = commit
	}
	return refs, nil
}

func newerTag(a, b string) bool {
	numbers := func(tag string) []int {
		var result []int
		for part := range strings.SplitSeq(strings.TrimPrefix(tag, "v"), ".") {
			n, _ := strconv.Atoi(part)
			result = append(result, n)
		}
		return result
	}
	return slices.Compare(numbers(a), numbers(b)) > 0
}

// tagOf names the release by the directory of its files in the URLs it was served from, redirects included:
// GitHub's latest release redirects to its tag.
func tagOf(chain []*url.URL) string {
	found := ""
	for _, u := range chain {
		segments := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segments) < 2 {
			continue
		}
		tag := segments[len(segments)-2]
		if ReleaseTag.MatchString(tag) {
			return tag
		}
		if found == "" && anyTag.MatchString(tag) {
			found = tag
		}
	}
	if found == "" {
		return "unknown"
	}
	return found
}

// checksums returns the SHA-256 of the release's files by name, or nil when the release publishes none,
// and the URLs it asked, the redirects included.
func (s Source) checksums(ctx context.Context, base string) (map[string]string, []*url.URL, error) {
	data, chain, err := s.get(ctx, base+"/checksums.txt")
	if errors.Is(err, errNotFound) {
		return nil, chain, nil
	}
	if err != nil {
		return nil, nil, err
	}
	checksums := map[string]string{}
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 || len(fields[0]) != sha256.Size*2 {
			return nil, nil, fmt.Errorf("%s/checksums.txt has a line that is not a SHA-256 and a file name", base)
		}
		checksums[fields[1]] = strings.ToLower(fields[0])
	}
	return checksums, chain, nil
}

func (s Source) file(ctx context.Context, base, name string, checksums map[string]string) ([]byte, []*url.URL, error) {
	data, chain, err := s.get(ctx, base+"/"+name)
	if err != nil {
		return nil, nil, err
	}
	if checksums != nil {
		sum := sha256.Sum256(data)
		if want, listed := checksums[name]; !listed || hex.EncodeToString(sum[:]) != want {
			return nil, nil, fmt.Errorf("%s/%s does not match the release's checksums.txt", base, name)
		}
	}
	return data, chain, nil
}

var errNotFound = errors.New("not found")

// get returns the body of a URL and the URLs it was asked at, the redirects included.
func (s Source) get(ctx context.Context, address string) ([]byte, []*url.URL, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, nil, err
	}
	client := http.DefaultClient
	if s.Client != nil {
		client = s.Client
	}
	chain := []*url.URL{request.URL}
	traced := *client
	traced.CheckRedirect = func(next *http.Request, via []*http.Request) error {
		chain = append(chain, next.URL)
		if client.CheckRedirect != nil {
			return client.CheckRedirect(next, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	response, err := traced.Do(request)
	if err != nil {
		return nil, nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, chain, fmt.Errorf("%s: %w", address, errNotFound)
	}
	if response.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("%s answered %s", address, response.Status)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxFileSize+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", address, err)
	}
	if len(body) > maxFileSize {
		return nil, nil, fmt.Errorf("%s has more than %d MiB", address, maxFileSize>>20)
	}
	return body, chain, nil
}
