// Command compliance-map writes the regolibrary catalogue that the hub bundles:
// the compliance frameworks with their control IDs, and every control with its name and severity.
//
// It fetches the release through the Go module proxy, so GOPROXY and the checksum database apply.
// The image build runs it to bake in the latest release:
//
//	go run ./hack/compliance-map [-version v2.0.39]
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const module = "github.com/kubescape/regolibrary/v2"

type framework struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Controls    []string `json:"controls"`
}

type control struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Severity string `json:"severity"`
}

type catalogue struct {
	Version    string      `json:"version"`
	Frameworks []framework `json:"frameworks"`
	Controls   []control   `json:"controls"`
}

func main() {
	version := flag.String("version", "latest", "regolibrary release tag, or latest")
	out := flag.String("out", "internal/frameworks/regolibrary.json", "file to write")
	flag.Parse()

	resolved, dir, err := download(*version)
	if err != nil {
		log.Fatal(err)
	}
	result := catalogue{Version: "regolibrary/" + resolved}
	if result.Frameworks, err = readFrameworks(dir); err != nil {
		log.Fatal(err)
	}
	if result.Controls, err = readControls(dir); err != nil {
		log.Fatal(err)
	}
	data, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s: %s, %d frameworks, %d controls\n", *out, result.Version, len(result.Frameworks), len(result.Controls))
}

// download fetches the module and returns its version and the directory of its files.
func download(version string) (string, string, error) {
	var stderr bytes.Buffer
	command := exec.Command("go", "mod", "download", "-json", module+"@"+version)
	command.Stderr = &stderr
	output, err := command.Output()
	if err != nil {
		return "", "", fmt.Errorf("go mod download %s@%s: %w\n%s%s", module, version, err, stderr.Bytes(), output)
	}
	var info struct{ Version, Dir string }
	if err := json.Unmarshal(output, &info); err != nil {
		return "", "", err
	}
	return info.Version, info.Dir, nil
}

// readFrameworks keeps the frameworks that regolibrary tags as compliance, as Kubescape lists them.
func readFrameworks(dir string) ([]framework, error) {
	files, err := filepath.Glob(filepath.Join(dir, "frameworks", "*.json"))
	if err != nil {
		return nil, err
	}
	var frameworks []framework
	for _, file := range files {
		var source struct {
			Name           string
			Description    string
			TypeTags       []string
			ActiveControls []struct{ ControlID string }
		}
		if err := readJSON(file, &source); err != nil {
			return nil, err
		}
		if !slices.Contains(source.TypeTags, "compliance") {
			continue
		}
		result := framework{Name: source.Name, Description: strings.TrimSpace(source.Description)}
		for _, active := range source.ActiveControls {
			result.Controls = append(result.Controls, active.ControlID)
		}
		slices.Sort(result.Controls)
		result.Controls = slices.Compact(result.Controls)
		if result.Name == "" || len(result.Controls) == 0 {
			return nil, fmt.Errorf("%s: a compliance framework without a name or controls", file)
		}
		frameworks = append(frameworks, result)
	}
	slices.SortFunc(frameworks, func(a, b framework) int { return strings.Compare(a.Name, b.Name) })
	return frameworks, nil
}

func readControls(dir string) ([]control, error) {
	files, err := filepath.Glob(filepath.Join(dir, "controls", "*.json"))
	if err != nil {
		return nil, err
	}
	var controls []control
	for _, file := range files {
		var source struct {
			ControlID string
			Name      string
			BaseScore float64
		}
		if err := readJSON(file, &source); err != nil {
			return nil, err
		}
		if source.ControlID == "" {
			return nil, fmt.Errorf("%s: a control without an ID", file)
		}
		controls = append(controls, control{ID: source.ControlID, Name: source.Name, Severity: severity(source.BaseScore)})
	}
	slices.SortFunc(controls, func(a, b control) int { return strings.Compare(a.ID, b.ID) })
	return controls, nil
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

func readJSON(file string, target any) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}
