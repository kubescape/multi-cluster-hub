/* Kubescape Hub mockup — REST API explorer. Renders the OpenAPI endpoints,
 * lets the user "try" them against the mock store, and download the spec. */

/* ---- endpoint catalogue (drives both the list and the mock execution) ---- */

var API_ENDPOINTS = [
  {
    id: "clusters", method: "GET", path: "/api/v1/clusters",
    summary: "List member clusters with status, freshness and object counts.",
    params: [],
    exec: function () { return MockStore.getClusters(); }
  },
  {
    id: "vuln-summary", method: "GET", path: "/api/v1/vulnerabilities",
    summary: "Severity totals per cluster.",
    params: [{ name: "cluster", in: "query", example: "" }],
    exec: function (p) {
      var totals = {};
      MockStore.getVulnWorkloads().forEach(function (r) {
        if (p.cluster && r.cluster !== p.cluster) return;
        var t = totals[r.cluster] || (totals[r.cluster] = { critical: 0, high: 0, medium: 0, low: 0 });
        t.critical += r.critical; t.high += r.high; t.medium += r.medium; t.low += r.low;
      });
      return totals;
    }
  },
  {
    id: "vuln-workloads", method: "GET", path: "/api/v1/vulnerabilities/workloads",
    summary: "Per-workload vulnerability rows, filterable.",
    params: [
      { name: "cluster", in: "query", example: "" },
      { name: "namespace", in: "query", example: "" },
      { name: "severity", in: "query", example: "", hint: "critical|high|medium|low" }
    ],
    exec: function (p) {
      return MockStore.getVulnWorkloads().filter(function (r) {
        if (p.cluster && r.cluster !== p.cluster) return false;
        if (p.namespace && r.namespace !== p.namespace) return false;
        if (p.severity && !r[p.severity]) return false;
        return true;
      });
    }
  },
  {
    id: "compliance", method: "GET", path: "/api/v1/compliance",
    summary: "Configuration-scan framework scores per cluster.",
    params: [{ name: "cluster", in: "query", example: "" }],
    exec: function (p) {
      return MockStore.getCompliance().filter(function (r) {
        return !p.cluster || r.cluster === p.cluster;
      });
    }
  },
  {
    id: "workload", method: "GET", path: "/api/v1/workloads/{name}",
    summary: "One workload across all clusters.",
    params: [
      { name: "name", in: "path", example: "payments-api" },
      { name: "cluster", in: "query", example: "" },
      { name: "namespace", in: "query", example: "" }
    ],
    exec: function (p) {
      var rows = MockStore.getWorkloadInstances(p.name || "").filter(function (i) {
        if (p.cluster && i.cluster !== p.cluster) return false;
        if (p.namespace && i.namespace !== p.namespace) return false;
        return true;
      });
      return rows.length ? rows : { error: "workload not found", status: 404 };
    }
  },
  {
    id: "raw", method: "GET", path: "/api/v1/raw/{cluster}/{kind}/{namespace}/{name}",
    summary: "Full raw object, as stored (JSON) or converted to YAML.",
    params: [
      { name: "cluster", in: "path", example: "prod-us-east" },
      { name: "kind", in: "path", example: "VulnerabilityManifestSummary",
        hint: "VulnerabilityManifestSummary|ConfigurationScanSummary|SBOMSummary|Workload" },
      { name: "namespace", in: "path", example: "payments" },
      { name: "name", in: "path", example: "deployment-payments-api" },
      { name: "format", in: "query", example: "yaml", hint: "json|yaml" }
    ],
    exec: function (p) {
      var cl = MockStore.getCluster(p.cluster);
      if (!cl) return { error: "cluster not found", status: 404 };
      if (!RAW_BUILDERS[p.kind]) return { error: "unknown kind", status: 404 };
      if (cl.syncedKinds.indexOf(p.kind) < 0) return { error: "kind not synced by this cluster", status: 404 };
      var hit = null;
      MockStore.getVulnWorkloads().forEach(function (i) {
        if (i.cluster !== p.cluster || i.namespace !== p.namespace) return;
        var obj = buildRawObject(p.kind, i);
        if (obj && obj.metadata.name === p.name) hit = obj;
      });
      if (!hit) return { error: "object not found", status: 404 };
      return p.format === "json" ? hit : toYaml(hit);
    }
  },
  {
    id: "settings", method: "GET", path: "/api/v1/settings",
    summary: "Hub settings (external address, token info).",
    params: [],
    exec: function () { return MockStore.getSettings(); }
  },
  {
    id: "metrics", method: "GET", path: "/metrics",
    summary: "Prometheus metrics: per-cluster severity counts, scores, freshness.",
    params: [],
    exec: function () {
      var lines = ["# HELP kubescape_hub_vulnerabilities Severity counts per cluster",
        "# TYPE kubescape_hub_vulnerabilities gauge"];
      var ep = API_ENDPOINTS.filter(function (e) { return e.id === "vuln-summary"; })[0];
      var totals = ep.exec({});
      Object.keys(totals).forEach(function (c) {
        ["critical", "high", "medium", "low"].forEach(function (sev) {
          lines.push('kubescape_hub_vulnerabilities{cluster="' + c + '",severity="' + sev + '"} ' + totals[c][sev]);
        });
      });
      return lines.join("\n");
    }
  },
  {
    id: "openapi", method: "GET", path: "/api/v1/openapi.yaml",
    summary: "This OpenAPI specification.",
    params: [],
    exec: function () { return OPENAPI_YAML; }
  }
];

