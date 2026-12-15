/* Kubescape Hub UI — app logic. Vanilla JS, hash-based routing. Every page uses the hub API. */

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

/* A cluster is stale when the hub has not heard from it for over an hour. The API leaves this rule
 * to the page. A cluster that was never seen has no data, and so is not stale. */
function isStale(lastSeen) {
  return !!lastSeen && Date.now() - new Date(lastSeen).getTime() > 60 * 60 * 1000;
}

function statusBadge(status) {
  return '<span class="badge badge-' + esc(status.toLowerCase()) + '">' + esc(status) + "</span>";
}

/* The badge of a cluster, from the API's lastSeen. */
function staleBadge(cluster) {
  if (!cluster || !isStale(cluster.lastSeen)) return "";
  return '<span class="badge badge-stale-data" title="Not heard from for over an hour; last seen ' +
    esc(fmtTime(cluster.lastSeen)) + '">stale</span>';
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

/* Shows the newest dataAsOf among the clusters, if any. */
function setAsOf(elId, clusters) {
  var latest = null;
  clusters.forEach(function (c) {
    if (c.dataAsOf && (!latest || c.dataAsOf > latest)) latest = c.dataAsOf;
  });
  $("#" + elId).innerHTML = latest
    ? "data as of " + esc(fmtTime(latest)) + " (" + esc(fmtAgo(latest)) + ")"
    : "no data received yet";
}

function showError(sel, message) {
  var el = $(sel);
  el.textContent = message;
  el.classList.toggle("hidden", !message);
}

/* ============ hub API ============ */

/* Where this browser keeps the hub token. The key holds the path, so that two hubs under
 * different prefixes of one host do not get each other's token. */
var tokenKey = "kubescape-hub.token:" + location.pathname;
var tokenInMemory = ""; // used when the storage is blocked: the token then lasts until a reload

function hubToken() {
  try { return localStorage.getItem(tokenKey) || ""; } catch (e) { return tokenInMemory; }
}

function setHubToken(token) {
  tokenInMemory = token;
  try {
    if (token) localStorage.setItem(tokenKey, token); else localStorage.removeItem(tokenKey);
  } catch (e) { /* storage is blocked */ }
}

/* Sends a request with the given hub token, if any, and returns the answer as text, or as
 * { status, text } with withStatus. Paths are relative, so the UI also works when the hub is
 * under a path prefix. An error has the status and the body. */
function send(method, path, body, token, withStatus) {
  var options = { method: method, headers: {} };
  if (token) options.headers["Authorization"] = "Bearer " + token;
  if (body !== undefined) {
    options.headers["Content-Type"] = "application/json";
    options.body = JSON.stringify(body);
  }
  return fetch(path, options).then(function (response) {
    return response.text().then(function (text) {
      if (!response.ok) {
        var data = null;
        try { data = JSON.parse(text); } catch (e) { /* an error page of a gateway */ }
        var err = new Error(data && data.error ? data.error : "the hub answered " + response.status);
        err.status = response.status;
        err.body = text;
        throw err;
      }
      return withStatus ? { status: response.status, text: text } : text;
    });
  }, function () {
    throw new Error("cannot reach the hub");
  });
}

/* Sends a request with the token of this browser. When the hub refuses the token, the user is asked for it. */
function request(method, path, body, withStatus) {
  return send(method, path, body, hubToken(), withStatus).catch(function (err) {
    if (err.status === 401) openTokenDialog();
    throw err;
  });
}

/* Like request, for an answer in JSON. */
function api(method, path, body) {
  return request(method, path, body).then(function (text) {
    try { return JSON.parse(text); } catch (e) { return null; }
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

/* How each page loads its data again. The API explorer has none: it sends only what the user asks. */
var refreshers = {
  clusters: renderClusters,
  vulnerabilities: renderVulnerabilities,
  compliance: loadCompliance,
  workloads: loadWorkloadDetail,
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

  var rows = clusters.map(function (c, index) {
    return "<tr>" +
      "<td><strong>" + esc(c.name) + "</strong></td>" +
      "<td>" + statusBadge(c.status) + "</td>" +
      "<td title='" + esc(fmtTime(c.lastSeen)) + "'>" + esc(fmtAgo(c.lastSeen)) + staleBadge(c) + "</td>" +
      (c.dataAsOf
        ? "<td title='" + esc(fmtTime(c.dataAsOf)) + "'>" + esc(fmtAgo(c.dataAsOf)) + "</td>"
        : "<td>—</td>") +
      "<td>" + c.objectCount.toLocaleString() + "</td>" +
      kindsCell(c, index) +
      intervalCell(c, index) +
      '<td><button class="btn-link" data-remove-of="' + index + '">Remove</button></td>' +
      "</tr>";
  }).join("");

  wrap.innerHTML =
    "<table><thead><tr>" +
    "<th>Cluster</th><th>Status</th><th>Last seen</th><th>Data as of</th>" +
    "<th>Objects</th><th>Synced kinds</th><th>Reconciles every</th><th></th>" +
    "</tr></thead><tbody>" + rows + "</tbody></table>";

  $all("#clusters-table-wrap [data-objects-of]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      openObjectsDialog(clusters[btn.getAttribute("data-objects-of")]);
    });
  });
  $all("#clusters-table-wrap [data-interval-of]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      openIntervalDialog(clusters[btn.getAttribute("data-interval-of")]);
    });
  });
  $all("#clusters-table-wrap [data-remove-of]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      openRemoveDialog(clusters[btn.getAttribute("data-remove-of")]);
    });
  });
}

