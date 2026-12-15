/* Kubescape Hub UI — what every page shares: the active link of the sidebar, closing dialogs,
 * the refresh toolbar, and the hub token dialog. A page script calls startPage once. */

var currentPage = null;

/* page.render loads and shows the page. page.refresh, if any, loads its data again.
 * page.wire, if any, wires the page's own controls once. */
function startPage(page) {
  currentPage = page;
  document.addEventListener("DOMContentLoaded", function () {
    var name = document.body.getAttribute("data-page");
    $all("[data-nav]").forEach(function (a) {
      a.classList.toggle("active", a.getAttribute("data-nav") === name);
    });
    wireModals();
    wireTokenDialog();
    if (page.wire) page.wire();
    wireRefresh();
    page.render();
  });
}

/* ---- refresh ---- */

var refreshKey = "kubescape-hub.refreshSeconds";
var refreshTimer = null;

function refreshPage() {
  if (currentPage.refresh) currentPage.refresh();
}

function setAutoRefresh(seconds) {
  clearInterval(refreshTimer);
  refreshTimer = seconds > 0 ? setInterval(refreshPage, seconds * 1000) : null;
  $("#refresh-label").classList.toggle("on", seconds > 0);
}

/* A page without a refresh keeps the toolbar's place but hides it. */
function wireRefresh() {
  $("#toolbar").classList.toggle("invisible", !currentPage.refresh);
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

/* ---- closing dialogs ---- */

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
      currentPage.render();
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
