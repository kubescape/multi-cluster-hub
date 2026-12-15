package server

import (
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/kubescape/multi-cluster-hub/internal/extract"
	"github.com/kubescape/multi-cluster-hub/internal/hub"
	"github.com/kubescape/multi-cluster-hub/internal/sqlstore"
	"github.com/kubescape/multi-cluster-hub/internal/views"
)

// metricValues reads the samples of a scrape, keyed by the series.
func metricValues(t *testing.T, scrape string) map[string]float64 {
	t.Helper()
	values := map[string]float64{}
	for _, line := range strings.Split(strings.TrimSpace(scrape), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		space := strings.LastIndex(line, " ")
		value, err := strconv.ParseFloat(line[space+1:], 64)
		if space < 0 || err != nil {
			t.Fatalf("cannot read the sample %q: %v", line, err)
		}
		values[line[:space]] = value
	}
	return values
}

// The cluster "prod" is connected and synced a real summary; "dev" never connected.
func TestMetrics(t *testing.T) {
	s := newStores(t)
	ctx := t.Context()
	if _, err := s.registry.Add(ctx, "dev"); err != nil {
		t.Fatal(err)
	}
	prod := hub.ClusterID(s.account)
	if err := s.registry.Connect(ctx, prod, "connection", func() {}); err != nil {
		t.Fatal(err)
	}
	if err := s.registry.Touch(ctx, prod); err != nil {
		t.Fatal(err)
	}
	summary, err := os.ReadFile("../extract/testdata/vulnerabilitymanifestsummary.json")
	if err != nil {
		t.Fatal(err)
	}
	ingester := hubIngester(t, s)
	s.put(t, ingester, extract.VulnerabilitySummary{}.Kind(), "hub-e2e-vuln", "deployment-scanned-second", string(summary))
	index, err := sqlstore.NewIndex(s.db, sqlstore.RowTables)
	if err != nil {
		t.Fatal(err)
	}
	compliance, err := views.NewCompliance(index, s.registry)
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(Options{
		Registry: s.registry, Objects: ingester, Compliance: compliance,
		Vulnerabilities: views.NewVulnerabilities(index, s.registry), HubToken: s.tokens,
	})

	rec := call(handler, http.MethodGet, "/metrics", "")
	if contentType := rec.Header().Get("Content-Type"); rec.Code != http.StatusOK || !strings.HasPrefix(contentType, "text/plain") {
		t.Fatalf("GET /metrics = %d %s, want 200 text/plain\n%s", rec.Code, contentType, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), "# TYPE kubescape_hub_vulnerabilities gauge\n") {
		t.Errorf("the scrape does not declare the vulnerabilities as a gauge:\n%s", rec.Body)
	}
	got := metricValues(t, rec.Body.String())

	want := map[string]float64{
		`kubescape_hub_cluster_connected{cluster="dev"}`:  0,
		`kubescape_hub_cluster_connected{cluster="prod"}`: 1,
	}
	for severity, all := range map[string]float64{"critical": 1, "high": 0, "medium": 5, "low": 2, "negligible": 0, "unknown": 0} {
		want[`kubescape_hub_vulnerabilities{cluster="prod",severity="`+severity+`"}`] = all
		want[`kubescape_hub_relevant_vulnerabilities{cluster="prod",severity="`+severity+`"}`] = 0
	}
	for series, value := range want {
		if sample, ok := got[series]; !ok || sample != value {
			t.Errorf("%s = %v (present: %v), want %v", series, sample, ok, value)
		}
	}
	// What the hub does not know has no series: dev was never seen and synced nothing.
	now := float64(time.Now().Unix())
	for _, series := range []string{
		`kubescape_hub_cluster_last_seen_timestamp_seconds{cluster="prod"}`,
		`kubescape_hub_cluster_data_timestamp_seconds{cluster="prod"}`,
	} {
		if sample, ok := got[series]; !ok || math.Abs(now-sample) > 60 {
			t.Errorf("%s = %v (present: %v), want about %v", series, sample, ok, now)
		}
	}
	if len(got) != len(want)+2 {
		t.Errorf("the scrape has %d series, want %d:\n%s", len(got), len(want)+2, rec.Body)
	}
}
