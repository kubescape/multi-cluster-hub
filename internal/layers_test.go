// Package internal has no code. Its test keeps the layers of the hub apart.
package internal

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const internalPath = "github.com/kubescape/multi-cluster-hub/internal/"

// layers lists, for every package of this directory, the packages of this
// directory it may import and the import path prefixes it must not use.
var layers = map[string]struct {
	mayImport []string
	forbidden []string
}{
	// Models and contracts.
	"hub":    {forbidden: []string{"net/http", "database/sql", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	"config": {forbidden: []string{"net/http", "database/sql", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	// Business logic.
	"ingest":     {mayImport: []string{"hub"}, forbidden: []string{"net/http", "database/sql", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	"clusters":   {mayImport: []string{"hub"}, forbidden: []string{"net/http", "database/sql", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	"extract":    {mayImport: []string{"hub"}, forbidden: []string{"net/http", "database/sql", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	"views":      {mayImport: []string{"hub"}, forbidden: []string{"net/http", "database/sql", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	"frameworks": {mayImport: []string{"hub"}, forbidden: []string{"net/http", "database/sql", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	// Fetches regolibrary releases over HTTP.
	"regolibrary": {mayImport: []string{"hub"}, forbidden: []string{"database/sql", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	// Stores.
	"sqlstore": {mayImport: []string{"hub"}, forbidden: []string{"net/http", "github.com/aws/", "github.com/kubescape/synchronizer"}},
	"s3store":  {mayImport: []string{"hub"}, forbidden: []string{"net/http", "database/sql", "github.com/kubescape/synchronizer"}},
	// Protocols: HTTP and the synchronizer's messages.
	"server":      {mayImport: []string{"hub", "config", "views", "clusters", "frameworks", "ingest"}, forbidden: []string{"database/sql", "github.com/aws/"}},
	"syncadapter": {mayImport: []string{"hub"}, forbidden: []string{"net/http", "database/sql", "github.com/aws/"}},
}

func TestLayers(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		layer, known := layers[entry.Name()]
		if !known {
			t.Errorf("package %s has no entry in layers: decide what it may import", entry.Name())
			continue
		}
		for _, imported := range imports(t, entry.Name()) {
			if name, isInternal := strings.CutPrefix(imported, internalPath); isInternal {
				if !slices.Contains(layer.mayImport, name) {
					t.Errorf("%s imports %s, allowed are %v", entry.Name(), name, layer.mayImport)
				}
				continue
			}
			for _, prefix := range layer.forbidden {
				if strings.HasPrefix(imported, prefix) {
					t.Errorf("%s imports %s", entry.Name(), imported)
				}
			}
		}
	}
}

// imports returns what the non-test files of a package import.
func imports(t *testing.T, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	var result []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, spec := range parsed.Imports {
			result = append(result, strings.Trim(spec.Path.Value, `"`))
		}
	}
	return result
}
