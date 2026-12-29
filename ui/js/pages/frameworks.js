/* Kubescape Multi-Cluster Hub UI — Frameworks page: the regolibrary catalogue and its frameworks, the custom
 * frameworks, and the dialogs that make, import, edit and delete custom ones. The hub checks every framework;
 * this page shows its answer. */

var frameworkList = [];   // the frameworks of the last load
var controlCatalogue = []; // the controls of /api/v1/controls
var frameworkLoads = 0;   // only the newest load may show its answer
var editedFramework = null; // the framework the dialog edits, or null when it makes one
var pickedControls = {};  // the control IDs ticked in the dialog
var deletedFramework = "";

function loadFrameworks() {
  var load = ++frameworkLoads;
  Promise.all([
    api("GET", "api/v1/clusters"),
    api("GET", "api/v1/frameworks"),
    api("GET", "api/v1/controls")
  ]).then(function (answers) {
    if (load !== frameworkLoads) return;
    setAsOf("frameworks-asof", answers[0].items);
    frameworkList = answers[1].items;
    controlCatalogue = answers[2].items;
    showCatalogue(answers[2].catalogue);
    showFrameworkTable();
  }).catch(function (err) {
    if (load !== frameworkLoads) return;
    $("#frameworks-table-wrap").innerHTML =
      '<p class="form-error">Cannot load the frameworks: ' + esc(err.message) + "</p>";
  });
}

/* Which regolibrary catalogue the hub scores with, and the reload button when the hub may load one. */
function showCatalogue(c) {
  $("#catalogue-line").textContent = "Catalogue: " + c.version + ", " + (c.bundled
    ? "bundled with this hub's image." + (c.loading ? "" : " Loading catalogues at run time is off in the hub's config.")
    : "loaded from " + c.url + " on " + fmtTime(c.loadedAt) + ".");
  $("#catalogue-reload").classList.toggle("hidden", !c.loading);
}

function reloadCatalogue() {
  var btn = $("#catalogue-reload");
  btn.disabled = true;
  showNote("");
  showError("#catalogue-error", "");
  api("POST", "api/v1/controls/reload", {}).then(function (answer) {
    showNote(answer.replaced
      ? "Loaded " + answer.catalogue.version + "."
      : "The hub already had this release: " + answer.catalogue.version + ".");
    loadFrameworks();
  }, function (err) {
    showError("#catalogue-error", err.message);
  }).then(function () {
    btn.disabled = false;
  });
}

function showFrameworkTable() {
  $("#frameworks-table-wrap").innerHTML = "<table><thead><tr>" +
    "<th>Name</th><th>Type</th><th>Description</th><th>Controls</th><th>Unknown controls</th><th></th>" +
    "</tr></thead><tbody>" +
    frameworkList.map(function (f, i) {
      return "<tr><td><strong>" + esc(f.name) + "</strong></td>" +
        "<td>" + (f.custom ? customBadge() : '<span class="hint">regolibrary</span>') + "</td>" +
        '<td><div class="fw-desc" title="' + esc(f.description) + '">' + esc(f.description) + "</div></td>" +
        "<td>" + f.controls.length + "</td>" +
        "<td>" + unknownList(f.unknownControls) + "</td>" +
        '<td class="fw-actions">' + (f.custom
          ? '<button class="btn-link plain" data-edit="' + i + '">Edit</button>' +
            '<button class="btn-link" data-delete="' + i + '">Delete</button>'
          : "") + "</td></tr>";
    }).join("") +
    "</tbody></table>";
}

/* The unknown controls of a framework: the first few, and all of them in the tooltip. */
function unknownList(ids) {
  if (!ids.length) return '<span class="hint">—</span>';
  var shown = ids.slice(0, 4).map(function (id) { return "<code>" + esc(id) + "</code>"; }).join(" ");
  return '<span title="' + esc(ids.join(", ")) + '">' + shown +
    (ids.length > 4 ? " +" + (ids.length - 4) + " more" : "") + "</span>";
}

function showNote(text) {
  var note = $("#frameworks-note");
  note.textContent = text;
  note.classList.toggle("hidden", !text);
}

/* ---- create and edit ---- */

function openFrameworkDialog(framework) {
  editedFramework = framework;
  pickedControls = {};
  (framework ? framework.controls : []).forEach(function (id) { pickedControls[id] = true; });
  $("#framework-dialog-title").textContent = framework ? "Edit " + framework.name : "New framework";
  $("#framework-name").value = framework ? framework.name : "";
  $("#framework-name").disabled = !!framework;
  $("#framework-description").value = framework ? framework.description : "";
  $("#framework-control-search").value = "";
  $("#framework-selected-only").checked = !!framework;
  showError("#framework-error", "");
  showControlList(framework ? framework.unknownControls : []);
  $("#modal-framework").classList.remove("hidden");
  (framework ? $("#framework-description") : $("#framework-name")).focus();
}

/* One row per control of the catalogue, after the framework's unknown controls, which stay
 * picked unless the user unticks them. */