function kindName(k) { return k.resource + (k.group ? "." + k.group : ""); }

/* The cell shows how many kinds a cluster synced and opens the list of its objects.
 * Its tooltip lists the kinds with their object counts. */
function kindsCell(cluster, index) {
  var kinds = cluster.syncedKinds;
  if (kinds.length === 0) return '<td class="kinds">—</td>';
  var list = kinds.map(function (k) { return kindName(k) + ": " + k.objects.toLocaleString(); }).join("\n");
  return '<td class="kinds" title="' + esc(list) + '"><button class="btn-link plain" data-objects-of="' + index + '">' +
    kinds.length + (kinds.length === 1 ? " kind" : " kinds") + "</button></td>";
}

/* The cell shows the interval in effect, says when it is the hub's default, and opens the dialog. */
function intervalCell(cluster, index) {
  var effective = cluster.effectiveReconcileInterval;
  var text = effective === "0" ? "at connect only" : effective;
  if (cluster.reconcileInterval === null) text += " (default)";
  return '<td><button class="btn-link plain" data-interval-of="' + index + '">' + esc(text) + "</button></td>";
}

/* ---- Reconciliation interval dialog ---- */

var intervalClusterName = "";

function openIntervalDialog(cluster) {
  intervalClusterName = cluster.name;
  $("#interval-cluster-name").textContent = cluster.name;
  $("#interval-input").value = cluster.reconcileInterval === null ? "" : cluster.reconcileInterval;
  showError("#interval-error", "");
  $("#modal-interval").classList.remove("hidden");
  $("#interval-input").focus();
}

/* Sends the cluster's own interval, or null for the hub's default. The hub checks the value. */
function saveInterval(btn, interval) {
  btn.disabled = true;
  showError("#interval-error", "");
  request("PATCH", "api/v1/clusters/" + encodeURIComponent(intervalClusterName), { reconcileInterval: interval }).then(function () {
    $("#modal-interval").classList.add("hidden");
    renderClusters();
  }).catch(function (err) {
    showError("#interval-error", err.message);
  }).then(function () {
    btn.disabled = false;
  });
}

function wireIntervalDialog() {
  $("#interval-save").addEventListener("click", function () {
    var value = $("#interval-input").value.trim();
    if (!value) { $("#interval-input").focus(); return; }
    saveInterval(this, value);
  });
  $("#interval-default").addEventListener("click", function () {
    saveInterval(this, null);
  });
}

/* ---- Remove cluster dialog ---- */

var removeClusterName = "";

function openRemoveDialog(cluster) {
  removeClusterName = cluster.name;
  $("#remove-cluster-name").textContent = cluster.name;
  $("#remove-purge").checked = false;
  showError("#remove-error", "");
  $("#modal-remove").classList.remove("hidden");
}

