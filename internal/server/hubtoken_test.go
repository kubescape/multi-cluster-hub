package server

import (
	"database/sql"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

// testHubToken is the hub token of the test hubs. call sends it.
const testHubToken = "hub-token-of-the-tests"

// setHubTokenOn returns the real token store of a database, with testHubToken set.
func setHubTokenOn(t *testing.T, db *sql.DB) *sqlstore.HubToken {
	t.Helper()
	tokens := sqlstore.NewHubToken(db)
	if err := tokens.SetFirst(t.Context(), testHubToken, false); err != nil {
		t.Fatal(err)
	}
	return tokens
}

// newHubToken returns a real token store on a fresh SQLite file. With set, it holds testHubToken.
func newHubToken(t *testing.T, set bool) *sqlstore.HubToken {
	t.Helper()
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "token.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if set {
		return setHubTokenOn(t, db)
	}
	return sqlstore.NewHubToken(db)
}

// callAs sends a request with the given Authorization header, or without one when it is empty.
func callAs(handler http.Handler, authorization, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if authorization != "" {
		request.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, request)
	checkAgainstSpec(request, rec)
	return rec
}

// refused tells whether the hub turned the request away for its hub token.
// The sync route also answers 401, for the credentials of a member cluster.
func refused(rec *httptest.ResponseRecorder) bool {
	return rec.Code == http.StatusUnauthorized && rec.Header().Get("WWW-Authenticate") == "Bearer"
}

var pathWildcard = regexp.MustCompile(`\{[^}]*\}`)

// callWithoutToken sends a request without a hub token. A handler that such a
// request reaches may lack its stores and panic: that counts as an answer.
func callWithoutToken(handler http.Handler, method, path string) (rec *httptest.ResponseRecorder) {
	defer func() {
		if recover() != nil {
			rec = httptest.NewRecorder()
		}
	}()
	return callAs(handler, "", method, path, "")
}

// A route that answers without the hub token must be on this list, with its reason.
// A new route is protected unless server.go and this list both say otherwise.
func TestEveryRouteNeedsTheHubToken(t *testing.T) {
	open := []string{
		"GET /healthz",                 // liveness probes
		"GET /api/v3/servicediscovery", // member clusters ask it without credentials
		"GET /synchronizer",            // member clusters, with their own credentials
		"GET /api/v1/token",            // tells the UI whether the hub has a token
		"PUT /api/v1/token",            // open only until the hub has a token: TestSetHubToken
		"GET /api/v1/openapi.yaml",     // the contract is public
		"GET /api/v1/openapi.json",     // the same, for the UI
		"GET /",                        // the UI's own files
	}
	s := newStores(t)
	handler := NewHandler(s.options())
	var walked []string
	for _, route := range routes(s.options()) {
		walked = append(walked, route.pattern)
		method, path, found := strings.Cut(route.pattern, " ")
		if !found {
			t.Errorf("the route %q names no method, so the test cannot call it", route.pattern)
			continue
		}
		rec := callWithoutToken(handler, method, pathWildcard.ReplaceAllString(path, "x"))
		switch isOpen := slices.Contains(open, route.pattern); {
		case isOpen && refused(rec):
			t.Errorf("%s is on the list of open routes but needs the hub token", route.pattern)
		case !isOpen && !refused(rec):
			t.Errorf("%s lets a request without the hub token through and is not on the list of open routes", route.pattern)
		case !isOpen && strings.TrimSpace(rec.Body.String()) != `{"error":"the hub token is missing or wrong"}`:
			t.Errorf("%s: body %s, want only the Unauthorized error of the spec", route.pattern, rec.Body)
		}
	}
	for _, pattern := range open {
		if !slices.Contains(walked, pattern) {
			t.Errorf("the open route %s does not exist", pattern)
		}
	}
	if len(walked) < 15 {
		t.Errorf("walked %d routes, want all of them", len(walked))
	}
}

