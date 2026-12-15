package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"k8s.io/kube-openapi/pkg/spec3"
	"k8s.io/kube-openapi/pkg/validation/spec"
	"k8s.io/kube-openapi/pkg/validation/strfmt"
	"k8s.io/kube-openapi/pkg/validation/validate"
	"sigs.k8s.io/yaml"
)

const specFile = "../../api/openapi.yaml"

// notInSpec are routes for member clusters and the UI's files, which the API leaves out.
var notInSpec = []string{
	"GET /api/v3/servicediscovery",
	"GET /synchronizer",
	"GET /",
}

// notBuilt maps operations of the spec that have no route yet to the task that builds them.
var notBuilt = map[string]string{
	"GET /api/v1/frameworks":                "T5.9",
	"POST /api/v1/frameworks":               "T5.9",
	"POST /api/v1/frameworks/import":        "T5.9",
	"GET /api/v1/frameworks/{framework}":    "T5.9",
	"PUT /api/v1/frameworks/{framework}":    "T5.9",
	"DELETE /api/v1/frameworks/{framework}": "T5.9",
	"GET /api/v1/controls":                  "T5.9",
}

// TestMain fails the run when a response of callAs disagrees with the spec.
func TestMain(m *testing.M) {
	code := m.Run()
	if len(mismatches) > 0 {
		slices.Sort(mismatches)
		fmt.Fprintln(os.Stderr, "FAIL: responses disagree with "+specFile+":")
		for _, mismatch := range slices.Compact(mismatches) {
			fmt.Fprintln(os.Stderr, "  "+mismatch)
		}
		code = 1
	}
	os.Exit(code)
}

var (
	mismatchesMu sync.Mutex
	mismatches   []string
)

// checkAgainstSpec records where a response disagrees with the spec's operation.
func checkAgainstSpec(request *http.Request, rec *httptest.ResponseRecorder) {
	c, err := loadContract()
	if err == nil {
		err = c.check(request, rec)
	}
	if err != nil {
		mismatchesMu.Lock()
		defer mismatchesMu.Unlock()
		mismatches = append(mismatches, fmt.Sprintf("%s %s answered %d: %v", request.Method, request.URL.RequestURI(), rec.Code, err))
	}
}

// contract is the spec, indexed for checks.
type contract struct {
	mux        *http.ServeMux
	operations map[string]*spec3.Operation
	schemas    map[string]*spec.Schema
	responses  map[string]*spec3.Response
}

var loadContract = sync.OnceValues(func() (*contract, error) {
	data, err := os.ReadFile(specFile)
	if err != nil {
		return nil, err
	}
	data, err = yaml.YAMLToJSON(data)
	if err != nil {
		return nil, err
	}
	var doc spec3.OpenAPI
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	c := &contract{
		mux:        http.NewServeMux(),
		operations: map[string]*spec3.Operation{},
		schemas:    doc.Components.Schemas,
		responses:  doc.Components.Responses,
	}
	for path, item := range doc.Paths.Paths {
		byMethod := map[string]*spec3.Operation{
			http.MethodGet: item.Get, http.MethodPut: item.Put, http.MethodPost: item.Post,
			http.MethodDelete: item.Delete, http.MethodOptions: item.Options, http.MethodHead: item.Head,
			http.MethodPatch: item.Patch, http.MethodTrace: item.Trace,
		}
		for method, operation := range byMethod {
			if operation != nil {
				c.mux.Handle(method+" "+path, http.NotFoundHandler())
				c.operations[method+" "+path] = operation
			}
		}
	}
	return c, nil
})