/* ---- the spec itself, served at /api/v1/openapi.yaml ---- */

var OPENAPI_YAML = [
  "openapi: 3.0.3",
  "info:",
  "  title: Kubescape Hub REST API",
  "  description: Read-only multi-cluster data plane for Kubescape.",
  "  version: 0.1.0",
  "paths:"
].concat(API_ENDPOINTS.filter(function (e) { return e.id !== "metrics"; }).map(function (e) {
  var y = "  " + e.path.replace(/\{[^}]+\}/g, function (m) { return m; }) + ":\n" +
    "    get:\n" +
    "      summary: " + e.summary + "\n";
  if (e.params.length) {
    y += "      parameters:\n" + e.params.map(function (p) {
      return "        - name: " + p.name + "\n" +
        "          in: " + p.in + "\n" +
        "          required: " + (p.in === "path") + "\n" +
        "          schema: { type: string }";
    }).join("\n") + "\n";
  }
  y += "      responses:\n        \"200\":\n          description: OK";
  return y;
})).join("\n") + "\n";

/* ---- rendering ---- */

var selectedEndpoint = null;

function renderApiExplorer() {
  setAsOf("api-asof");
  var list = $("#api-endpoint-list");
  list.innerHTML = API_ENDPOINTS.map(function (e) {
    return '<div class="endpoint-row' + (selectedEndpoint === e.id ? " active" : "") +
      '" data-endpoint="' + e.id + '">' +
      '<span class="method">' + e.method + "</span>" +
      "<code>" + esc(e.path) + "</code>" +
      '<span class="ep-summary">' + esc(e.summary) + "</span></div>";
  }).join("");

  $all("[data-endpoint]").forEach(function (row) {
    row.addEventListener("click", function () {
      selectedEndpoint = row.getAttribute("data-endpoint");
      renderApiExplorer();
    });
  });

  if (!selectedEndpoint) selectedEndpoint = API_ENDPOINTS[0].id;
  renderEndpointDetail();
}

function renderEndpointDetail() {
  var e = API_ENDPOINTS.filter(function (x) { return x.id === selectedEndpoint; })[0];
  var d = $("#api-endpoint-detail");
  if (!e) { d.innerHTML = ""; return; }

  d.innerHTML =
    "<h2><span class=\"method\">" + e.method + "</span> <code>" + esc(e.path) + "</code></h2>" +
    '<p class="hint">' + esc(e.summary) + "</p>" +
    (e.params.length
      ? '<div class="api-params">' + e.params.map(function (p) {
          return "<label>" + esc(p.name) + " <small>(" + p.in +
            (p.hint ? ", " + esc(p.hint) : "") + ")</small>" +
            '<input type="text" data-param="' + esc(p.name) + '" value="' + esc(p.example) + '"></label>';
        }).join("") + "</div>"
      : "") +
    '<div class="modal-actions" style="justify-content:flex-start">' +
    '<button class="btn btn-primary" id="api-send">Send request</button></div>' +
    '<pre class="helm-cmd raw-yaml hidden" id="api-response"></pre>';

  $("#api-send").addEventListener("click", function () {
    var params = {};
    $all("#api-endpoint-detail [data-param]").forEach(function (inp) {
      params[inp.getAttribute("data-param")] = inp.value.trim();
    });
    var out = e.exec(params);
    var body = typeof out === "string" ? out : JSON.stringify(out, null, 2);
    var status = (out && out.status === 404) ? "404 Not Found" : "200 OK";
    var resp = $("#api-response");
    resp.textContent = "HTTP " + status + "\n\n" + body;
    resp.classList.remove("hidden");
  });
}

/* register the route at eval time — app.js routes on DOMContentLoaded right after */
routes.api = renderApiExplorer;

function wireApiExplorer() {
  $("#api-copy-spec").addEventListener("click", function () {
    copyText(OPENAPI_YAML);
    this.textContent = "Copied!";
    var btn = this;
    setTimeout(function () { btn.textContent = "Copy OpenAPI YAML"; }, 1500);
  });
  $("#api-download-spec").setAttribute("href",
    "data:application/yaml;charset=utf-8," + encodeURIComponent(OPENAPI_YAML));
}

document.addEventListener("DOMContentLoaded", wireApiExplorer);
