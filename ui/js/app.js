/* Kubescape Hub UI — app logic. Vanilla JS, hash-based routing.
 * Clusters, Vulnerabilities and Settings use the hub API. The other pages still show sample data. */

/* ============ small utils ============ */

function $(sel) { return document.querySelector(sel); }
function $all(sel) { return Array.prototype.slice.call(document.querySelectorAll(sel)); }

function esc(s) {
  return String(s).replace(/[&<>"']/g, function (ch) {
    return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[ch];
  });
}

function fmtTime(iso) {
  if (!iso) return "—";
  var d = new Date(iso);
  return d.toLocaleString(undefined, {
    year: "numeric", month: "short", day: "numeric",
    hour: "2-digit", minute: "2-digit"
  });
}

function fmtAgo(iso) {
  if (!iso) return "never";
  var mins = Math.round((Date.now() - new Date(iso).getTime()) / 60000);
  if (mins < 1) return "just now";
  if (mins < 60) return mins + " min ago";
  var hrs = Math.round(mins / 60);
  if (hrs < 24) return hrs + " h ago";
  return Math.round(hrs / 24) + " d ago";
}

function isStaleData(iso) {
  if (!iso) return true;
  return Date.now() - new Date(iso).getTime() > 60 * 60 * 1000; // > 1 hour old
}

function sevPill(cls, n) {
  var c = n > 0 ? "sev sev-" + cls : "sev sev-zero";
  return '<span class="' + c + '" title="' + cls + '">' + n + "</span>";
}

function statusBadge(status) {
  return '<span class="badge badge-' + esc(status.toLowerCase()) + '">' + esc(status) + "</span>";
}

function staleBadge(iso) {
  return isStaleData(iso) ? '<span class="badge badge-stale-data">stale data</span>' : "";
}

function copyText(text) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    navigator.clipboard.writeText(text).catch(function () { copyFallback(text); });
  } else {
    copyFallback(text);
  }
}
function copyFallback(text) {
  // execCommand fallback for file:// where the async clipboard API may be unavailable
  var ta = document.createElement("textarea");
  ta.value = text;
  ta.style.position = "fixed";
  ta.style.opacity = "0";
  document.body.appendChild(ta);
  ta.select();
  try { document.execCommand("copy"); } catch (e) { /* mockup: ignore */ }
  document.body.removeChild(ta);
}

/* Shows the newest dataAsOf of the clusters. Sample-data pages pass no clusters. */
function setAsOf(elId, clusters) {
  var latest = null;
  (clusters || MockStore.getClusters()).forEach(function (c) {
    if (c.dataAsOf && (!latest || c.dataAsOf > latest)) latest = c.dataAsOf;
  });
  $("#" + elId).innerHTML = latest
    ? "data as of " + esc(fmtTime(latest)) + " (" + esc(fmtAgo(latest)) + ")" + staleBadge(latest)
    : "no data received yet";
}

function showError(sel, message) {
  var el = $(sel);
  el.textContent = message;
  el.classList.toggle("hidden", !message);
}

/* ============ hub API ============ */

/* Paths are relative, so the UI also works when the hub is under a path prefix. */
function api(method, path, body) {
  var options = { method: method, headers: {} };
  if (body !== undefined) {
    options.headers["Content-Type"] = "application/json";
    options.body = JSON.stringify(body);
  }
  return fetch(path, options).then(function (response) {
    return response.text().then(function (text) {
      var data = null;
      try { data = JSON.parse(text); } catch (e) { /* an error page of a gateway */ }
      if (!response.ok) {
        throw new Error(data && data.error ? data.error : "the hub answered " + response.status);
      }
      return data;
    });
  }, function () {
    throw new Error("cannot reach the hub");
  });
}

/* ============ routing ============ */

var routes = {
  clusters: renderClusters,
  vulnerabilities: renderVulnerabilities,
  compliance: renderCompliance,
  workloads: renderWorkloadDetail,
  settings: renderSettings
};

var currentPage = null;

