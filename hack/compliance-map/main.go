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

	"github.com/kubescape/multi-cluster-hub/internal/regolibrary"
)

const module = "github.com/kubescape/regolibrary/v2"

func main() {
	version := flag.String("version", "latest", "regolibrary release tag, or latest")
	out := flag.String("out", "internal/frameworks/regolibrary.json", "file to write")
	flag.Parse()

	resolved, dir, err := download(*version)
	if err != nil {
		log.Fatal(err)
	}
	frameworks, err := readAll[regolibrary.Framework](filepath.Join(dir, "frameworks", "*.json"))
	if err != nil {
		log.Fatal(err)
	}
	controls, err := readAll[regolibrary.Control](filepath.Join(dir, "controls", "*.json"))
	if err != nil {
		log.Fatal(err)
	}
	data, err := regolibrary.Catalogue("regolibrary/"+resolved, frameworks, controls)
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("wrote %s: regolibrary/%s\n", *out, resolved)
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

// readAll reads one object of the repository from each file that pattern matches.
func readAll[T any](pattern string) ([]T, error) {
	files, err := filepath.Glob(pattern)
	if err != nil {
		return nil, err
	}
	var objects []T
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		var object T
		if err := json.Unmarshal(data, &object); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		objects = append(objects, object)
	}
	return objects, nil
}
