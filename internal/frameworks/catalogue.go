// Package frameworks holds the compliance frameworks: the ones bundled from regolibrary and the custom ones.
package frameworks

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/kubescape/multi-cluster-hub/internal/hub"
)

// Regolibrary is the bundled catalogue. hack/compliance-map writes it; the image build writes the latest release.
//
//go:embed regolibrary.json
var Regolibrary []byte

var versionPattern = regexp.MustCompile(`^regolibrary/v[0-9]+\.[0-9]+\.[0-9]+$`)

// Control is a Kubescape control of the bundled regolibrary release.
type Control struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Severity string `json:"severity"`
}

type catalogue struct {
	version  string
	bundled  []hub.Framework
	controls []Control
	known    map[string]bool
}

func parseCatalogue(data []byte) (catalogue, error) {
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
		return catalogue{}, fmt.Errorf("decode the regolibrary catalogue: %w", err)
	}
	if !versionPattern.MatchString(file.Version) {
		return catalogue{}, fmt.Errorf("the regolibrary catalogue has version %q, want regolibrary/vX.Y.Z", file.Version)
	}
	if len(file.Frameworks) == 0 || len(file.Controls) == 0 {
		return catalogue{}, fmt.Errorf("the regolibrary catalogue %s has no frameworks or no controls", file.Version)
	}
	c := catalogue{version: file.Version, controls: file.Controls, known: map[string]bool{}}
	for _, control := range file.Controls {
		c.known[control.ID] = true
	}
	for _, framework := range file.Frameworks {
		controlIDs, err := uniqueControlIDs(framework.Controls)
		if err != nil || !namePattern.MatchString(framework.Name) {
			return catalogue{}, fmt.Errorf("the regolibrary catalogue has an invalid framework %q", framework.Name)
		}
		c.bundled = append(c.bundled, hub.Framework{
			Name: framework.Name, Description: framework.Description, ControlIDs: controlIDs,
		})
	}
	slices.SortFunc(c.controls, func(a, b Control) int { return strings.Compare(a.ID, b.ID) })
	slices.SortFunc(c.bundled, func(a, b hub.Framework) int { return strings.Compare(a.Name, b.Name) })
	return c, nil
}

// bundledFramework returns the bundled framework of that name in any case.
func (c catalogue) bundledFramework(name string) (hub.Framework, bool) {
	i := slices.IndexFunc(c.bundled, func(framework hub.Framework) bool { return strings.EqualFold(framework.Name, name) })
	if i < 0 {
		return hub.Framework{}, false
	}
	return c.bundled[i], true
}
