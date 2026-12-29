// Package regolibrary turns a regolibrary release into the hub's catalogue of compliance frameworks and controls,
// from the release's files on GitHub, a mirror of them, or the repository's own files.
package regolibrary

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

type controlRef struct {
	ControlID string `json:"controlID"`
}

// Framework is a framework object as regolibrary writes it, in its repository and in its releases.
type Framework struct {
	Name           string       `json:"name"`
	Description    string       `json:"description"`
	TypeTags       []string     `json:"typeTags"`
	ControlsIDs    []string     `json:"controlsIDs"`
	Controls       []controlRef `json:"controls"`
	ActiveControls []controlRef `json:"activeControls"`
}

// Control is a control object as regolibrary writes it.
type Control struct {
	ControlID string  `json:"controlID"`
	Name      string  `json:"name"`
	BaseScore float64 `json:"baseScore"`
}

type catalogueFramework struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Controls    []string `json:"controls"`
}

type catalogueControl struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Severity string `json:"severity"`
}

// Catalogue writes the catalogue of a release, such as regolibrary/v2.0.39: the frameworks that regolibrary
// tags as compliance, as Kubescape lists them, and every control with its name and severity.
// The same release always gives the same bytes.
func Catalogue(version string, frameworks []Framework, controls []Control) ([]byte, error) {
	result := struct {
		Version    string               `json:"version"`
		Frameworks []catalogueFramework `json:"frameworks"`
		Controls   []catalogueControl   `json:"controls"`
	}{Version: version, Frameworks: []catalogueFramework{}, Controls: []catalogueControl{}}
	for _, source := range frameworks {
		if !slices.Contains(source.TypeTags, "compliance") {
			continue
		}
		framework := catalogueFramework{Name: source.Name, Description: strings.TrimSpace(source.Description)}
		framework.Controls = slices.Clone(source.ControlsIDs)
		for _, ref := range slices.Concat(source.Controls, source.ActiveControls) {
			framework.Controls = append(framework.Controls, ref.ControlID)
		}
		slices.Sort(framework.Controls)
		framework.Controls = slices.Compact(framework.Controls)
		if framework.Name == "" || len(framework.Controls) == 0 || framework.Controls[0] == "" {
			return nil, fmt.Errorf("the compliance framework %q has no name, no controls, or a control without an ID", source.Name)
		}
		result.Frameworks = append(result.Frameworks, framework)
	}
	for _, source := range controls {
		if source.ControlID == "" {
			return nil, fmt.Errorf("the control %q has no ID", source.Name)
		}
		result.Controls = append(result.Controls, catalogueControl{ID: source.ControlID, Name: source.Name, Severity: severity(source.BaseScore)})
	}
	slices.SortFunc(result.Frameworks, func(a, b catalogueFramework) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(result.Controls, func(a, b catalogueControl) int { return strings.Compare(a.ID, b.ID) })
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// severity is apis.ControlSeverityToString of opa-utils.
func severity(baseScore float64) string {
	switch {
	case baseScore >= 9:
		return "Critical"
	case baseScore >= 7:
		return "High"
	case baseScore >= 4:
		return "Medium"
	case baseScore >= 1:
		return "Low"
	}
	return "Unknown"
}
