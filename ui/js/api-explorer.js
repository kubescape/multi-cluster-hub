/* Kubescape Hub UI — REST API explorer. It lists the operations of the hub's own OpenAPI
 * document and sends them to the hub. It knows no endpoint that the document does not name. */

var apiDoc = null; // the document, from api/v1/openapi.json
var apiYaml = ""; // the same document, as the hub serves it in YAML
var apiOptions = {}; // the values of the five filters, suggested for parameters of the same name
var apiSelected = null; // id of the operation shown
var apiMethods = ["get", "put", "post", "delete", "patch"];
var apiLoads = 0; // only the newest load may show its answer

/* Follows a local $ref of the document. */
function apiResolve(node) {
  while (node && node.$ref) {
    node = node.$ref.replace(/^#\//, "").split("/").reduce(function (at, key) {
      return at && at[key.replace(/~1/g, "/").replace(/~0/g, "~")];
    }, apiDoc);
  }
  return node || {};
}

/* The operations of the document, grouped by their first tag in the order of the document's tags. */
function apiOperations() {
  var tags = (apiDoc.tags || []).map(function (t) { return t.name; });
  var ops = [];
  Object.keys(apiDoc.paths).forEach(function (path) {
    var item = apiDoc.paths[path];
    apiMethods.forEach(function (method) {
      var op = item[method];
      if (!op) return;
      var tag = (op.tags || [""])[0];
      ops.push({
        id: method.toUpperCase() + " " + path,
        method: method.toUpperCase(),
        path: path,
        op: op,
        tag: tag,
        rank: tags.indexOf(tag) < 0 ? tags.length : tags.indexOf(tag),
        params: (item.parameters || []).concat(op.parameters || []).map(apiResolve)
      });
    });
  });
  return ops.sort(function (a, b) { return a.rank - b.rank; });
}

function renderApiExplorer() {
  var load = ++apiLoads;
  showError("#api-error", "");
  Promise.all([
    request("GET", "api/v1/openapi.json"),
    request("GET", "api/v1/openapi.yaml"),
    api("GET", "api/v1/filters").catch(function () { return null; }) // suggestions only
  ]).then(function (answers) {
    if (load !== apiLoads) return;
    apiDoc = JSON.parse(answers[0]);
    apiYaml = answers[1];
    apiOptions = {};
    if (answers[2]) {
      filterNames.forEach(function (name) { apiOptions[name] = answers[2][name + "s"] || []; });
    }
    renderApiList();
  }).catch(function (err) {
    if (load === apiLoads) showError("#api-error", "Cannot load the API specification: " + err.message);
  });
}

function renderApiList() {
  var ops = apiOperations();
  if (!ops.some(function (e) { return e.id === apiSelected; })) apiSelected = ops.length ? ops[0].id : null;
  var lastTag = null;
  $("#api-endpoint-list").innerHTML = ops.map(function (e) {
    var heading = e.tag !== lastTag ? '<h3 class="api-tag">' + esc(e.tag || "other") + "</h3>" : "";
    lastTag = e.tag;
    return heading + '<div class="endpoint-row' + (e.id === apiSelected ? " active" : "") +
      '" data-endpoint="' + esc(e.id) + '">' +
      '<span class="method method-' + e.method.toLowerCase() + '">' + e.method + "</span>" +
      "<code>" + esc(e.path) + "</code>" +
      '<span class="ep-summary">' + esc(e.op.summary || "") + "</span></div>";
  }).join("");
  $all("[data-endpoint]").forEach(function (row) {
    row.addEventListener("click", function () {
      apiSelected = row.getAttribute("data-endpoint");
      renderApiList();
    });
  });
  renderApiDetail(ops.filter(function (e) { return e.id === apiSelected; })[0]);
}

/* The field of one parameter: a list for an enum or a boolean, else text with the known values. */
function apiParamField(p) {
  var schema = apiResolve(p.schema);
  var label = esc(p.name) + " <small>(" + esc(p.in) + (p.required ? ", required" : "") + ")</small>";
  var title = p.description ? ' title="' + esc(p.description) + '"' : "";
  var choices = schema.enum || (schema.type === "boolean" ? [true, false] : null);
  if (choices) {
    var unset = schema.default !== undefined ? "default: " + schema.default : "";
    return "<label" + title + ">" + label + '<select data-param="' + esc(p.name) + '">' +
      (p.required ? "" : '<option value="">' + esc(unset) + "</option>") +
      choices.map(function (v) { return '<option value="' + esc(v) + '">' + esc(v) + "</option>"; }).join("") +
      "</select></label>";
  }
  var known = apiOptions[p.name] || [];
  var example = p.example !== undefined ? p.example : schema.example;
  var value = p.in === "path" ? (known.length ? known[0] : example) : "";
  return "<label" + title + ">" + label +
    '<input type="text" data-param="' + esc(p.name) + '" value="' + esc(value === undefined ? "" : value) + '"' +
    (known.length ? ' list="api-options-' + esc(p.name) + '"' : "") +
    (schema.default !== undefined ? ' placeholder="default: ' + esc(schema.default) + '"' : "") + ">" +
    (known.length ? '<datalist id="api-options-' + esc(p.name) + '">' + known.map(function (v) {
      return '<option value="' + esc(v) + '">';
    }).join("") + "</datalist>" : "") + "</label>";
}