func TestHubTokenOnAProtectedRoute(t *testing.T) {
	s := newStores(t)
	handler := NewHandler(s.options())
	tests := []struct {
		name          string
		authorization string
		want          int
	}{
		{"no token", "", http.StatusUnauthorized},
		{"wrong token", "Bearer wrong-token-0123456789", http.StatusUnauthorized},
		{"the token with one more character", "Bearer " + testHubToken + "x", http.StatusUnauthorized},
		{"an empty token", "Bearer ", http.StatusUnauthorized},
		{"the token without a scheme", testHubToken, http.StatusUnauthorized},
		{"another scheme", "Basic " + testHubToken, http.StatusUnauthorized},
		{"right token", "Bearer " + testHubToken, http.StatusOK},
		{"scheme in lower case", "bearer " + testHubToken, http.StatusOK},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := callAs(handler, tt.authorization, http.MethodGet, "/api/v1/settings", "")
			if rec.Code != tt.want || refused(rec) != (tt.want == http.StatusUnauthorized) {
				t.Errorf("status = %d, want %d", rec.Code, tt.want)
			}
			if strings.Contains(rec.Body.String(), testHubToken) {
				t.Error("the answer holds the hub token")
			}
		})
	}
}

// Before the first visitor sets the token, the hub serves no data to anyone.
func TestAHubWithoutATokenIsClosed(t *testing.T) {
	s := newStores(t)
	options := s.options()
	options.HubToken = newHubToken(t, false)
	handler := NewHandler(options)
	for _, authorization := range []string{"", "Bearer " + testHubToken, "Bearer "} {
		if rec := callAs(handler, authorization, http.MethodGet, "/api/v1/settings", ""); !refused(rec) {
			t.Errorf("with the header of %d characters: status = %d, want 401", len(authorization), rec.Code)
		}
	}
	if rec := callAs(handler, "", http.MethodGet, "/healthz", ""); rec.Code != http.StatusOK {
		t.Errorf("GET /healthz = %d, want 200", rec.Code)
	}
}

