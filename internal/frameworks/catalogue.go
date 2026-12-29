// Package frameworks holds the compliance frameworks: the ones of the regolibrary catalogue and the custom ones.
package frameworks

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// Regolibrary is the bundled catalogue. hack/compliance-map writes it; the image build writes the latest release.
//
//go:embed regolibrary.json
var Regolibrary []byte

// A rolling release, such as GitHub's latest, or a mirror's files may name no numbered release.
var versionPattern = regexp.MustCompile(`^regolibrary/(v[0-9][0-9A-Za-z.+-]*|unknown)$`)

var numberedVersion = regexp.MustCompile(`^regolibrary/v([0-9]+)\.([0-9]+)\.([0-9]+)$`)

// Control is a Kubescape control of the regolibrary catalogue.
type Control struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Severity string `json:"severity"`
}

// Catalogue is the regolibrary catalogue in use and where it came from. It does not change.
type Catalogue struct {
	Version string
	// Bundled is the hub's own copy, from its image. The others were loaded at run time.
	Bundled bool
	// URL, LoadedAt, and Generation are those of a loaded catalogue.
	URL        string
	LoadedAt   time.Time
	Generation int64

	frameworks []hub.Framework
	controls   []Control
	known      map[string]bool
}

func parseCatalogue(data []byte) (*Catalogue, error) {
	var file struct {
		Version    string `json:"version"`
		Frameworks []struct {
			Name        string   `json:"name"`
			Description string   `json:"description"`
			Controls    []string `json:"controls"`
		} `json:"frameworks"`
		Controls []Control `json:"controls"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("decode the regolibrary catalogue: %w", err)
	}
	if !versionPattern.MatchString(file.Version) {
		return nil, fmt.Errorf("the regolibrary catalogue has version %q, want regolibrary/vX.Y.Z", file.Version)
	}
	if len(file.Frameworks) == 0 || len(file.Controls) == 0 {
		return nil, fmt.Errorf("the regolibrary catalogue %s has no frameworks or no controls", file.Version)
	}
	c := &Catalogue{Version: file.Version, controls: file.Controls, known: map[string]bool{}}
	for _, control := range file.Controls {
		c.known[control.ID] = true
	}
	for _, framework := range file.Frameworks {
		controlIDs, err := uniqueControlIDs(framework.Controls)
		if err != nil || !namePattern.MatchString(framework.Name) {
			return nil, fmt.Errorf("the regolibrary catalogue has an invalid framework %q", framework.Name)
		}
		c.frameworks = append(c.frameworks, hub.Framework{
			Name: framework.Name, Description: framework.Description, ControlIDs: controlIDs,
		})
	}
	slices.SortFunc(c.controls, func(a, b Control) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(c.frameworks, func(a, b hub.Framework) int { return strings.Compare(a.Name, b.Name) })
	return c, nil
}

// Controls returns the controls ordered by ID.
func (c *Catalogue) Controls() []Control { return slices.Clone(c.controls) }

// ControlIDs returns the controls of the catalogue's frameworks.
func (c *Catalogue) ControlIDs() []string {
	var ids []string
	for _, framework := range c.frameworks {
		ids = append(ids, framework.ControlIDs...)
	}
	slices.Sort(ids)
	return slices.Compact(ids)
}

// UnknownControls returns the controls of the framework that the catalogue does not have.
func (c *Catalogue) UnknownControls(framework hub.Framework) []string {
	unknown := []string{}
	for _, id := range framework.ControlIDs {
		if !c.known[id] {
			unknown = append(unknown, id)
		}
	}
	return unknown
}

// framework returns the catalogue's framework of that name in any case.
func (c *Catalogue) framework(name string) (hub.Framework, bool) {
	i := slices.IndexFunc(c.frameworks, func(framework hub.Framework) bool { return strings.EqualFold(framework.Name, name) })
	if i < 0 {
		return hub.Framework{}, false
	}
	framework := c.frameworks[i]
	framework.ControlIDs = slices.Clone(framework.ControlIDs)
	return framework, true
}

// olderThan tells whether both name numbered releases and c's is the older one.
func (c *Catalogue) olderThan(other *Catalogue) bool {
	mine, theirs := numberedVersion.FindStringSubmatch(c.Version), numberedVersion.FindStringSubmatch(other.Version)
	if mine == nil || theirs == nil {
		return false
	}
	for i := 1; i < len(mine); i++ {
		a, _ := strconv.Atoi(mine[i])
		b, _ := strconv.Atoi(theirs[i])
		if order := cmp.Compare(a, b); order != 0 {
			return order < 0
		}
	}
	return false
}