function wireRemoveDialog() {
  $("#remove-confirm").addEventListener("click", function () {
    var btn = this;
    btn.disabled = true;
    showError("#remove-error", "");
    if (!$("#remove-purge").checked) {
      showError("#remove-error", "Select purge to remove this cluster.");
      btn.disabled = false;
      return;
    }
    request("DELETE", "api/v1/clusters/" + encodeURIComponent(removeClusterName) + "?purge=true").then(function () {
      $("#modal-remove").classList.add("hidden");
      renderClusters();
    }).catch(function (err) {
      showError("#remove-error", err.message);
    }).then(function () {
      btn.disabled = false;
    });
  });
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
      if (ev.target === bd && !bd.hasAttribute("data-stay-open")) bd.classList.add("hidden");
    });
  });
}

/* ---- hub token dialog ---- */

var tokenDialogOpen = false;
var tokenDialogSets = false; // the hub has no token yet, so the dialog sets the first one

function randomToken() {
  var bytes = crypto.getRandomValues(new Uint8Array(32));
  return Array.prototype.map.call(bytes, function (b) { return ("0" + b.toString(16)).slice(-2); }).join("");
}

function showTokenDialogMode(sets) {
  tokenDialogSets = sets;
  $("#modal-token-title").textContent = sets ? "Set the hub token" : "Hub token";
  $("#token-dialog-intro").textContent = sets
    ? "This hub has no token yet. The token you set here protects the UI and the API from now on. " +
      "Keep a copy of it: the hub stores only a hash and cannot show the token again."
    : "Enter the hub token to use this hub.";
  $("#token-dialog-input").type = sets ? "text" : "password";
  $("#token-dialog-generate").classList.toggle("hidden", !sets);
  $("#token-dialog-submit").textContent = sets ? "Set token" : "Continue";
}

/* Asks the user for the hub token. The hub tells whether it has one: if not, the user sets it. */
function openTokenDialog() {
  if (tokenDialogOpen) return;
  tokenDialogOpen = true;
  $("#token-dialog-input").value = "";
  showError("#token-dialog-error", "");
  send("GET", "api/v1/token").then(function (text) {
    showTokenDialogMode(JSON.parse(text).set === false);
  }, function (err) {
    showTokenDialogMode(false);
    showError("#token-dialog-error", err.message);
  }).then(function () {
    $("#modal-token").classList.remove("hidden");
    $("#token-dialog-input").focus();
  });
}

function wireTokenDialog() {
  $("#token-dialog-generate").addEventListener("click", function () {
    $("#token-dialog-input").value = randomToken();
  });
  $("#token-dialog-form").addEventListener("submit", function (ev) {
    ev.preventDefault();
    var token = $("#token-dialog-input").value.trim();
    if (!token) { $("#token-dialog-input").focus(); return; }
    var btn = $("#token-dialog-submit");
    btn.disabled = true;
    showError("#token-dialog-error", "");
    /* A hub without a token takes this one. Else any protected call tells whether the token is right. */
    var answer = tokenDialogSets
      ? send("PUT", "api/v1/token", { token: token })
      : send("GET", "api/v1/settings", undefined, token);
    answer.then(function () {
      setHubToken(token);
      tokenDialogOpen = false;
      $("#modal-token").classList.add("hidden");
      route();
    }, function (err) {
      if (err.status !== 401) { showError("#token-dialog-error", err.message); return; }
      if (tokenDialogSets) {
        showTokenDialogMode(false);
        showError("#token-dialog-error", "Someone set the token of this hub in the meantime. Enter that token.");
      } else {
        showError("#token-dialog-error", "The hub does not accept this token.");
      }
    }).then(function () {
      btn.disabled = false;
    });
  });
}

/* ============ Vulnerabilities page ============ */

var severities = ["critical", "high", "medium", "low", "negligible", "unknown"];
/* The filters that every list of workload data in the API takes. */
var filterNames = ["cluster", "namespace", "kind", "workload", "container"];
var vulnFilters = { cluster: "", namespace: "", kind: "", workload: "", container: "" };
var vulnSeverity = ""; // filters only the rows of the table
var vulnLoads = 0; // only the newest load may show its answer