function route() {
  var hash = location.hash || "#/clusters";
  hash = hash.replace(/%2F/gi, "/"); // tolerate proxies that encode slashes
  var parts = hash.replace(/^#\//, "").split("/"); // e.g. ["workloads", "nginx-frontend"]
  var page = routes[parts[0]] ? parts[0] : "clusters";
  var arg = parts[1] ? decodeURIComponent(parts[1]) : null;

  currentPage = page;
  $("#toolbar").classList.toggle("invisible", !refreshers[page]);
  $all(".page").forEach(function (p) { p.classList.add("hidden"); });
  $("#page-" + page).classList.remove("hidden");

  $all("[data-nav]").forEach(function (a) {
    a.classList.toggle("active", a.getAttribute("data-nav") === page);
  });

  routes[page](arg);
}

/* ============ refresh ============ */

/* How each page that uses the hub API loads its data again. Sample-data pages have none. */
var refreshers = {
  clusters: renderClusters,
  vulnerabilities: renderVulnerabilities,
  settings: loadSettingsAsOf // not the form: a refresh must not undo what the user types
};

var refreshKey = "kubescape-hub.refreshSeconds";
var refreshTimer = null;

function refreshPage() {
  if (refreshers[currentPage]) refreshers[currentPage]();
}

function setAutoRefresh(seconds) {
  clearInterval(refreshTimer);
  refreshTimer = seconds > 0 ? setInterval(refreshPage, seconds * 1000) : null;
  $("#refresh-label").classList.toggle("on", seconds > 0);
}

function wireRefresh() {
  var select = $("#refresh-interval");
  try { select.value = localStorage.getItem(refreshKey); } catch (e) { /* storage is blocked */ }
  if (!select.value) select.value = "0"; // nothing stored, or not one of the options
  setAutoRefresh(Number(select.value));

  select.addEventListener("change", function () {
    try { localStorage.setItem(refreshKey, select.value); } catch (e) { /* storage is blocked */ }
    setAutoRefresh(Number(select.value));
  });
  $("#refresh-now").addEventListener("click", refreshPage);
}

/* ============ Clusters page ============ */

function renderClusters() {
  api("GET", "api/v1/clusters").then(function (data) {
    showClusters(data.items);
  }).catch(function (err) {
    $("#clusters-empty").classList.add("hidden");
    $("#clusters-table-wrap").innerHTML =
      '<p class="form-error">Cannot load the clusters: ' + esc(err.message) + "</p>";
  });
}

function showClusters(clusters) {
  setAsOf("clusters-asof", clusters);
  var wrap = $("#clusters-table-wrap");
  var empty = $("#clusters-empty");

  if (clusters.length === 0) {
    wrap.innerHTML = "";
    empty.classList.remove("hidden");
    return;
  }
  empty.classList.add("hidden");

  var rows = clusters.map(function (c) {
    return "<tr>" +
      "<td><strong>" + esc(c.name) + "</strong></td>" +
      "<td>" + statusBadge(c.status) + "</td>" +
      "<td title='" + esc(fmtTime(c.lastSeen)) + "'>" + esc(fmtAgo(c.lastSeen)) + "</td>" +
      (c.dataAsOf
        ? "<td title='" + esc(fmtTime(c.dataAsOf)) + "'>" + esc(fmtAgo(c.dataAsOf)) + staleBadge(c.dataAsOf) + "</td>"
        : "<td>—</td>") +
      "<td>" + c.objectCount.toLocaleString() + "</td>" +
      kindsCell(c.syncedKinds) +
      '<td><button class="btn-link" disabled title="Not available yet">Remove</button></td>' +
      "</tr>";
  }).join("");

  wrap.innerHTML =
    "<table><thead><tr>" +
    "<th>Cluster</th><th>Status</th><th>Last seen</th><th>Data as of</th>" +
    "<th>Objects</th><th>Synced kinds</th><th></th>" +
    "</tr></thead><tbody>" + rows + "</tbody></table>";
}

/* The cell shows how many kinds a cluster synced. Its tooltip lists them with their object counts. */
function kindsCell(kinds) {
  if (kinds.length === 0) return '<td class="kinds">—</td>';
  var list = kinds.map(function (k) {
    return k.resource + (k.group ? "." + k.group : "") + ": " + k.objects.toLocaleString();
  }).join("\n");
  return '<td class="kinds" title="' + esc(list) + '">' +
    kinds.length + (kinds.length === 1 ? " kind" : " kinds") + "</td>";
}

/* ---- Add cluster dialog ---- */

function openAddDialog() {
  $("#add-name-input").value = "";
  $("#add-address-input").value = "";
  api("GET", "api/v1/settings").then(function (settings) {
    showAddStep(settings.externalAddress ? "name" : "address");
  }, function (err) {
    showAddStep("name");
    showError("#add-error", err.message);
  }).then(function () {
    $("#modal-add").classList.remove("hidden");
  });
}

function showAddStep(step) {
  showError("#add-error", "");
  ["address", "name", "creds"].forEach(function (s) {
    $("#add-step-" + s).classList.toggle("hidden", s !== step);
  });
}

/* Runs one request of the dialog. The button is off meanwhile, so a double click sends one. */
function addDialogRequest(btn, request, done) {
  btn.disabled = true;
  request.then(done, function (err) {
    showError("#add-error", err.message);
  }).then(function () {
    btn.disabled = false;
  });
}

function wireAddDialog() {
  $("#btn-add-cluster").addEventListener("click", openAddDialog);
  $("#btn-add-cluster-empty").addEventListener("click", openAddDialog);

  $("#add-address-save").addEventListener("click", function () {
    var addr = $("#add-address-input").value.trim();
    if (!addr) { $("#add-address-input").focus(); return; }
    addDialogRequest(this, api("PUT", "api/v1/settings", { externalAddress: addr }), function () {
      showAddStep("name");
    });
  });

  $("#add-name-next").addEventListener("click", function () {
    var name = $("#add-name-input").value.trim();
    if (!name) { $("#add-name-input").focus(); return; }
    addDialogRequest(this, api("POST", "api/v1/clusters", { name: name }), function (added) {
      $("#add-creds-name").textContent = added.cluster.name;
      $("#add-cred-account").textContent = added.credentials.account;
      $("#add-cred-key").textContent = added.credentials.accessKey;
      $("#add-helm-cmd").textContent = added.helmCommand;
      showAddStep("creds");
      renderClusters();
    });
  });

  $("#add-copy-cmd").addEventListener("click", function () {
    copyText($("#add-helm-cmd").textContent);
    var btn = $("#add-copy-cmd");
    btn.textContent = "Copied!";
    setTimeout(function () { btn.textContent = "Copy command"; }, 1500);
  });
}

/* ---- shared modal close handling ---- */

function wireModals() {
  $all("[data-close-modal]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      btn.closest(".modal-backdrop").classList.add("hidden");
    });
  });
  $all(".modal-backdrop").forEach(function (bd) {
    bd.addEventListener("click", function (ev) {
      if (ev.target === bd) bd.classList.add("hidden");
    });
  });
}

