// Package api holds the hub's API contract.
package api

import _ "embed"

// OpenAPI is the OpenAPI 3 document of the hub's API.
//
//go:embed openapi.yaml
var OpenAPI []byte
