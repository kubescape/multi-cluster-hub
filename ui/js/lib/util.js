/* Kubescape Multi-Cluster Hub UI — small helpers that several pages use. */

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

/* The query string of the parameters that are set. */
function query(params) {
  var parts = Object.keys(params).filter(function (k) { return params[k]; }).map(function (k) {
    return k + "=" + encodeURIComponent(params[k]);
  });
  return parts.length ? "?" + parts.join("&") : "";
}

/* The filters that every list of workload data in the API takes. */
var filterNames = ["cluster", "namespace", "kind", "workload", "container"];

/* The API lists the namespace of cluster-scoped resources as "" and filters them by this name. */
var clusterWide = "<cluster-wide>";

/* Fills a select. A current value that is not among the values stays as an option. */
function fillSelect(sel, values, current) {
  var el = $(sel);
  var allLabel = el.options[0].textContent;
  values = values.map(function (v) { return v === "" ? clusterWide : v; });
  if (current && values.indexOf(current) < 0) values = values.concat(current);
  el.innerHTML = '<option value="">' + esc(allLabel) + "</option>" +
    values.map(function (v) { return '<option value="' + esc(v) + '">' + esc(v) + "</option>"; }).join("");
  el.value = current || "";
}

var severities = ["critical", "high", "medium", "low", "negligible", "unknown"];

/* Shows the counts of one severity as "all / relevant". */
function countsPill(severity, counts) {
  var cls = counts.all > 0 ? "sev sev-" + severity : "sev sev-zero";
  return '<span class="' + cls + '" title="' + severity + ": " + counts.all + " in all, " +
    counts.relevant + ' relevant">' + counts.all + " / " + counts.relevant + "</span>";
}

/* A compliance score as every page shows it: one decimal at most. */
function fmtScore(score) {
  return Number(score.toFixed(1)) + "%";
}

function customBadge() {
  return '<span class="badge badge-custom" title="Made in this hub, not from the regolibrary catalogue">custom</span>';
}

function scoreCellClass(score) {
  if (score === null || score === undefined) return "score-na";
  if (score >= 80) return "score-good";
  if (score >= 60) return "score-mid";
  return "score-bad";
}

function randomToken() {
  var bytes = crypto.getRandomValues(new Uint8Array(32));
  return Array.prototype.map.call(bytes, function (b) { return ("0" + b.toString(16)).slice(-2); }).join("");
}