/* ============ Vulnerabilities page ============ */

var severities = ["critical", "high", "medium", "low", "negligible", "unknown"];
var vulnFilters = { cluster: "", namespace: "", severity: "" };
var vulnClusters = {}; // the clusters of the last answer, by name
var vulnLoads = 0; // only the newest load may show its answer

/* Shows the counts of one severity as "all / relevant". */
function countsPill(severity, counts) {
  var cls = counts.all > 0 ? "sev sev-" + severity : "sev sev-zero";
  return '<span class="' + cls + '" title="' + severity + ": " + counts.all + " in all, " +
    counts.relevant + ' relevant">' + counts.all + " / " + counts.relevant + "</span>";
}

function renderVulnerabilities() {
  Promise.all([
    api("GET", "api/v1/clusters"),
    api("GET", "api/v1/vulnerabilities"),
    api("GET", "api/v1/vulnerabilities/workloads")
  ]).then(function (answers) {
    showVulnerabilities(answers[0].items, answers[1].items, answers[2].items);
  }).catch(function (err) {
    $("#vuln-cluster-cards").innerHTML = "";
    $("#vuln-table-wrap").innerHTML =
      '<p class="form-error">Cannot load the vulnerabilities: ' + esc(err.message) + "</p>";
  });
}

function showVulnerabilities(clusters, totals, rows) {
  setAsOf("vuln-asof", clusters);
  vulnRows = rows;
  vulnClusters = {};
  clusters.forEach(function (c) { vulnClusters[c.name] = c; });
  var totalOf = {};
  totals.forEach(function (t) { totalOf[t.cluster] = t; });

  $("#vuln-cluster-cards").innerHTML = clusters.map(function (c) {
    var total = totalOf[c.name];
    return '<div class="card"><h3>' + esc(c.name) + (c.dataAsOf ? staleBadge(c.dataAsOf) : "") + "</h3>" +
      (total
        ? '<div class="sev-line">' +
          severities.map(function (s) { return countsPill(s, total[s]); }).join("") + "</div>"
        : '<div class="card-sub">no vulnerability scans synced</div>') +
      '<div class="card-sub">' +
      (c.dataAsOf ? "data as of " + esc(fmtAgo(c.dataAsOf)) : "no data received yet") + "</div></div>";
  }).join("");

  var namespaces = [];
  rows.forEach(function (r) { if (namespaces.indexOf(r.namespace) < 0) namespaces.push(r.namespace); });
  vulnFilters.cluster = fillSelect("#vuln-filter-cluster",
    clusters.map(function (c) { return c.name; }), vulnFilters.cluster);
  vulnFilters.namespace = fillSelect("#vuln-filter-namespace", namespaces.sort(), vulnFilters.namespace);
  $("#vuln-filter-severity").value = vulnFilters.severity;

  renderVulnTable();
}