/* A JSON body with the top-level properties of the request schema, for the user to fill. */
function apiBodySkeleton(op) {
  var media = (apiResolve(op.requestBody).content || {})["application/json"];
  if (!media) return null;
  var schema = apiResolve(media.schema);
  var body = {};
  Object.keys(schema.properties || {}).forEach(function (name) {
    var example = apiResolve(schema.properties[name]).example;
    body[name] = example !== undefined ? example : "";
  });
  return JSON.stringify(body, null, 2);
}

function renderApiDetail(e) {
  var d = $("#api-endpoint-detail");
  if (!e) { d.innerHTML = ""; return; }
  var body = apiBodySkeleton(e.op);
  d.innerHTML =
    '<h2><span class="method method-' + e.method.toLowerCase() + '">' + e.method + "</span> <code>" +
    esc(e.path) + "</code></h2>" +
    '<p class="hint">' + esc(e.op.summary || "") + "</p>" +
    (e.op.description ? '<p class="hint">' + esc(e.op.description) + "</p>" : "") +
    (e.params.length ? '<div class="api-params">' + e.params.map(apiParamField).join("") + "</div>" : "") +
    (body !== null ? '<label class="modal-label">Request body (JSON)<textarea class="api-body" id="api-body">' +
      esc(body) + "</textarea></label>" : "") +
    '<div class="modal-actions" style="justify-content:flex-start">' +
    '<button class="btn btn-primary" id="api-send">Send request</button></div>' +
    '<pre class="helm-cmd raw-yaml hidden" id="api-response"></pre>';
  $("#api-send").addEventListener("click", function () { sendApiRequest(e); });
}

function showApiResponse(text) {
  var out = $("#api-response");
  out.textContent = text;
  out.classList.remove("hidden");
}

/* Sends the operation with the values of the form and shows the hub's answer as it is. */
function sendApiRequest(e) {
  var values = {};
  $all("#api-endpoint-detail [data-param]").forEach(function (field) {
    values[field.getAttribute("data-param")] = field.value.trim();
  });
  var missing = e.params.filter(function (p) { return p.required && !values[p.name]; });
  if (missing.length) {
    showApiResponse("Fill in: " + missing.map(function (p) { return p.name; }).join(", "));
    return;
  }
  var queryValues = {};
  e.params.forEach(function (p) { if (p.in === "query") queryValues[p.name] = values[p.name]; });
  var path = e.path.replace(/^\//, "").replace(/\{([^}]+)\}/g, function (m, name) {
    return encodeURIComponent(values[name]);
  }) + query(queryValues);
  var body;
  if ($("#api-body")) {
    try { body = JSON.parse($("#api-body").value); } catch (err) {
      showApiResponse("The request body is not JSON: " + err.message);
      return;
    }
  }
  if (e.method !== "GET" && !confirm("Send " + e.method + " " + path + " to this hub? It changes the hub.")) return;
  var line = e.method + " " + path + "\n";
  request(e.method, path, body, true).then(function (answer) {
    showApiResponse(line + "HTTP " + answer.status + "\n\n" + pretty(answer.text));
  }, function (err) {
    showApiResponse(line + (err.status ? "HTTP " + err.status + "\n\n" + pretty(err.body) : err.message));
  });
}

/* Indents a JSON answer; shows any other answer as it is. */
function pretty(text) {
  try { return JSON.stringify(JSON.parse(text), null, 2); } catch (e) { return text; }
}

/* register the route at eval time — app.js routes on DOMContentLoaded right after */
routes.api = renderApiExplorer;

function wireApiExplorer() {
  $("#api-copy-spec").addEventListener("click", function () {
    if (!apiYaml) return;
    copyText(apiYaml);
    this.textContent = "Copied!";
    var btn = this;
    setTimeout(function () { btn.textContent = "Copy OpenAPI YAML"; }, 1500);
  });
  $("#api-download-spec").addEventListener("click", function () {
    showError("#api-error", "");
    request("GET", "api/v1/openapi.yaml").then(function (text) {
      saveText(text, "application/yaml", "openapi.yaml");
    }).catch(function (err) {
      showError("#api-error", "Cannot download the specification: " + err.message);
    });
  });
}

document.addEventListener("DOMContentLoaded", wireApiExplorer);
