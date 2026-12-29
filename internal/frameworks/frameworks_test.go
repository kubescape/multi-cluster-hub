package frameworks_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/frameworks"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore/sqlstoretest"
)

func newStore(t *testing.T) *sqlstore.FrameworkStore {
	t.Helper()
	return sqlstore.NewFrameworkStore(sqlstoretest.Migrated(t, sqlstoretest.SQLite))
}

func fixture(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "regolibrary.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func newService(t *testing.T, store hub.FrameworkStore) *frameworks.Service {
	t.Helper()
	service, err := frameworks.New(store, fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	return service
}

func names(list []hub.Framework) []string {
	var result []string
	for _, framework := range list {
		result = append(result, framework.Name)
	}
	return result
}

func invalid(t *testing.T, err error, what string) {
	t.Helper()
	var invalidErr *frameworks.InvalidError
	if !errors.As(err, &invalidErr) || invalidErr.Reason == "" {
		t.Errorf("%s error = %v, want an InvalidError", what, err)
	}
}

// The catalogue that the hub bundles is complete: every control of a framework has a name and a severity.
func TestBundledCatalogue(t *testing.T) {
	service, err := frameworks.New(newStore(t), frameworks.Regolibrary)
	if err != nil {
		t.Fatal(err)
	}
	catalogue, err := service.Catalogue(t.Context())
	if err != nil || catalogue != service.Bundled() || !catalogue.Bundled || !strings.HasPrefix(catalogue.Version, "regolibrary/v") {
		t.Fatalf("Catalogue() = %+v, %v; want the bundled one", catalogue, err)
	}
	controls := catalogue.Controls()
	if len(controls) == 0 || !slices.IsSortedFunc(controls, func(a, b frameworks.Control) int { return strings.Compare(a.ID, b.ID) }) {
		t.Fatalf("Controls() has %d controls, want them all ordered by ID", len(controls))
	}
	for _, control := range controls {
		if control.Name == "" || !slices.Contains([]string{"Critical", "High", "Medium", "Low", "Unknown"}, control.Severity) {
			t.Errorf("control %+v has no name or an unknown severity", control)
		}
	}
	bundled, err := service.Frameworks(t.Context())
	if err != nil || len(bundled) == 0 {
		t.Fatalf("Frameworks() = %d frameworks, %v", len(bundled), err)
	}
	for _, framework := range bundled {
		if framework.Custom || len(framework.ControlIDs) == 0 || len(catalogue.UnknownControls(framework)) > 0 {
			t.Errorf("bundled %s: custom %v, %d controls, unknown %v", framework.Name,
				framework.Custom, len(framework.ControlIDs), catalogue.UnknownControls(framework))
		}
	}
}

func TestCatalogueIsChecked(t *testing.T) {
	for name, catalogue := range map[string]string{
		"not JSON":       `{`,
		"no version":     `{"frameworks":[{"name":"NSA","controls":["C-0001"]}],"controls":[{"id":"C-0001"}]}`,
		"another source": `{"version":"other/v1.0.0","frameworks":[{"name":"NSA","controls":["C-0001"]}],"controls":[{"id":"C-0001"}]}`,
		"no frameworks":  `{"version":"regolibrary/v1.0.0","frameworks":[],"controls":[{"id":"C-0001"}]}`,
		"no controls":    `{"version":"regolibrary/v1.0.0","frameworks":[{"name":"NSA","controls":["C-0001"]}],"controls":[]}`,
		"an empty one":   `{"version":"regolibrary/v1.0.0","frameworks":[{"name":"NSA","controls":[]}],"controls":[{"id":"C-0001"}]}`,
		"a nameless one": `{"version":"regolibrary/v1.0.0","frameworks":[{"name":"","controls":["C-0001"]}],"controls":[{"id":"C-0001"}]}`,
		"an empty ID":    `{"version":"regolibrary/v1.0.0","frameworks":[{"name":"NSA","controls":[""]}],"controls":[{"id":"C-0001"}]}`,
	} {
		if _, err := frameworks.New(newStore(t), []byte(catalogue)); err == nil {
			t.Errorf("New() with %s succeeded", name)
		}
	}
}

func TestCustomFrameworks(t *testing.T) {
	service, ctx := newService(t, newStore(t)), t.Context()

	created, err := service.Create(ctx, "Our Baseline", "what we check", []string{"C-0013", "X-1", "C-0001", "C-0013"})
	want := hub.Framework{Name: "Our Baseline", Description: "what we check", ControlIDs: []string{"C-0001", "C-0013", "X-1"}, Custom: true}
	if err != nil || !reflect.DeepEqual(created, want) {
		t.Fatalf("Create() = %+v, %v; want %+v", created, err, want)
	}
	if unknown := service.Bundled().UnknownControls(created); !reflect.DeepEqual(unknown, []string{"X-1"}) {
		t.Errorf("UnknownControls() = %v, want [X-1]", unknown)
	}
	if got, err := service.Get(ctx, "our baseline"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Get() in lower case = %+v, %v; want %+v", got, err, want)
	}
	if got, err := service.Get(ctx, "nsa"); err != nil || got.Name != "NSA" || got.Custom || len(got.ControlIDs) != 4 {
		t.Errorf("Get(nsa) = %+v, %v; want the bundled NSA", got, err)
	}
	if _, err := service.Get(ctx, "missing"); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("Get() of a missing framework error = %v, want ErrNotFound", err)
	}
	list, err := service.Frameworks(ctx)
	if wantNames := []string{"MITRE", "NSA", "Our Baseline", "cis-v1.12.0"}; err != nil || !reflect.DeepEqual(names(list), wantNames) {
		t.Errorf("Frameworks() = %v, %v; want %v", names(list), err, wantNames)
	}

	for _, name := range []string{"nsa", "OUR BASELINE"} {
		if _, err := service.Create(ctx, name, "", []string{"C-0001"}); !errors.Is(err, hub.ErrAlreadyExists) {
			t.Errorf("Create(%q) error = %v, want ErrAlreadyExists", name, err)
		}
	}
	many := make([]string, 1001)
	for i := range many {
		many[i] = fmt.Sprintf("C-%04d", i)
	}
	for what, framework := range map[string]hub.Framework{
		"a name starting with a dash": {Name: "-bad", ControlIDs: []string{"C-0001"}},
		"a long name":                 {Name: strings.Repeat("a", 101), ControlIDs: []string{"C-0001"}},
		"a long description":          {Name: "ok", Description: strings.Repeat("é", 1001), ControlIDs: []string{"C-0001"}},
		"no controls":                 {Name: "ok"},
		"an empty control ID":         {Name: "ok", ControlIDs: []string{""}},
		"a long control ID":           {Name: "ok", ControlIDs: []string{strings.Repeat("C", 65)}},
		"1001 controls":               {Name: "ok", ControlIDs: many},
	} {
		_, err := service.Create(ctx, framework.Name, framework.Description, framework.ControlIDs)
		invalid(t, err, "Create() with "+what)
	}
	if _, err := service.Create(ctx, "ok", strings.Repeat("é", 1000), many[:1000]); err != nil {
		t.Errorf("Create() at the limits: %v", err)
	}

	replaced, err := service.Replace(ctx, "our BASELINE", "", []string{"C-0002"})
	want = hub.Framework{Name: "Our Baseline", ControlIDs: []string{"C-0002"}, Custom: true}
	if err != nil || !reflect.DeepEqual(replaced, want) {
		t.Errorf("Replace() = %+v, %v; want %+v", replaced, err, want)
	}
	if got, err := service.Get(ctx, "Our Baseline"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Get() after Replace() = %+v, %v; want %+v", got, err, want)
	}
	_, err = service.Replace(ctx, "Our Baseline", "", nil)
	invalid(t, err, "Replace() without controls")
	if _, err := service.Replace(ctx, "Nsa", "", []string{"C-0001"}); !errors.Is(err, frameworks.ErrBundled) {
		t.Errorf("Replace() of a bundled framework error = %v, want ErrBundled", err)
	}
	if _, err := service.Replace(ctx, "missing", "", []string{"C-0001"}); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("Replace() of a missing framework error = %v, want ErrNotFound", err)
	}

	if err := service.Delete(ctx, "MITRE"); !errors.Is(err, frameworks.ErrBundled) {
		t.Errorf("Delete() of a bundled framework error = %v, want ErrBundled", err)
	}
	if err := service.Delete(ctx, "our baseline"); err != nil {
		t.Errorf("Delete(): %v", err)
	}
	if err := service.Delete(ctx, "our baseline"); !errors.Is(err, hub.ErrNotFound) {
		t.Errorf("a second Delete() error = %v, want ErrNotFound", err)
	}
}

