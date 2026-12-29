/* Kubescape Multi-Cluster Hub UI — Vulnerabilities page. */

var vulnFilters = { cluster: "", namespace: "", kind: "", workload: "", container: "" };
var vulnSeverity = ""; // filters only the rows of the table
var vulnLoads = 0; // only the newest load may show its answer

/* The hub filters and adds up. The page only shows its answers. */
function renderVulnerabilities() {
  var load = ++vulnLoads;
  var filters = query(vulnFilters);
  Promise.all([
    api("GET", "api/v1/clusters"),
    api("GET", "api/v1/filters" + filters),
    api("GET", "api/v1/vulnerabilities" + filters),
    api("GET", "api/v1/vulnerabilities/workloads" + query(Object.assign({ severity: vulnSeverity }, vulnFilters)))
  ]).then(function (answers) {
    if (load !== vulnLoads) return;
    var clusters = {};
    answers[0].items.forEach(function (c) { clusters[c.name] = c; });
    setAsOf("vuln-asof", answers[0].items);
    filterNames.forEach(function (name) {
      fillSelect("#vuln-filter-" + name, answers[1][name + "s"], vulnFilters[name]);
    });
    showVulnCards(answers[2].items, clusters);
    showVulnTable(answers[3].items, clusters);
  }).catch(function (err) {
    if (load !== vulnLoads) return;
    $("#vuln-cluster-cards").innerHTML = "";
    $("#vuln-table-wrap").innerHTML =
      '<p class="form-error">Cannot load the vulnerabilities: ' + esc(err.message) + "</p>";
  });
}

function showVulnCards(totals, clusters) {
  $("#vuln-cluster-cards").innerHTML = totals.map(function (t) {
    var asOf = clusters[t.cluster] && clusters[t.cluster].dataAsOf;
    return '<div class="card"><h3>' + esc(t.cluster) + staleBadge(clusters[t.cluster]) + "</h3>" +
      '<div class="sev-line">' +
      severities.map(function (s) { return countsPill(s, t[s]); }).join("") + "</div>" +
      (asOf ? '<div class="card-sub">data as of ' + esc(fmtAgo(asOf)) + "</div>" : "") + "</div>";
  }).join("");
}

function showVulnTable(rows, clusters) {
  var html;
  if (rows.length === 0) {
    html = query(vulnFilters) || vulnSeverity
      ? '<p class="hint">No workloads match the current filters.</p>'
      : '<p class="hint">No vulnerability scans have reached the hub yet.</p>';
  } else {
    html = "<table><thead><tr>" +
      "<th>Workload</th><th>Kind</th><th>Cluster</th><th>Namespace</th><th>Container</th>" +
      severities.map(function (s) { return "<th>" + s + "</th>"; }).join("") +
      "</tr></thead><tbody>" +
      rows.map(function (r) {
        var cl = clusters[r.cluster];
        return '<tr class="clickable" data-workload="' + esc(r.workload) + '" title="Open workload detail">' +
          "<td><strong>" + esc(r.workload) + "</strong></td>" +
          "<td>" + esc(r.kind) + "</td>" +
          "<td>" + esc(r.cluster) + staleBadge(cl) + "</td>" +
          "<td>" + esc(r.namespace) + "</td>" +
          '<td title="' + esc(r.image) + '">' + esc(r.container) + "</td>" +
          severities.map(function (s) { return "<td>" + countsPill(s, r[s]) + "</td>"; }).join("") +
          "</tr>";
      }).join("") +
      "</tbody></table>";
  }
  $("#vuln-table-wrap").innerHTML = html;

  $all("#vuln-table-wrap tr.clickable").forEach(function (tr) {
    tr.addEventListener("click", function () {
      location.href = "workload.html" + query({ name: tr.getAttribute("data-workload") });
    });
  });
}

function wireVulnFilters() {
  filterNames.forEach(function (name) {
    $("#vuln-filter-" + name).addEventListener("change", function () {
      vulnFilters[name] = this.value; renderVulnerabilities();
    });
  });
  $("#vuln-filter-severity").addEventListener("change", function () {
    vulnSeverity = this.value; renderVulnerabilities();
  });
}

startPage({ render: renderVulnerabilities, refresh: renderVulnerabilities, wire: wireVulnFilters });