/* Fills a select and returns its value: current, or "" when current is no longer an option. */
function fillSelect(sel, values, current) {
  var el = $(sel);
  var allLabel = el.options[0].textContent;
  el.innerHTML = '<option value="">' + esc(allLabel) + "</option>" +
    values.map(function (v) { return '<option value="' + esc(v) + '">' + esc(v) + "</option>"; }).join("");
  el.value = values.indexOf(current) < 0 ? "" : current;
  return el.value;
}

function renderVulnTable() {
  var rows = vulnRows.filter(function (r) {
    if (vulnFilters.cluster && r.cluster !== vulnFilters.cluster) return false;
    if (vulnFilters.namespace && r.namespace !== vulnFilters.namespace) return false;
    if (vulnFilters.severity && r[vulnFilters.severity].all === 0) return false;
    return true;
  });

  var html;
  if (vulnRows.length === 0) {
    html = '<p class="hint">No vulnerability scans have reached the hub yet.</p>';
  } else if (rows.length === 0) {
    html = '<p class="hint">No workloads match the current filters.</p>';
  } else {
    html = "<table><thead><tr>" +
      "<th>Workload</th><th>Kind</th><th>Cluster</th><th>Namespace</th><th>Container</th>" +
      severities.map(function (s) { return "<th>" + s + "</th>"; }).join("") +
      "</tr></thead><tbody>" +
      rows.map(function (r) {
        var cl = vulnClusters[r.cluster];
        return '<tr class="clickable" data-workload="' + esc(r.workload) + '" title="Open workload detail">' +
          "<td><strong>" + esc(r.workload) + "</strong></td>" +
          "<td>" + esc(r.kind) + "</td>" +
          "<td>" + esc(r.cluster) + (cl && cl.dataAsOf ? staleBadge(cl.dataAsOf) : "") + "</td>" +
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
      location.hash = "#/workloads/" + encodeURIComponent(tr.getAttribute("data-workload"));
    });
  });
}

function wireVulnFilters() {
  $("#vuln-filter-cluster").addEventListener("change", function () {
    vulnFilters.cluster = this.value; renderVulnTable();
  });
  $("#vuln-filter-namespace").addEventListener("change", function () {
    vulnFilters.namespace = this.value; renderVulnTable();
  });
  $("#vuln-filter-severity").addEventListener("change", function () {
    vulnFilters.severity = this.value; renderVulnTable();
  });
}

/* ============ Compliance page ============ */

function scoreCellClass(score) {
  if (score === null || score === undefined) return "score-na";
  if (score >= 80) return "score-good";
  if (score >= 60) return "score-mid";
  return "score-bad";
}