func TestImport(t *testing.T) {
	service, ctx := newService(t, newStore(t)), t.Context()

	// The shapes of regolibrary's files, the CLI's framework objects, and the backend's.
	object := `{"name":"Imported","description":"from a file","typeTags":["compliance"],
		"activeControls":[{"controlID":"C-0002","patch":{"name":"x"}}],
		"controls":[{"controlID":"C-0001","rules":[{"name":"rule","rule":"package armo_builtins"}]},{"controlID":"C-0002"}],
		"controlsIDs":["C-0013","C-9999"]}`
	got, err := service.Import(ctx, []byte(object))
	want := hub.Framework{Name: "Imported", Description: "from a file", ControlIDs: []string{"C-0001", "C-0002", "C-0013", "C-9999"}, Custom: true}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Import() = %+v, %v; want %+v", got, err, want)
	}
	if stored, err := service.Get(ctx, "imported"); err != nil || !reflect.DeepEqual(stored, want) {
		t.Errorf("Get() of the import = %+v, %v; want %+v", stored, err, want)
	}

	for what, object := range map[string]string{
		"not JSON":             `{`,
		"no name":              `{"controlsIDs":["C-0001"]}`,
		"no controls":          `{"name":"Empty"}`,
		"a control without ID": `{"name":"NoID","controls":[{"name":"x"}]}`,
		"a wrong type":         `{"name":"Typed","controlsIDs":"C-0001"}`,
	} {
		_, err := service.Import(ctx, []byte(object))
		invalid(t, err, "Import() of "+what)
	}
	if _, err := service.Import(ctx, []byte(`{"name":"nsa","controlsIDs":["C-0001"]}`)); !errors.Is(err, hub.ErrAlreadyExists) {
		t.Errorf("Import() of a bundled name error = %v, want ErrAlreadyExists", err)
	}
}

