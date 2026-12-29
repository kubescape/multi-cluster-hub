/* Kubescape Multi-Cluster Hub UI — the raw object dialog: one synced object as YAML, with downloads. */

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

document.addEventListener("DOMContentLoaded", wireRawDialog);
