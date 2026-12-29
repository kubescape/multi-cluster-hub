/* Kubescape Multi-Cluster Hub UI — requests to the hub API with the hub token. */

/* Where this browser keeps the hub token. The key holds the directory of the page, so that all
 * pages of one hub share the token, and two hubs under different prefixes of one host do not. */
var tokenKey = "kubescape-hub.token:" + location.pathname.replace(/[^/]*$/, "");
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
 * under a path prefix. An error has the status and the body. A body that is a file the user
 * picked goes as it is, unread; any other body goes as JSON. */
function send(method, path, body, token, withStatus) {
  var options = { method: method, headers: {} };
  if (token) options.headers["Authorization"] = "Bearer " + token;
  if (body !== undefined) {
    options.headers["Content-Type"] = "application/json";
    options.body = body instanceof Blob ? body : JSON.stringify(body);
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

/* Sends a request with the token of this browser. When the hub refuses the token, or the token
 * must be changed (403), the user is asked for a token. */
function request(method, path, body, withStatus) {
  return send(method, path, body, hubToken(), withStatus).catch(function (err) {
    if (err.status === 401 || err.status === 403) openTokenDialog();
    throw err;
  });
}

/* Like request, for an answer in JSON. */
function api(method, path, body) {
  return request(method, path, body).then(function (text) {
    try { return JSON.parse(text); } catch (e) { return null; }
  });
}