// A later regolibrary release may bring a bundled framework whose name a custom one already has.
func TestCustomFrameworkHidesBundledOne(t *testing.T) {
	store := newStore(t)
	service, ctx := newService(t, store), t.Context()
	if err := store.Create(ctx, hub.Framework{Name: "nsa", ControlIDs: []string{"C-0001"}}); err != nil {
		t.Fatal(err)
	}
	list, err := service.Frameworks(ctx)
	if err != nil || !reflect.DeepEqual(names(list), []string{"MITRE", "cis-v1.12.0", "nsa"}) || !list[2].Custom {
		t.Errorf("Frameworks() = %+v, %v; want the custom nsa in place of NSA", list, err)
	}
	if got, err := service.Get(ctx, "NSA"); err != nil || !got.Custom {
		t.Errorf("Get(NSA) = %+v, %v; want the custom one", got, err)
	}
	if err := service.Delete(ctx, "NSA"); err != nil {
		t.Fatal(err)
	}
	if got, err := service.Get(ctx, "NSA"); err != nil || got.Custom || len(got.ControlIDs) != 4 {
		t.Errorf("Get(NSA) after the delete = %+v, %v; want the bundled one again", got, err)
	}
}

func TestCatalogueControlIDs(t *testing.T) {
	want := []string{"C-0001", "C-0002", "C-0004", "C-0012", "C-0013", "C-0014", "C-0038"}
	if got, err := newService(t, newStore(t)).CatalogueControlIDs(t.Context()); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("CatalogueControlIDs() = %v, %v; want %v", got, err, want)
	}
}