/* Shows the counts of one severity as "all / relevant". */
function countsPill(severity, counts) {
  var cls = counts.all > 0 ? "sev sev-" + severity : "sev sev-zero";
  return '<span class="' + cls + '" title="' + severity + ": " + counts.all + " in all, " +
    counts.relevant + ' relevant">' + counts.all + " / " + counts.relevant + "</span>";
}

/* The query string of the parameters that are set. */
function query(params) {
  var parts = Object.keys(params).filter(function (k) { return params[k]; }).map(function (k) {
    return k + "=" + encodeURIComponent(params[k]);
  });
  return parts.length ? "?" + parts.join("&") : "";
}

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

/* Fills a select. A current value that is not among the values stays as an option. */
function fillSelect(sel, values, current) {
  var el = $(sel);
  var allLabel = el.options[0].textContent;
  if (current && values.indexOf(current) < 0) values = values.concat(current);
  el.innerHTML = '<option value="">' + esc(allLabel) + "</option>" +
    values.map(function (v) { return '<option value="' + esc(v) + '">' + esc(v) + "</option>"; }).join("");
  el.value = current || "";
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
      location.hash = "#/workloads/" + encodeURIComponent(tr.getAttribute("data-workload"));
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

/* ============ Compliance page ============ */

function scoreCellClass(score) {
  if (score === null || score === undefined) return "score-na";
  if (score >= 80) return "score-good";
  if (score >= 60) return "score-mid";
  return "score-bad";
}

var complianceFilterNames = ["cluster", "namespace", "kind", "workload"];
var complianceFilters = { cluster: "", namespace: "", kind: "", workload: "" };
var complianceLoads = 0; // only the newest load may show its answer

function renderCompliance() {
  loadCompliance();
}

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

/* ============ Workload detail page ============ */

var workloadFilters = { cluster: "", namespace: "", kind: "", workload: "", container: "" };
var workloadLoads = 0; // only the newest load may show its answer

/* The workload comes from the address, so a link to the page opens the same workload. */
function renderWorkloadDetail(arg) {
  workloadFilters.workload = arg || "";
  loadWorkloadDetail();
}

function loadWorkloadDetail() {
  var load = ++workloadLoads;
  var name = workloadFilters.workload;
  Promise.all([
    api("GET", "api/v1/clusters"),
    api("GET", "api/v1/filters" + query(workloadFilters)),
    !name ? null : api("GET", "api/v1/workloads/" + encodeURIComponent(name) +
      query(Object.assign({}, workloadFilters, { workload: "" }))).catch(function (err) { return { error: err.message }; })
  ]).then(function (answers) {
    if (load !== workloadLoads) return;
    var clusters = {};
    answers[0].items.forEach(function (c) { clusters[c.name] = c; });
    setAsOf("workload-asof", answers[0].items);
    filterNames.forEach(function (n) {
      fillSelect("#workload-filter-" + n, answers[1][n + "s"], workloadFilters[n]);
    });
    showWorkload(name, answers[2], clusters);
  }).catch(function (err) {
    if (load !== workloadLoads) return;
    $("#workload-detail-wrap").innerHTML =
      '<p class="form-error">Cannot load the page: ' + esc(err.message) + "</p>";
  });
}

function showWorkload(name, answer, clusters) {
  var wrap = $("#workload-detail-wrap");
  if (!name) {
    wrap.innerHTML = '<p class="hint">Choose a workload to see it in every cluster that runs it.</p>';
    return;
  }
  if (answer.error) {
    wrap.innerHTML = '<p class="form-error">Cannot load the workload: ' + esc(answer.error) + "</p>";
    return;
  }
  if (answer.items.length === 0) {
    wrap.innerHTML = '<p class="hint">No instances of <strong>' + esc(name) +
      "</strong> match the current filters.</p>";
    return;
  }

  var refs = []; // the objects that the buttons of the cards open
  function rawButton(label, cluster, ref) {
    if (!ref) return "";
    refs.push({ cluster: cluster, ref: ref });
    return '<button class="btn-link plain" data-raw="' + (refs.length - 1) + '">' + label + "</button>";
  }

  wrap.innerHTML = '<div class="workload-clusters">' + answer.items.map(function (i) {
    var cl = clusters[i.cluster];
    return '<div class="card workload-card">' +
      "<h3>" + esc(i.cluster) + " " + (cl ? statusBadge(cl.status) : "") + "</h3>" +
      '<div class="meta">' + esc(i.kind) + " · ns: " + esc(i.namespace) + "</div>" +
      i.containers.map(function (c) {
        return '<div class="container"><strong>' + esc(c.container) + "</strong> <code>" + esc(c.image) + "</code>" +
          '<div class="sev-line">' +
          severities.map(function (s) { return countsPill(s, c[s]); }).join("") + "</div>" +
          '<div class="raw-row">' +
          rawButton("Summary", i.cluster, c.summaryRef) +
          rawButton("Full details", i.cluster, c.vulnerabilitiesRef.all) +
          rawButton("Relevant details", i.cluster, c.vulnerabilitiesRef.relevant) +
          "</div></div>";
      }).join("") +
      '<div class="score-line">Compliance: ' +
      (i.complianceScore === null
        ? '<span class="score-cell score-na">n/a</span>'
        : '<span class="score-cell ' + scoreCellClass(i.complianceScore) + '">' + i.complianceScore + "%</span>") +
      "</div>" +
      (cl && cl.dataAsOf
        ? '<div class="card-sub">data as of ' + esc(fmtAgo(cl.dataAsOf)) + staleBadge(cl) + "</div>"
        : "") +
      "</div>";
  }).join("") + "</div>";

  $all("#workload-detail-wrap [data-raw]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var target = refs[btn.getAttribute("data-raw")];
      openRawDialog(target.cluster, target.ref);
    });
  });
}