func TestMetricsWithoutToken(t *testing.T) {
	s := newStores(t)
	index, err := sqlstore.NewIndex(s.db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	compliance := views.NewCompliance(index, s.registry, s.frameworkService(t))
	options := s.options()
	options.Objects, options.Compliance, options.Vulnerabilities = hubIngester(t, s), compliance, views.NewVulnerabilities(index, s.registry)

	closed := NewHandler(options)
	if rec := callAs(closed, "", http.MethodGet, "/metrics", ""); !refused(rec) {
		t.Errorf("by default: GET /metrics without the token = %d, want 401", rec.Code)
	}
	if rec := call(closed, http.MethodGet, "/metrics", ""); rec.Code != http.StatusOK {
		t.Errorf("by default: GET /metrics with the token = %d, want 200", rec.Code)
	}

	options.MetricsWithoutToken = true
	opened := NewHandler(options)
	if rec := callAs(opened, "", http.MethodGet, "/metrics", ""); rec.Code != http.StatusOK {
		t.Errorf("opened by the config: GET /metrics without the token = %d, want 200", rec.Code)
	}
	if rec := callAs(opened, "", http.MethodGet, "/api/v1/settings", ""); !refused(rec) {
		t.Errorf("opened metrics: GET /api/v1/settings without the token = %d, want 401", rec.Code)
	}
}

func TestSetHubToken(t *testing.T) {
	const first, second = "first-token-0123456789", "second-token-0123456789"
	tokens := newHubToken(t, false)
	handler := NewHandler(Options{HubToken: tokens, Settings: newSettings(t, "")})
	status := func() string {
		t.Helper()
		rec := callAs(handler, "", http.MethodGet, "/api/v1/token", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/token = %d", rec.Code)
		}
		return strings.TrimSpace(rec.Body.String())
	}
	put := func(authorization, token string) int {
		t.Helper()
		rec := callAs(handler, authorization, http.MethodPut, "/api/v1/token", `{"token": "`+token+`"}`)
		if body := rec.Body.String(); strings.Contains(body, first) || strings.Contains(body, second) {
			t.Error("the answer holds a hub token")
		}
		return rec.Code
	}
	accepts := func(token string) bool {
		t.Helper()
		return callAs(handler, "Bearer "+token, http.MethodGet, "/api/v1/settings", "").Code == http.StatusOK
	}

	if got := status(); got != `{"mustChange":false,"set":false}` {
		t.Errorf("a new hub: GET /api/v1/token = %s", got)
	}
	for name, body := range map[string]string{
		"no body":          ``,
		"not JSON":         `token`,
		"no token":         `{}`,
		"too short":        `{"token": "fifteen-chars-0"}`,
		"too long":         `{"token": "` + strings.Repeat("a", 129) + `"}`,
		"a space":          `{"token": "sixteen chars 01"}`,
		"not ASCII":        `{"token": "sixteen-chars-0é"}`,
		"a line break":     `{"token": "sixteen-chars-01\n"}`,
		"an unknown field": `{"token": "` + first + `", "other": 1}`,
	} {
		if rec := callAs(handler, "", http.MethodPut, "/api/v1/token", body); rec.Code != http.StatusBadRequest {
			t.Errorf("PUT with %s = %d, want 400", name, rec.Code)
		}
	}
	if got := status(); got != `{"mustChange":false,"set":false}` {
		t.Errorf("after rejected tokens: GET /api/v1/token = %s", got)
	}

	// The first visitor sets the token without one.
	if code := put("", first); code != http.StatusNoContent {
		t.Fatalf("the first PUT = %d, want 204", code)
	}
	if got := status(); got != `{"mustChange":false,"set":true}` {
		t.Errorf("after the first PUT: GET /api/v1/token = %s", got)
	}
	if !accepts(first) {
		t.Error("the hub does not accept the token it was given")
	}

	// From then on only the holder of the token may change it.
	for name, authorization := range map[string]string{"no token": "", "a wrong token": "Bearer " + second} {
		if code := put(authorization, second); code != http.StatusUnauthorized {
			t.Errorf("a second PUT with %s = %d, want 401", name, code)
		}
	}
	if !accepts(first) || accepts(second) {
		t.Error("a refused PUT changed the token")
	}
	if code := put("Bearer "+first, second); code != http.StatusNoContent {
		t.Fatalf("PUT with the current token = %d, want 204", code)
	}
	if accepts(first) || !accepts(second) {
		t.Error("after the change the hub must accept the new token only")
	}
}

// A token with the mark opens nothing but its own change.
func TestHubTokenThatMustBeChanged(t *testing.T) {
	const initial, chosen, temporary = "initial-token-0123456789", "chosen-token-0123456789", "temporary-token-0123456789"
	tokens := newHubToken(t, false)
	if err := tokens.SetFirst(t.Context(), initial, true); err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(Options{HubToken: tokens, Settings: newSettings(t, "")})
	settings := func(token string) *httptest.ResponseRecorder {
		t.Helper()
		return callAs(handler, "Bearer "+token, http.MethodGet, "/api/v1/settings", "")
	}
	put := func(authorization, body string) int {
		t.Helper()
		return callAs(handler, authorization, http.MethodPut, "/api/v1/token", body).Code
	}
	status := func() string {
		t.Helper()
		return strings.TrimSpace(callAs(handler, "", http.MethodGet, "/api/v1/token", "").Body.String())
	}

	if got := status(); got != `{"mustChange":true,"set":true}` {
		t.Errorf("GET /api/v1/token = %s, want the mark", got)
	}
	rec := settings(initial)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "must be changed") {
		t.Errorf("a marked token on a protected route: %d %s, want 403", rec.Code, rec.Body)
	}
	if rec := settings(chosen); !refused(rec) {
		t.Errorf("a wrong token while the mark is set = %d, want 401", rec.Code)
	}
	if code := put("", `{"token": "`+chosen+`"}`); code != http.StatusUnauthorized {
		t.Errorf("PUT without the marked token = %d, want 401", code)
	}
	if code := put("Bearer "+initial, `{"token": "`+initial+`"}`); code != http.StatusBadRequest {
		t.Errorf("PUT of the marked token itself = %d, want 400", code)
	}
	if code := put("Bearer "+initial, `{"token": "`+chosen+`"}`); code != http.StatusNoContent {
		t.Fatalf("PUT of a new token with the marked one = %d, want 204", code)
	}
	if got := status(); got != `{"mustChange":false,"set":true}` {
		t.Errorf("after the change: GET /api/v1/token = %s", got)
	}
	if settings(chosen).Code != http.StatusOK || settings(initial).Code != http.StatusUnauthorized {
		t.Error("after the change the hub must serve the new token only")
	}

	// The holder of the token may hand over a temporary one with the mark.
	if code := put("Bearer "+chosen, `{"token": "`+temporary+`", "mustChange": true}`); code != http.StatusNoContent {
		t.Fatalf("PUT with the mark = %d, want 204", code)
	}
	if got := settings(temporary).Code; got != http.StatusForbidden {
		t.Errorf("the temporary token on a protected route = %d, want 403", got)
	}
}
