# Metrics and the Grafana dashboard

The hub serves Prometheus metrics at `/metrics`, one series per cluster:

```sh
curl -s -H "Authorization: Bearer $TOKEN" $HUB/metrics | grep '^kubescape_hub'
```

| Metric | Labels | Value |
|---|---|---|
| `kubescape_hub_cluster_connected` | `cluster` | 1 when connected, else 0 |
| `kubescape_hub_cluster_last_seen_timestamp_seconds` | `cluster` | When the cluster was last heard from |
| `kubescape_hub_cluster_data_timestamp_seconds` | `cluster` | When its newest object was synced |
| `kubescape_hub_vulnerabilities` | `cluster`, `severity` | All vulnerabilities |
| `kubescape_hub_relevant_vulnerabilities` | `cluster`, `severity` | Vulnerabilities in code that was loaded at runtime |
| `kubescape_hub_compliance_score` | `cluster`, `framework` | Score from 0 to 100 |
| `kubescape_hub_regolibrary_catalogue_info` | `version`, `source`, `url` | 1 for the [catalogue](compliance.md) in use |
| `kubescape_hub_regolibrary_catalogue_loaded_timestamp_seconds` | | When it was loaded; absent for the bundled one |

All are gauges. Times are Unix seconds. A series is absent while the hub does not know
its value, for example vulnerabilities before the first scan.

## Scrape it

`/metrics` needs the hub token. In Prometheus, put the token in a file and point the
scrape config at it:

```yaml
scrape_configs:
  - job_name: kubescape-hub
    scheme: https
    static_configs:
      - targets: [hub.example.com]
    authorization:
      credentials_file: /etc/prometheus/hub-token
```

Once a minute is often enough. To open `/metrics` without the token, set
`config.metricsWithoutToken=true` in the chart, or `"metricsWithoutToken": true` in the
hub's config file. Several hub replicas report the same values.

## The dashboard

[deploy/grafana/kubescape-hub.json](../deploy/grafana/kubescape-hub.json) is a dashboard
on these metrics, for Grafana 10.4 or later. In Grafana, open **Dashboards**, **New**,
**Import**, upload the file and pick your Prometheus data source.

![Clusters](../deploy/grafana/clusters.png)
![Vulnerabilities](../deploy/grafana/vulnerabilities.png)
![Compliance](../deploy/grafana/compliance.png)
