/* Kubescape Hub UI — Compliance page. */

var complianceFilterNames = ["cluster", "namespace", "kind", "workload"];
var complianceFilters = { cluster: "", namespace: "", kind: "", workload: "" };
var complianceLoads = 0; // only the newest load may show its answer

function loadCompliance() {
  var load = ++complianceLoads;
  var filters = query(complianceFilters);
  Promise.all([
    api("GET", "api/v1/clusters"),
    api("GET", "api/v1/filters" + filters),
    api("GET", "api/v1/compliance" + filters)
  ]).then(function (answers) {
    if (load !== complianceLoads) return;
    setAsOf("compliance-asof", answers[0].items);
    complianceFilterNames.forEach(function (name) {
      fillSelect("#compliance-filter-" + name, answers[1][name + "s"], complianceFilters[name]);
    });
    showComplianceTable(answers[2].items, answers[0].items, complianceFilters);
  }).catch(function (err) {
    if (load !== complianceLoads) return;
    $("#compliance-table-wrap").innerHTML =
      '<p class="form-error">Cannot load compliance: ' + esc(err.message) + "</p>";
  });
}

function showComplianceTable(rows, clusters, filters) {
  var wrap = $("#compliance-table-wrap");
  if (rows.length === 0) {
    wrap.innerHTML = query(filters)
      ? '<p class="hint">No compliance data matches the current filters.</p>'
      : '<p class="hint">No configuration scans have reached the hub yet.</p>';
    return;
  }

  var clusterByName = {};
  clusters.forEach(function (cluster) { clusterByName[cluster.name] = cluster; });
  var frameworks = [];
  rows.forEach(function (row) {
    row.frameworks.forEach(function (framework) {
      if (frameworks.indexOf(framework.name) < 0) frameworks.push(framework.name);
    });
  });
  wrap.innerHTML = "<table><thead><tr><th>Cluster</th>" +
    frameworks.map(function (name) { return "<th>" + esc(name) + "</th>"; }).join("") +
    "<th>Data as of</th></tr></thead><tbody>" +
    rows.map(function (row) {
      var cluster = clusterByName[row.cluster];
      var scores = {};
      row.frameworks.forEach(function (framework) { scores[framework.name] = framework.score; });
      return "<tr><td><strong>" + esc(row.cluster) + "</strong>" +
        (cluster ? " " + statusBadge(cluster.status) : "") + "</td>" +
        frameworks.map(function (name) {
          var score = scores[name];
          return score === undefined
            ? '<td><div class="score-cell score-na">—</div></td>'
            : '<td><div class="score-cell ' + scoreCellClass(score) + '">' +
              esc(Number(score.toFixed(1))) + "%</div></td>";
        }).join("") +
        "<td>" + (cluster && cluster.dataAsOf
          ? esc(fmtAgo(cluster.dataAsOf)) + staleBadge(cluster)
          : "—") + "</td></tr>";
    }).join("") +
    "</tbody></table>";
}

function wireComplianceFilters() {
  complianceFilterNames.forEach(function (name) {
    $("#compliance-filter-" + name).addEventListener("change", function () {
      complianceFilters[name] = this.value;
      loadCompliance();
    });
  });
}

startPage({ render: loadCompliance, refresh: loadCompliance, wire: wireComplianceFilters });