function renderCompliance() {
  setAsOf("compliance-asof");
  var data = MockStore.getCompliance();
  var frameworks = ["NSA", "MITRE", "CIS"];

  var html = "<table><thead><tr><th>Cluster</th>" +
    frameworks.map(function (f) { return "<th>" + f + "</th>"; }).join("") +
    "<th>Data as of</th></tr></thead><tbody>" +
    data.map(function (row) {
      var cl = MockStore.getCluster(row.cluster);
      return "<tr><td><strong>" + esc(row.cluster) + "</strong>" +
        (cl ? " " + statusBadge(cl.status) : "") + "</td>" +
        frameworks.map(function (f) {
          var s = row.frameworks[f];
          return s === undefined
            ? '<td><div class="score-cell score-na">—</div></td>'
            : '<td><div class="score-cell ' + scoreCellClass(s) + '">' + s + "%</div></td>";
        }).join("") +
        "<td>" + (cl ? esc(fmtAgo(cl.dataAsOf)) + staleBadge(cl.dataAsOf) : "—") + "</td>" +
        "</tr>";
    }).join("") +
    "</tbody></table>";

  $("#compliance-table-wrap").innerHTML = html;
}

/* ============ Workload detail page ============ */

var selectedWorkload = null;
var wlFilters = { cluster: "", namespace: "" };

function renderWorkloadDetail(arg) {
  setAsOf("workload-asof");
  var names = MockStore.getWorkloadNames();
  if (arg && names.indexOf(arg) >= 0) selectedWorkload = arg;
  if (!selectedWorkload || names.indexOf(selectedWorkload) < 0) selectedWorkload = names[0] || null;

  fillSelect("#workload-filter-cluster",
    MockStore.getClusters().map(function (c) { return c.name; }), wlFilters.cluster);
  var namespaces = [];
  MockStore.getVulnWorkloads().forEach(function (r) {
    if (namespaces.indexOf(r.namespace) < 0) namespaces.push(r.namespace);
  });
  fillSelect("#workload-filter-namespace", namespaces.sort(), wlFilters.namespace);

  var sel = $("#workload-select");
  sel.innerHTML = names.map(function (n) {
    return '<option value="' + esc(n) + '">' + esc(n) + "</option>";
  }).join("");
  if (selectedWorkload) sel.value = selectedWorkload;

  var wrap = $("#workload-detail-wrap");
  if (!selectedWorkload) {
    wrap.innerHTML = '<p class="hint">No workload data available.</p>';
    return;
  }

  var instances = MockStore.getWorkloadInstances(selectedWorkload).filter(function (i) {
    if (wlFilters.cluster && i.cluster !== wlFilters.cluster) return false;
    if (wlFilters.namespace && i.namespace !== wlFilters.namespace) return false;
    return true;
  });
  if (instances.length === 0) {
    wrap.innerHTML = '<p class="hint">No instances of <strong>' + esc(selectedWorkload) +
      "</strong> match the current filters.</p>";
    return;
  }
  var images = [];
  instances.forEach(function (i) { if (images.indexOf(i.image) < 0) images.push(i.image); });

  var intro =
    '<div class="panel"><h2>' + esc(selectedWorkload) + "</h2>" +
    '<p class="hint">Deployed in ' + instances.length + " cluster" +
    (instances.length === 1 ? "" : "s") + " · " +
    (images.length === 1
      ? "same image everywhere: <code>" + esc(images[0]) + "</code>"
      : images.length + " different image versions across the fleet") +
    "</p></div>";

  var cards = instances.map(function (i) {
    var cl = MockStore.getCluster(i.cluster);
    var score = MockStore.getWorkloadComplianceScore(selectedWorkload, i.cluster);
    return '<div class="card workload-card">' +
      "<h3>" + esc(i.cluster) + " " + (cl ? statusBadge(cl.status) : "") + "</h3>" +
      '<div class="meta">' + esc(i.kind) + " · ns: " + esc(i.namespace) +
      "<br>image: <code>" + esc(i.image) + "</code></div>" +
      '<div class="sev-line">' +
      sevPill("critical", i.critical) + sevPill("high", i.high) +
      sevPill("medium", i.medium) + sevPill("low", i.low) +
      "</div>" +
      '<div class="score-line">Compliance: ' +
      (score === null
        ? '<span class="score-cell score-na">n/a</span>'
        : '<span class="score-cell ' + scoreCellClass(score) + '">' + score + "%</span>") +
      "</div>" +
      '<div class="card-sub">data as of ' +
      (cl ? esc(fmtAgo(cl.dataAsOf)) + staleBadge(cl.dataAsOf) : "—") + "</div>" +
      '<div class="card-sub raw-row">Raw: <select class="raw-kind">' +
      (cl ? cl.syncedKinds : []).map(function (k) {
        return '<option value="' + esc(k) + '">' + esc(k) + "</option>";
      }).join("") +
      '</select> <button class="btn-link" data-raw-cluster="' + esc(i.cluster) +
      '" data-raw-ns="' + esc(i.namespace) + '">View YAML</button></div>' +
      "</div>";
  }).join("");

  wrap.innerHTML = intro + '<div class="workload-clusters">' + cards + "</div>";

  $all("[data-raw-cluster]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var kind = btn.parentElement.querySelector(".raw-kind").value;
      openRawModal(btn.getAttribute("data-raw-cluster"), btn.getAttribute("data-raw-ns"), selectedWorkload, kind);
    });
  });
}

