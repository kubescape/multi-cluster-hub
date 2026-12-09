/* Kubescape Hub mockup — app logic. Vanilla JS, hash-based routing, works from file://. */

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
  return '<span class="badge badge-' + status.toLowerCase() + '">' + esc(status) + "</span>";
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

function setAsOf(elId) {
  var latest = MockStore.latestDataAsOf();
  $("#" + elId).innerHTML = latest
    ? "data as of " + esc(fmtTime(latest)) + " (" + esc(fmtAgo(latest)) + ")" + staleBadge(latest)
    : "no data received yet";
}

/* ============ routing ============ */

var routes = {
  clusters: renderClusters,
  vulnerabilities: renderVulnerabilities,
  compliance: renderCompliance,
  workloads: renderWorkloadDetail,
  settings: renderSettings
};

function route() {
  var hash = location.hash || "#/clusters";
  hash = hash.replace(/%2F/gi, "/"); // tolerate proxies that encode slashes
  var parts = hash.replace(/^#\//, "").split("/"); // e.g. ["workloads", "nginx-frontend"]
  var page = routes[parts[0]] ? parts[0] : "clusters";
  var arg = parts[1] ? decodeURIComponent(parts[1]) : null;

  $all(".page").forEach(function (p) { p.classList.add("hidden"); });
  $("#page-" + page).classList.remove("hidden");

  $all("[data-nav]").forEach(function (a) {
    a.classList.toggle("active", a.getAttribute("data-nav") === page);
  });

  routes[page](arg);
}

/* ============ Clusters page ============ */

function renderClusters() {
  setAsOf("clusters-asof");
  var clusters = MockStore.getClusters();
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
      "<td title='" + esc(fmtTime(c.dataAsOf)) + "'>" + esc(fmtAgo(c.dataAsOf)) + staleBadge(c.dataAsOf) + "</td>" +
      "<td>" + c.objectCount.toLocaleString() + "</td>" +
      '<td class="kinds">' + (c.syncedKinds.length ? esc(c.syncedKinds.join(", ")) : "—") + "</td>" +
      '<td><button class="btn-link" data-remove="' + esc(c.id) + '">Remove</button></td>' +
      "</tr>";
  }).join("");

  wrap.innerHTML =
    "<table><thead><tr>" +
    "<th>Cluster</th><th>Status</th><th>Last seen</th><th>Data as of</th>" +
    "<th>Objects</th><th>Synced kinds</th><th></th>" +
    "</tr></thead><tbody>" + rows + "</tbody></table>";

  $all("[data-remove]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      openRemoveDialog(btn.getAttribute("data-remove"));
    });
  });
}

/* ---- Add cluster dialog ---- */

var addState = { name: "" };

function openAddDialog() {
  addState.name = "";
  $("#add-name-input").value = "";
  $("#add-address-input").value = "";
  showAddStep(MockStore.getSettings().externalAddress ? "name" : "address");
  $("#modal-add").classList.remove("hidden");
}

function showAddStep(step) {
  ["address", "name", "creds"].forEach(function (s) {
    $("#add-step-" + s).classList.toggle("hidden", s !== step);
  });
}

function buildHelmCommand(clusterName, creds) {
  var addr = MockStore.getSettings().externalAddress;
  return [
    "helm upgrade --install kubescape kubescape/kubescape-operator \\",
    "  --namespace kubescape --create-namespace \\",
    "  --set clusterName=" + clusterName + " \\",
    "  --set hub.enabled=true \\",
    "  --set hub.address=" + addr + " \\",
    "  --set hub.clientId=" + creds.clientId + " \\",
    "  --set hub.accessToken=" + creds.token
  ].join("\n");
}

function wireAddDialog() {
  $("#btn-add-cluster").addEventListener("click", openAddDialog);
  $("#btn-add-cluster-empty").addEventListener("click", openAddDialog);

  $("#add-address-save").addEventListener("click", function () {
    var addr = $("#add-address-input").value.trim();
    if (!addr) { $("#add-address-input").focus(); return; }
    MockStore.setExternalAddress(addr);
    showAddStep("name");
  });

  $("#add-name-next").addEventListener("click", function () {
    var name = $("#add-name-input").value.trim();
    if (!name) { $("#add-name-input").focus(); return; }
    addState.name = name;
    var creds = MockStore.generateCredentials(name);
    MockStore.addCluster(name);
    $("#add-creds-name").textContent = name;
    $("#add-cred-clientid").textContent = creds.clientId;
    $("#add-cred-token").textContent = creds.token;
    $("#add-helm-cmd").textContent = buildHelmCommand(name, creds);
    showAddStep("creds");
    renderClusters();
  });

  $("#add-copy-cmd").addEventListener("click", function () {
    copyText($("#add-helm-cmd").textContent);
    var btn = $("#add-copy-cmd");
    btn.textContent = "Copied!";
    setTimeout(function () { btn.textContent = "Copy command"; }, 1500);
  });
}

/* ---- Remove cluster dialog ---- */

var removeTargetId = null;

