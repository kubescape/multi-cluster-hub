package extract_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/hub/hubtest"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
)

func realConfigurationSummary(t *testing.T) []byte {
	t.Helper()
	object, err := os.ReadFile(filepath.Join("testdata", "workloadconfigurationscansummary.json"))
	if err != nil {
		t.Fatal(err)
	}
	return object
}

func configurationSummaryKey() hub.ObjectKey {
	return hub.ObjectKey{
		Cluster: "a", Kind: extract.ConfigurationScanSummary{}.Kind(),
		Namespace: "hub-e2e-config", Name: "deployment-scanned",
	}
}

func wantConfigurationSummaryRow() hub.Row {
	return hub.Row{Table: "config_scan_summaries", Values: map[string]any{
		"workload_api_group": "apps", "workload_api_version": "v1", "workload_namespace": "hub-e2e-config",
		"workload_kind": "Deployment", "workload_name": "scanned",
		"critical": int64(0), "high": int64(8), "medium": int64(10), "low": int64(5), "unknown": int64(0),
	}}
}

func findConfigurationControl(t *testing.T, rows []hub.Row, id string) hub.Row {
	t.Helper()
	for _, row := range rows {
		if row.Table == "config_scan_controls" && row.Values["control_id"] == id {
			return row
		}
	}
	t.Fatalf("no row for control %s in %v", id, rows)
	return hub.Row{}
}

func TestConfigurationScanSummaryContract(t *testing.T) {
	hubtest.Extractor(t, extract.ConfigurationScanSummary{}, realConfigurationSummary(t))
}

