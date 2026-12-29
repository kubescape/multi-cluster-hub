/* Kubescape Multi-Cluster Hub UI — Clusters page, with its add, remove, interval, and synced objects dialogs. */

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

startPage({
  render: renderClusters,
  refresh: renderClusters,
  wire: function () {
    wireAddDialog();
    wireRemoveDialog();
    wireIntervalDialog();
  }
});