function openRemoveDialog(id) {
  removeTargetId = id;
  var c = MockStore.getCluster(id);
  $("#remove-cluster-name").textContent = c ? c.name : id;
  $("#remove-purge").checked = false;
  $("#modal-remove").classList.remove("hidden");
}

function wireRemoveDialog() {
  $("#remove-confirm").addEventListener("click", function () {
    MockStore.removeCluster(removeTargetId, $("#remove-purge").checked);
    $("#modal-remove").classList.add("hidden");
    renderClusters();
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

var vulnFilters = { cluster: "", namespace: "", severity: "" };

function renderVulnerabilities() {
  setAsOf("vuln-asof");
  var rows = MockStore.getVulnWorkloads();
  var clusters = MockStore.getClusters();

  // summary cards: severity totals per cluster
  var totals = {};
  rows.forEach(function (r) {
    var t = totals[r.cluster] || (totals[r.cluster] = { critical: 0, high: 0, medium: 0, low: 0 });
    t.critical += r.critical; t.high += r.high; t.medium += r.medium; t.low += r.low;
  });

  $("#vuln-cluster-cards").innerHTML = clusters.map(function (c) {
    var t = totals[c.id] || { critical: 0, high: 0, medium: 0, low: 0 };
    return '<div class="card"><h3>' + esc(c.name) + " " + staleBadge(c.dataAsOf) + "</h3>" +
      '<div class="sev-line">' +
      sevPill("critical", t.critical) + sevPill("high", t.high) +
      sevPill("medium", t.medium) + sevPill("low", t.low) +
      "</div>" +
      '<div class="card-sub">data as of ' + esc(fmtAgo(c.dataAsOf)) + "</div></div>";
  }).join("");

  // (re)populate filter dropdowns, preserving current selection
  fillSelect("#vuln-filter-cluster", clusters.map(function (c) { return c.name; }), vulnFilters.cluster);
  var namespaces = [];
  rows.forEach(function (r) { if (namespaces.indexOf(r.namespace) < 0) namespaces.push(r.namespace); });
  fillSelect("#vuln-filter-namespace", namespaces.sort(), vulnFilters.namespace);
  $("#vuln-filter-severity").value = vulnFilters.severity;

  renderVulnTable();
}

function fillSelect(sel, values, current) {
  var el = $(sel);
  var allLabel = el.options[0].textContent;
  el.innerHTML = '<option value="">' + esc(allLabel) + "</option>" +
    values.map(function (v) { return '<option value="' + esc(v) + '">' + esc(v) + "</option>"; }).join("");
  el.value = current || "";
}

function renderVulnTable() {
  var rows = MockStore.getVulnWorkloads().filter(function (r) {
    if (vulnFilters.cluster && r.cluster !== vulnFilters.cluster) return false;
    if (vulnFilters.namespace && r.namespace !== vulnFilters.namespace) return false;
    if (vulnFilters.severity && r[vulnFilters.severity] === 0) return false;
    return true;
  });

  var html;
  if (rows.length === 0) {
    html = '<p class="hint">No workloads match the current filters.</p>';
  } else {
    html = "<table><thead><tr>" +
      "<th>Workload</th><th>Kind</th><th>Cluster</th><th>Namespace</th>" +
      "<th>Critical</th><th>High</th><th>Medium</th><th>Low</th>" +
      "</tr></thead><tbody>" +
      rows.map(function (r) {
        var cl = MockStore.getCluster(r.cluster);
        return '<tr class="clickable" data-workload="' + esc(r.workload) + '" title="Open workload detail">' +
          "<td><strong>" + esc(r.workload) + "</strong></td>" +
          "<td>" + esc(r.kind) + "</td>" +
          "<td>" + esc(r.cluster) + (cl ? staleBadge(cl.dataAsOf) : "") + "</td>" +
          "<td>" + esc(r.namespace) + "</td>" +
          "<td>" + sevPill("critical", r.critical) + "</td>" +
          "<td>" + sevPill("high", r.high) + "</td>" +
          "<td>" + sevPill("medium", r.medium) + "</td>" +
          "<td>" + sevPill("low", r.low) + "</td>" +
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
  setAsOf("settings-asof");
  var s = MockStore.getSettings();
  $("#settings-address").value = s.externalAddress || "";
  $("#settings-addr-source").textContent = s.externalAddressSource;
  $("#settings-token").textContent = s.apiToken;
  $("#settings-saved").classList.add("hidden");
}

function wireSettings() {
  $("#settings-form").addEventListener("submit", function (ev) {
    ev.preventDefault();
    MockStore.setExternalAddress($("#settings-address").value.trim());
    var note = $("#settings-saved");
    note.classList.remove("hidden");
    setTimeout(function () { note.classList.add("hidden"); }, 2000);
  });
}

/* ============ boot ============ */

document.addEventListener("DOMContentLoaded", function () {
  wireModals();
  wireAddDialog();
  wireRemoveDialog();
  wireRawDialog();
  wireVulnFilters();
  wireWorkloadSelect();
  wireSettings();
  window.addEventListener("hashchange", route);
  route();
});