func TestConfigurationScanSummaryOfARealObject(t *testing.T) {
	rows, err := extract.ConfigurationScanSummary{}.Extract(configurationSummaryKey(), realConfigurationSummary(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 65 {
		t.Fatalf("Extract() returned %d rows, want one summary and 64 controls", len(rows))
	}
	if want := wantConfigurationSummaryRow(); !reflect.DeepEqual(rows[0], want) {
		t.Errorf("summary row = %v, want %v", rows[0], want)
	}

	wantSkipped := hub.Row{Table: "config_scan_controls", Values: map[string]any{
		"control_id": "C-0001", "severity": "High", "score_factor": float64(7),
		"status": "skipped", "sub_status": "configuration",
		"info": "Control configurations are empty (docs: https://kubescape.io/docs/frameworks-and-controls/configuring-controls)",
	}}
	if got := findConfigurationControl(t, rows, "C-0001"); !reflect.DeepEqual(got, wantSkipped) {
		t.Errorf("skipped control row = %v, want %v", got, wantSkipped)
	}
	wantFailed := hub.Row{Table: "config_scan_controls", Values: map[string]any{
		"control_id": "C-0004", "severity": "High", "score_factor": float64(8),
		"status": "failed", "sub_status": "", "info": "",
	}}
	if got := findConfigurationControl(t, rows, "C-0004"); !reflect.DeepEqual(got, wantFailed) {
		t.Errorf("failed control row = %v, want %v", got, wantFailed)
	}
}

func TestConfigurationScanSummaryRequiresWorkloadLabels(t *testing.T) {
	for _, label := range []string{
		"kubescape.io/workload-api-group", "kubescape.io/workload-api-version",
		"kubescape.io/workload-kind", "kubescape.io/workload-name",
	} {
		t.Run(label, func(t *testing.T) {
			var object map[string]any
			if err := json.Unmarshal(realConfigurationSummary(t), &object); err != nil {
				t.Fatal(err)
			}
			labels := object["metadata"].(map[string]any)["labels"].(map[string]any)
			delete(labels, label)
			changed, err := json.Marshal(object)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := (extract.ConfigurationScanSummary{}).Extract(configurationSummaryKey(), changed); err == nil ||
				!strings.Contains(err.Error(), label) {
				t.Errorf("Extract() error = %v, want one that names the missing label", err)
			}
		})
	}
}

func TestConfigurationScanSummaryAllowsMissingWorkloadNamespace(t *testing.T) {
	var object map[string]any
	if err := json.Unmarshal(realConfigurationSummary(t), &object); err != nil {
		t.Fatal(err)
	}
	labels := object["metadata"].(map[string]any)["labels"].(map[string]any)
	delete(labels, "kubescape.io/workload-namespace")
	changed, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := (extract.ConfigurationScanSummary{}).Extract(configurationSummaryKey(), changed)
	if err != nil {
		t.Fatal(err)
	}
	if got := rows[0].Values["workload_namespace"]; got != "" {
		t.Errorf("workload_namespace = %q, want empty string", got)
	}
}

func TestConfigurationScanSummaryAllowsCoreAPIGroup(t *testing.T) {
	var object map[string]any
	if err := json.Unmarshal(realConfigurationSummary(t), &object); err != nil {
		t.Fatal(err)
	}
	labels := object["metadata"].(map[string]any)["labels"].(map[string]any)
	labels["kubescape.io/workload-api-group"] = ""
	changed, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := (extract.ConfigurationScanSummary{}).Extract(configurationSummaryKey(), changed)
	if err != nil {
		t.Fatal(err)
	}
	if got := rows[0].Values["workload_api_group"]; got != "" {
		t.Errorf("workload_api_group = %q, want empty string for the core API group", got)
	}
}

func TestConfigurationScanSummaryTreatsMissingSeverityCountAsZero(t *testing.T) {
	var object map[string]any
	if err := json.Unmarshal(realConfigurationSummary(t), &object); err != nil {
		t.Fatal(err)
	}
	severities := object["spec"].(map[string]any)["severities"].(map[string]any)
	delete(severities, "critical")
	changed, err := json.Marshal(object)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := (extract.ConfigurationScanSummary{}).Extract(configurationSummaryKey(), changed)
	if err != nil {
		t.Fatal(err)
	}
	if got := rows[0].Values["critical"]; got != int64(0) {
		t.Errorf("critical count = %v, want zero", got)
	}
}

func TestConfigurationScanSummaryRowsFitTheirTables(t *testing.T) {
	db, err := sqlstore.OpenSQLite(filepath.Join(t.TempDir(), "hub.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := sqlstore.Migrate(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	index, err := sqlstore.NewIndex(db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := extract.ConfigurationScanSummary{}.Extract(configurationSummaryKey(), realConfigurationSummary(t))
	if err != nil {
		t.Fatal(err)
	}
	meta := hub.ObjectMeta{Key: configurationSummaryKey(), Checksum: "sum", ResourceVersion: "1", BlobID: "blob"}
	if err := index.Upsert(t.Context(), meta, rows); err != nil {
		t.Fatal(err)
	}

	summaries, err := index.Rows(t.Context(), "a", "config_scan_summaries")
	if err != nil {
		t.Fatal(err)
	}
	wantSummary := wantConfigurationSummaryRow()
	wantSummary.Key = configurationSummaryKey()
	if !reflect.DeepEqual(summaries, []hub.Row{wantSummary}) {
		t.Errorf("summary rows = %v, want %v", summaries, []hub.Row{wantSummary})
	}
	controls, err := index.Rows(t.Context(), "a", "config_scan_controls")
	if err != nil {
		t.Fatal(err)
	}
	if len(controls) != 64 {
		t.Fatalf("control rows = %d, want 64", len(controls))
	}
	storedControl := findConfigurationControl(t, controls, "C-0001")
	storedControl.Key = configurationSummaryKey()
	wantControl := findConfigurationControl(t, rows, "C-0001")
	wantControl.Key = configurationSummaryKey()
	if !reflect.DeepEqual(storedControl, wantControl) {
		t.Errorf("stored control row = %v, want %v", storedControl, wantControl)
	}
}