function wireWorkloadFilters() {
  filterNames.forEach(function (name) {
    $("#workload-filter-" + name).addEventListener("change", function () {
      if (name === "workload") {
        // The route loads the page for the new address.
        location.hash = "#/workloads" + (this.value ? "/" + encodeURIComponent(this.value) : "");
        return;
      }
      workloadFilters[name] = this.value;
      loadWorkloadDetail();
    });
  });
}

/* ---- raw object dialog ---- */

/* The raw API path of the objects of a kind, or of one object when the reference has a name. */
function rawPath(cluster, ref, format) {
  var parts = [cluster, ref.group || "core", ref.version, ref.resource];
  if (!ref.name) return "api/v1/raw/" + parts.map(encodeURIComponent).join("/");
  return "api/v1/raw/" + parts.concat(ref.name).map(encodeURIComponent).join("/") +
    query({ namespace: ref.namespace, format: format });
}

var rawLoads = 0; // only the newest load may show its answer
var rawShown = null; // the object in the raw dialog, for its download buttons

/* Shows one synced object as YAML, with buttons that download it. */
function openRawDialog(cluster, ref) {
  var load = ++rawLoads;
  var path = rawPath(cluster, ref, "yaml");
  rawShown = { cluster: cluster, ref: ref };
  $("#modal-raw-title").textContent = ref.name;
  $("#raw-endpoint").textContent = "GET " + path;
  $("#raw-yaml").textContent = "";
  showError("#raw-error", "");
  $("#modal-raw").classList.remove("hidden");
  request("GET", path).then(function (text) {
    if (load === rawLoads) $("#raw-yaml").textContent = text;
  }).catch(function (err) {
    if (load === rawLoads) showError("#raw-error", "Cannot load the object: " + err.message);
  });
}

/* Saves the object of the raw dialog as a file. A plain link would not carry the hub token. */
function downloadRaw(format, type) {
  var shown = rawShown;
  showError("#raw-error", "");
  request("GET", rawPath(shown.cluster, shown.ref, format)).then(function (text) {
    saveText(text, type, shown.ref.name + "." + format);
  }).catch(function (err) {
    showError("#raw-error", "Cannot download the object: " + err.message);
  });
}

/* Hands text to the browser as a file to save. */
function saveText(text, type, filename) {
  var url = URL.createObjectURL(new Blob([text], { type: type }));
  var link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  document.body.removeChild(link);
  setTimeout(function () { URL.revokeObjectURL(url); }, 1000);
}