/* ---- raw object dialog ---- */

function toYaml(v, ind) {
  ind = ind || "";
  if (Array.isArray(v)) {
    return v.map(function (item) {
      if (item && typeof item === "object") {
        var lines = toYaml(item, ind + "  ").split("\n");
        lines[0] = ind + "- " + lines[0].slice(ind.length + 2);
        return lines.join("\n");
      }
      return ind + "- " + item;
    }).join("\n");
  }
  if (v && typeof v === "object") {
    return Object.keys(v).map(function (k) {
      var val = v[k];
      if (val && typeof val === "object") return ind + k + ":\n" + toYaml(val, ind + "  ");
      return ind + k + ": " + val;
    }).join("\n");
  }
  return ind + String(v);
}

function rawMeta(i, cl, name) {
  return {
    name: name,
    namespace: i.namespace,
    labels: {
      "kubescape.io/workload-kind": i.kind,
      "kubescape.io/workload-name": i.workload,
      "kubescape.io/workload-namespace": i.namespace
    },
    annotations: {
      "hub.kubescape.io/cluster": i.cluster,
      "hub.kubescape.io/received-at": cl ? cl.dataAsOf : ""
    }
  };
}

/* one builder per synced kind — keep in step with mock syncedKinds */
var RAW_BUILDERS = {
  VulnerabilityManifestSummary: function (i, cl) {
    return {
      apiVersion: "spdx.softwarecomposition.kubescape.io/v1beta1",
      kind: "VulnerabilityManifestSummary",
      metadata: rawMeta(i, cl, i.kind.toLowerCase() + "-" + i.workload),
      spec: {
        severities: {
          critical: { all: i.critical, relevant: Math.round(i.critical / 2) },
          high: { all: i.high, relevant: Math.round(i.high / 2) },
          medium: { all: i.medium, relevant: Math.round(i.medium / 3) },
          low: { all: i.low, relevant: Math.round(i.low / 4) }
        },
        vulnerabilitiesRef: {
          all: {
            kind: "VulnerabilityManifest",
            name: i.image.replace(/[/:@.]/g, "-"),
            namespace: "kubescape"
          }
        }
      }
    };
  },
  ConfigurationScanSummary: function (i, cl) {
    var score = MockStore.getWorkloadComplianceScore(i.workload, i.cluster);
    if (score === null || score === undefined) score = 70;
    return {
      apiVersion: "spdx.softwarecomposition.kubescape.io/v1beta1",
      kind: "ConfigurationScanSummary",
      metadata: rawMeta(i, cl, i.kind.toLowerCase() + "-" + i.workload),
      spec: {
        score: score,
        controls: {
          passed: Math.round(score / 2),
          failed: Math.round((100 - score) / 5),
          skipped: 2
        },
        severities: {
          critical: Math.max(0, Math.round((100 - score) / 25)),
          high: Math.round((100 - score) / 10),
          medium: Math.round((100 - score) / 6),
          low: Math.round((100 - score) / 4)
        }
      }
    };
  },
  SBOMSummary: function (i, cl) {
    return {
      apiVersion: "spdx.softwarecomposition.kubescape.io/v1beta1",
      kind: "SBOMSummary",
      metadata: rawMeta(i, cl, i.image.replace(/[/:@.]/g, "-")),
      spec: {
        image: i.image,
        format: "SPDX 2.3",
        packages: 140 + (i.critical + i.high + i.medium) * 3
      }
    };
  },
  Workload: function (i, cl) {
    return {
      apiVersion: "apps/v1",
      kind: i.kind,
      metadata: rawMeta(i, cl, i.workload),
      spec: {
        template: {
          spec: {
            containers: [{ name: i.workload, image: i.image }]
          }
        }
      }
    };
  }
};