function showControlList(unknown) {
  var rows = unknown.map(function (id) {
    return { id: id, name: "Not in this hub's control catalogue", severity: "" };
  }).concat(controlCatalogue);
  $("#framework-control-list").innerHTML = rows.map(function (c) {
    var search = (c.id + " " + c.name + " " + c.severity).toLowerCase();
    return '<label class="control-row" data-search="' + esc(search) + '">' +
      '<input type="checkbox" value="' + esc(c.id) + '"' + (pickedControls[c.id] ? " checked" : "") + ">" +
      "<code>" + esc(c.id) + "</code>" +
      (c.severity
        ? '<span class="sev sev-' + esc(c.severity.toLowerCase()) + '">' + esc(c.severity) + "</span>"
        : '<span class="sev sev-zero">unknown</span>') +
      "<span>" + esc(c.name) + "</span></label>";
  }).join("");
  filterControlList();
}

function filterControlList() {
  var words = $("#framework-control-search").value.toLowerCase().split(/\s+/).filter(Boolean);
  var pickedOnly = $("#framework-selected-only").checked;
  $all("#framework-control-list .control-row").forEach(function (row) {
    var search = row.getAttribute("data-search");
    var shown = words.every(function (w) { return search.indexOf(w) >= 0; }) &&
      (!pickedOnly || row.querySelector("input").checked);
    row.classList.toggle("hidden", !shown);
  });
  showPickedCount();
}

function showPickedCount() {
  $("#framework-control-count").textContent = "(" + Object.keys(pickedControls).length + " selected)";
}

function saveFramework(ev) {
  ev.preventDefault();
  var controls = Object.keys(pickedControls).sort();
  var description = $("#framework-description").value;
  var answer = editedFramework
    ? api("PUT", "api/v1/frameworks/" + encodeURIComponent(editedFramework.name),
        { description: description, controls: controls })
    : api("POST", "api/v1/frameworks",
        { name: $("#framework-name").value.trim(), description: description, controls: controls });
  var btn = $("#framework-submit");
  btn.disabled = true;
  showError("#framework-error", "");
  answer.then(function (saved) {
    $("#modal-framework").classList.add("hidden");
    showNote((editedFramework ? "Saved " : "Created ") + saved.name + ".");
    loadFrameworks();
  }, function (err) {
    showError("#framework-error", err.message);
  }).then(function () {
    btn.disabled = false;
  });
}

/* ---- import ---- */

function importFramework(ev) {
  ev.preventDefault();
  var file = $("#import-file").files[0];
  if (!file) { $("#import-file").focus(); return; }
  var btn = $("#import-submit");
  btn.disabled = true;
  showError("#import-error", "");
  // The file goes to the hub as it is: the hub reads it, not the page.
  api("POST", "api/v1/frameworks/import", file).then(function (saved) {
    $("#modal-import").classList.add("hidden");
    showNote("Imported " + saved.name + " with " + saved.controls.length + " controls" +
      (saved.unknownControls.length ? ", " + saved.unknownControls.length + " of them unknown to this hub." : "."));
    loadFrameworks();
  }, function (err) {
    showError("#import-error", err.message);
  }).then(function () {
    btn.disabled = false;
  });
}

/* ---- delete ---- */

function openDeleteDialog(framework) {
  deletedFramework = framework.name;
  $("#delete-framework-text").textContent = "Delete the custom framework " + framework.name +
    "? Its scores leave the Compliance page and /metrics. The scans stay.";
  showError("#delete-framework-error", "");
  $("#modal-delete-framework").classList.remove("hidden");
}

function deleteFramework() {
  var btn = $("#delete-framework-confirm");
  btn.disabled = true;
  showError("#delete-framework-error", "");
  request("DELETE", "api/v1/frameworks/" + encodeURIComponent(deletedFramework)).then(function () {
    $("#modal-delete-framework").classList.add("hidden");
    showNote("Deleted " + deletedFramework + ".");
    loadFrameworks();
  }, function (err) {
    showError("#delete-framework-error", err.message);
  }).then(function () {
    btn.disabled = false;
  });
}

function wireFrameworks() {
  $("#framework-new").addEventListener("click", function () { showNote(""); openFrameworkDialog(null); });
  $("#framework-import").addEventListener("click", function () {
    showNote("");
    $("#import-file").value = "";
    showError("#import-error", "");
    $("#modal-import").classList.remove("hidden");
  });
  $("#frameworks-table-wrap").addEventListener("click", function (ev) {
    var edit = ev.target.getAttribute("data-edit");
    var del = ev.target.getAttribute("data-delete");
    if (edit !== null) { showNote(""); openFrameworkDialog(frameworkList[Number(edit)]); }
    if (del !== null) { showNote(""); openDeleteDialog(frameworkList[Number(del)]); }
  });
  /* A row unticked under "Selected only" stays in view until the filter changes, so a slip can be undone. */
  $("#framework-control-list").addEventListener("change", function (ev) {
    if (ev.target.checked) pickedControls[ev.target.value] = true;
    else delete pickedControls[ev.target.value];
    showPickedCount();
  });
  $("#framework-control-search").addEventListener("input", filterControlList);
  $("#framework-selected-only").addEventListener("change", filterControlList);
  $("#framework-form").addEventListener("submit", saveFramework);
  $("#import-form").addEventListener("submit", importFramework);
  $("#delete-framework-confirm").addEventListener("click", deleteFramework);
  $("#catalogue-reload").addEventListener("click", reloadCatalogue);
}

startPage({ render: loadFrameworks, refresh: loadFrameworks, wire: wireFrameworks });