/* ---- synced objects dialog: every object the hub holds of a cluster ---- */

var objectsLoads = 0; // only the newest load may show its answer

function openObjectsDialog(cluster) {
  $("#modal-objects-title").textContent = "Synced objects of " + cluster.name;
  var select = $("#objects-kind");
  select.innerHTML = cluster.syncedKinds.map(function (k, i) {
    return '<option value="' + i + '">' + esc(kindName(k)) + " (" + k.objects.toLocaleString() + ")</option>";
  }).join("");
  select.onchange = function () { listObjects(cluster.name, cluster.syncedKinds[select.value]); };
  select.onchange();
  $("#modal-objects").classList.remove("hidden");
}

function listObjects(cluster, kind) {
  var load = ++objectsLoads;
  var wrap = $("#objects-list");
  wrap.innerHTML = "";
  showError("#objects-error", "");
  api("GET", rawPath(cluster, kind)).then(function (data) {
    if (load !== objectsLoads) return;
    wrap.innerHTML = "<table><thead><tr><th>Namespace</th><th>Name</th><th>Synced</th></tr></thead><tbody>" +
      data.items.map(function (o, i) {
        return '<tr class="clickable" data-object="' + i + '" title="Open the object">' +
          "<td>" + (esc(o.namespace) || "—") + "</td>" +
          "<td><strong>" + esc(o.name) + "</strong></td>" +
          "<td title='" + esc(fmtTime(o.syncedAt)) + "'>" + esc(fmtAgo(o.syncedAt)) + "</td></tr>";
      }).join("") + "</tbody></table>";
    $all("#objects-list tr.clickable").forEach(function (tr) {
      tr.addEventListener("click", function () {
        var o = data.items[tr.getAttribute("data-object")];
        openRawDialog(cluster, {
          group: kind.group, version: kind.version, resource: kind.resource, namespace: o.namespace, name: o.name
        });
      });
    });
  }).catch(function (err) {
    if (load === objectsLoads) showError("#objects-error", "Cannot list the objects: " + err.message);
  });
}

function wireRawDialog() {
  $("#raw-download-yaml").addEventListener("click", function () { downloadRaw("yaml", "application/yaml"); });
  $("#raw-download-json").addEventListener("click", function () { downloadRaw("json", "application/json"); });
  $("#raw-copy").addEventListener("click", function () {
    copyText($("#raw-yaml").textContent);
    var btn = $("#raw-copy");
    btn.textContent = "Copied!";
    setTimeout(function () { btn.textContent = "Copy YAML"; }, 1500);
  });
}

/* ============ Settings page ============ */

function renderSettings() {
  $("#settings-saved").classList.add("hidden");
  $("#token-saved").classList.add("hidden");
  $("#token-new").value = "";
  showError("#settings-error", "");
  showError("#token-error", "");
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

  $("#token-generate").addEventListener("click", function () {
    $("#token-new").value = randomToken();
  });
  $("#token-form").addEventListener("submit", function (ev) {
    ev.preventDefault();
    showError("#token-error", "");
    $("#token-saved").classList.add("hidden");
    var token = $("#token-new").value.trim();
    if (!token) { $("#token-new").focus(); return; }
    request("PUT", "api/v1/token", { token: token }).then(function () {
      setHubToken(token);
      $("#token-saved").classList.remove("hidden");
    }).catch(function (err) {
      showError("#token-error", err.message);
    });
  });
  /* The reload empties the page of the data it shows, then asks for the token. */
  $("#token-sign-out").addEventListener("click", function () {
    setHubToken("");
    location.reload();
  });
}

/* ============ boot ============ */

document.addEventListener("DOMContentLoaded", function () {
  wireModals();
  wireTokenDialog();
  wireAddDialog();
  wireRemoveDialog();
  wireIntervalDialog();
  wireRawDialog();
  wireVulnFilters();
  wireComplianceFilters();
  wireWorkloadFilters();
  wireSettings();
  wireRefresh();
  window.addEventListener("hashchange", route);
  route();
});