function buildRawObject(kind, i) {
  var builder = RAW_BUILDERS[kind];
  return builder ? builder(i, MockStore.getCluster(i.cluster)) : null;
}

function openRawModal(cluster, ns, workload, kind) {
  var i = MockStore.getWorkloadInstances(workload).filter(function (x) {
    return x.cluster === cluster && x.namespace === ns;
  })[0];
  if (!i) return;
  var obj = buildRawObject(kind, i);
  if (!obj) return;
  $("#modal-raw-title").textContent = kind;
  $("#raw-endpoint").textContent =
    "GET /api/v1/raw/" + cluster + "/" + kind + "/" + ns + "/" + obj.metadata.name + "?format=yaml";
  $("#raw-yaml").textContent = toYaml(obj);
  $("#modal-raw").classList.remove("hidden");
}

function wireRawDialog() {
  $("#raw-copy").addEventListener("click", function () {
    copyText($("#raw-yaml").textContent);
    var btn = $("#raw-copy");
    btn.textContent = "Copied!";
    setTimeout(function () { btn.textContent = "Copy YAML"; }, 1500);
  });
}

function wireWorkloadSelect() {
  $("#workload-select").addEventListener("change", function () {
    location.hash = "#/workloads/" + encodeURIComponent(this.value);
    renderWorkloadDetail(this.value);
  });
  $("#workload-filter-cluster").addEventListener("change", function () {
    wlFilters.cluster = this.value; renderWorkloadDetail();
  });
  $("#workload-filter-namespace").addEventListener("change", function () {
    wlFilters.namespace = this.value; renderWorkloadDetail();
  });
}

/* ============ Settings page ============ */

function renderSettings() {
  $("#settings-saved").classList.add("hidden");
  showError("#settings-error", "");
  api("GET", "api/v1/settings").then(showSettings).catch(function (err) {
    showError("#settings-error", "Cannot load the settings: " + err.message);
  });
  loadSettingsAsOf();
}

function loadSettingsAsOf() {
  api("GET", "api/v1/clusters").then(function (data) {
    setAsOf("settings-asof", data.items);
  }).catch(function () {
    $("#settings-asof").textContent = "";
  });
}

function showSettings(s) {
  $("#settings-address").value = s.externalAddress || "";
  $("#settings-addr-source").textContent = !s.externalAddress
    ? "It is not set yet."
    : s.externalAddressSource === "config"
      ? "The current value comes from the hub's config file."
      : "The current value was set here or through the API.";
}

function wireSettings() {
  $("#settings-form").addEventListener("submit", function (ev) {
    ev.preventDefault();
    showError("#settings-error", "");
    var address = $("#settings-address").value.trim();
    api("PUT", "api/v1/settings", { externalAddress: address }).then(function (s) {
      showSettings(s);
      var note = $("#settings-saved");
      note.classList.remove("hidden");
      setTimeout(function () { note.classList.add("hidden"); }, 2000);
    }).catch(function (err) {
      showError("#settings-error", err.message);
    });
  });
}

/* ============ boot ============ */

document.addEventListener("DOMContentLoaded", function () {
  wireModals();
  wireAddDialog();
  wireRawDialog();
  wireVulnFilters();
  wireWorkloadSelect();
  wireSettings();
  wireRefresh();
  window.addEventListener("hashchange", route);
  route();
});
