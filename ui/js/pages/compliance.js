/* Kubescape Multi-Cluster Hub UI — Compliance page. */

var complianceFilterNames = ["cluster", "namespace", "kind", "workload"];
var complianceFilters = { cluster: "", namespace: "", kind: "", workload: "" };
var complianceLoads = 0; // only the newest load may show its answer

/* The frameworks the user picked, which the API then scores alone. Empty means all of them.
 * This browser remembers the pick for the hub at this path. */
var shownFrameworksKey = "kubescape-hub.frameworks:" + location.pathname.replace(/[^/]*$/, "");
var shownFrameworks = [];

function loadShownFrameworks() {
  try { shownFrameworks = JSON.parse(localStorage.getItem(shownFrameworksKey)) || []; } catch (e) { shownFrameworks = []; }
}

function saveShownFrameworks() {
  try { localStorage.setItem(shownFrameworksKey, JSON.stringify(shownFrameworks)); } catch (e) { /* storage is blocked */ }
}

/* The query of the filters and of the picked frameworks. */
function complianceQuery() {
  var filters = query(complianceFilters);
  var frameworks = shownFrameworks.map(function (name) { return "framework=" + encodeURIComponent(name); }).join("&");
  return frameworks ? filters + (filters ? "&" : "?") + frameworks : filters;
}

function loadCompliance() {
  var load = ++complianceLoads;
  Promise.all([
    api("GET", "api/v1/clusters"),
    api("GET", "api/v1/filters" + query(complianceFilters)),
    api("GET", "api/v1/compliance" + complianceQuery()),
    api("GET", "api/v1/frameworks")
  ]).then(function (answers) {
    if (load !== complianceLoads) return;
    var names = answers[3].items.map(function (f) { return f.name; });
    var custom = {};
    answers[3].items.forEach(function (f) { if (f.custom) custom[f.name] = true; });
    var kept = shownFrameworks.filter(function (name) { return names.indexOf(name) >= 0; });
    if (kept.length !== shownFrameworks.length) {
      // A picked framework is gone from the hub: drop it and ask again.
      shownFrameworks = kept;
      saveShownFrameworks();
      loadCompliance();
      return;
    }
    setAsOf("compliance-asof", answers[0].items);
    complianceFilterNames.forEach(function (name) {
      fillSelect("#compliance-filter-" + name, answers[1][name + "s"], complianceFilters[name]);
    });
    showFrameworkPicker(names, custom);
    showComplianceTable(answers[2].items, answers[0].items, complianceQuery());
  }).catch(function (err) {
    if (load !== complianceLoads) return;
    $("#compliance-table-wrap").innerHTML =
      '<p class="form-error">Cannot load compliance: ' + esc(err.message) + "</p>";
  });
}

function showFrameworkPicker(names, custom) {
  $("#framework-picker-summary").textContent = shownFrameworks.length
    ? shownFrameworks.length + " of " + names.length + " frameworks"
    : "All frameworks";
  $("#framework-picker-list").innerHTML = names.map(function (name) {
    var checked = !shownFrameworks.length || shownFrameworks.indexOf(name) >= 0;
    return '<label><input type="checkbox" value="' + esc(name) + '"' +
      (checked ? " checked" : "") + "> " + esc(name) + (custom[name] ? " " + customBadge() : "") + "</label>";
  }).join("");
}

function showComplianceTable(rows, clusters, filtered) {
  var wrap = $("#compliance-table-wrap");
  if (rows.length === 0) {
    wrap.innerHTML = filtered
      ? '<p class="hint">No compliance data matches the current filters.</p>'
      : '<p class="hint">No configuration scans have reached the hub yet.</p>';
    return;
  }

  var clusterByName = {};
  clusters.forEach(function (cluster) { clusterByName[cluster.name] = cluster; });
  var frameworks = [];
  var custom = {};
  rows.forEach(function (row) {
    row.frameworks.forEach(function (framework) {
      if (frameworks.indexOf(framework.name) < 0) frameworks.push(framework.name);
      if (framework.custom) custom[framework.name] = true;
    });
  });
  wrap.innerHTML = "<table><thead><tr><th>Cluster</th>" +
    frameworks.map(function (name) {
      return "<th>" + esc(name) + (custom[name] ? " " + customBadge() : "") + "</th>";
    }).join("") +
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
            : '<td><div class="score-cell ' + scoreCellClass(score) + '">' + esc(fmtScore(score)) + "</div></td>";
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

  /* Every box ticked means all frameworks, so a new framework shows too. At least one stays ticked. */
  $("#framework-picker-list").addEventListener("change", function (ev) {
    var boxes = $all("#framework-picker-list input");
    var picked = boxes.filter(function (b) { return b.checked; }).map(function (b) { return b.value; });
    if (picked.length === 0) { ev.target.checked = true; return; }
    shownFrameworks = picked.length === boxes.length ? [] : picked;
    saveShownFrameworks();
    loadCompliance();
  });
  $("#framework-picker-all").addEventListener("click", function () {
    shownFrameworks = [];
    saveShownFrameworks();
    loadCompliance();
  });
  /* The list closes on a click elsewhere, like a select. */
  document.addEventListener("click", function (ev) {
    var picker = $("#framework-picker");
    if (picker.open && !picker.contains(ev.target)) picker.open = false;
  });
}

loadShownFrameworks();
startPage({ render: loadCompliance, refresh: loadCompliance, wire: wireComplianceFilters });
