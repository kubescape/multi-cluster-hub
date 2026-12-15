// Package api holds the hub's API contract.
package api

import (
	_ "embed"

	"sigs.k8s.io/yaml"
)

// OpenAPI is the OpenAPI 3 document of the hub's API.
//
//go:embed openapi.yaml
var OpenAPI []byte

// OpenAPIJSON is OpenAPI as JSON, for browsers, which cannot read YAML.
var OpenAPIJSON = mustJSON(OpenAPI)

func mustJSON(document []byte) []byte {
	converted, err := yaml.YAMLToJSON(document)
	if err != nil {
		panic("api/openapi.yaml is not valid YAML: " + err.Error())
	}
	return converted
}