func (c *contract) check(request *http.Request, rec *httptest.ResponseRecorder) error {
	_, pattern := c.mux.Handler(request)
	operation, inSpec := c.operations[pattern]
	if !inSpec {
		return nil
	}
	response := operation.Responses.StatusCodeResponses[rec.Code]
	if response == nil {
		response = operation.Responses.Default
	}
	if response == nil {
		return errors.New("the spec has no such status")
	}
	if name, isRef := strings.CutPrefix(response.Ref.String(), "#/components/responses/"); isRef {
		response = c.responses[name]
	}
	if len(response.Content) == 0 {
		if rec.Body.Len() > 0 {
			return fmt.Errorf("the spec has no body, got %q", rec.Body)
		}
		return nil
	}
	mediaType, _, err := mime.ParseMediaType(rec.Header().Get("Content-Type"))
	if err != nil {
		return fmt.Errorf("content type: %w", err)
	}
	media := response.Content[mediaType]
	if media == nil {
		return fmt.Errorf("the spec has no content type %s", mediaType)
	}
	if mediaType != "application/json" {
		return nil
	}
	var body any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		return err
	}
	schema := c.inline(*media.Schema)
	result := validate.NewSchemaValidator(&schema, nil, "", strfmt.Default).Validate(body)
	var problems []string
	for _, problem := range result.Errors {
		problems = append(problems, problem.Error())
	}
	if len(problems) > 0 {
		slices.Sort(problems)
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// inline replaces every $ref of schema by its component: the validator does not follow them.
func (c *contract) inline(schema spec.Schema) spec.Schema {
	if name, isRef := strings.CutPrefix(schema.Ref.String(), "#/components/schemas/"); isRef {
		return c.inline(*c.schemas[name])
	}
	if schema.Items != nil && schema.Items.Schema != nil {
		item := c.inline(*schema.Items.Schema)
		schema.Items = &spec.SchemaOrArray{Schema: &item}
	}
	if schema.AdditionalProperties != nil && schema.AdditionalProperties.Schema != nil {
		value := c.inline(*schema.AdditionalProperties.Schema)
		schema.AdditionalProperties = &spec.SchemaOrBool{Allows: true, Schema: &value}
	}
	if schema.Properties != nil {
		properties := make(map[string]spec.Schema, len(schema.Properties))
		for name, property := range schema.Properties {
			properties[name] = c.inline(property)
		}
		schema.Properties = properties
	}
	if schema.AllOf != nil {
		parts := make([]spec.Schema, len(schema.AllOf))
		for i, part := range schema.AllOf {
			parts[i] = c.inline(part)
			// OpenAPI 3.0 lets null through a nullable allOf; the validator checks each part.
			parts[i].Nullable = parts[i].Nullable || schema.Nullable
		}
		schema.AllOf = parts
	}
	return schema
}

func TestServesTheSpec(t *testing.T) {
	want, err := os.ReadFile(specFile)
	if err != nil {
		t.Fatal(err)
	}
	rec := callAs(NewHandler(Options{}), "", http.MethodGet, "/api/v1/openapi.yaml", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/yaml" {
		t.Errorf("content type = %q, want application/yaml", got)
	}
	if rec.Body.String() != string(want) {
		t.Error("the body differs from " + specFile)
	}
}

func TestServesTheSpecAsJSON(t *testing.T) {
	data, err := os.ReadFile(specFile)
	if err != nil {
		t.Fatal(err)
	}
	var want any
	if err := yaml.Unmarshal(data, &want); err != nil {
		t.Fatal(err)
	}
	rec := callAs(NewHandler(Options{}), "", http.MethodGet, "/api/v1/openapi.json", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json" {
		t.Errorf("content type = %q, want application/json", got)
	}
	var got any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Error("the body is not the document of " + specFile)
	}
}

func TestRoutesMatchTheSpec(t *testing.T) {
	c, err := loadContract()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.operations) < 15 {
		t.Fatalf("found %d operations in the spec, want all of them", len(c.operations))
	}
	var served []string
	for _, route := range routes(Options{}) {
		served = append(served, route.pattern)
		if slices.Contains(notInSpec, route.pattern) {
			continue
		}
		if _, listed := notBuilt[route.pattern]; listed {
			t.Errorf("%s is built: remove it from notBuilt", route.pattern)
		}
		if _, inSpec := c.operations[route.pattern]; !inSpec {
			t.Errorf("the route %s is not in the spec", route.pattern)
		}
	}
	for operation := range c.operations {
		if slices.Contains(notInSpec, operation) {
			t.Errorf("%s is in the spec but on the list of routes it leaves out", operation)
		}
		if _, listed := notBuilt[operation]; !listed && !slices.Contains(served, operation) {
			t.Errorf("the spec's %s has no route", operation)
		}
	}
}
