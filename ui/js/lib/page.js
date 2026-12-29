/* Kubescape Multi-Cluster Hub UI — what every page shares: the active link of the sidebar, closing dialogs,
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
/* "set": the hub has no token yet. "enter": the user signs in. "change": the token must be changed. */
var tokenDialogMode = "enter";

var tokenDialogTexts = {
  set: {
    title: "Set the hub token", submit: "Set token",
    intro: "This hub has no token yet. The token you set here protects the UI and the API from now on. " +
      "Keep a copy of it: the hub stores only a hash and cannot show the token again."
  },
  enter: { title: "Hub token", submit: "Continue", intro: "Enter the hub token to use this hub." },
  change: {
    title: "Change the hub token", submit: "Change token",
    intro: "The current hub token must be changed before you can use this hub. Choose a new token. " +
      "Keep a copy of it: the hub stores only a hash and cannot show the token again."
  }
};

function showTokenDialogMode(mode) {
  tokenDialogMode = mode;
  var texts = tokenDialogTexts[mode];
  $("#modal-token-title").textContent = texts.title;
  $("#token-dialog-intro").textContent = texts.intro;
  $("#token-dialog-submit").textContent = texts.submit;
  $("#token-dialog-input").type = mode === "enter" ? "password" : "text";
  $("#token-dialog-input").value = "";
  $("#token-dialog-generate").classList.toggle("hidden", mode === "enter");
}

/* Asks the user for the hub token. The hub tells whether it has one, and whether it must be changed. */
function openTokenDialog() {
  if (tokenDialogOpen) return;
  tokenDialogOpen = true;
  showError("#token-dialog-error", "");
  send("GET", "api/v1/token").then(function (text) {
    var status = JSON.parse(text);
    showTokenDialogMode(!status.set ? "set" : status.mustChange && hubToken() ? "change" : "enter");
  }, function (err) {
    showTokenDialogMode("enter");
    showError("#token-dialog-error", err.message);
  }).then(function () {
    $("#modal-token").classList.remove("hidden");
    $("#token-dialog-input").focus();
  });
}

function closeTokenDialog(token) {
  setHubToken(token);
  tokenDialogOpen = false;
  $("#modal-token").classList.add("hidden");
  currentPage.render();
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
    /* A hub without a token takes this one, and a token that must be changed is changed with itself.
     * Else any protected call tells whether the token is right, and whether it must be changed. */
    var mode = tokenDialogMode;
    var answer = mode === "set"
      ? send("PUT", "api/v1/token", { token: token })
      : mode === "change"
        ? send("PUT", "api/v1/token", { token: token }, hubToken())
        : send("GET", "api/v1/settings", undefined, token);
    answer.then(function () {
      closeTokenDialog(token);
    }, function (err) {
      if (mode === "enter" && err.status === 403) {
        setHubToken(token);
        showTokenDialogMode("change");
        return;
      }
      if (err.status !== 401) { showError("#token-dialog-error", err.message); return; }
      if (mode === "enter") {
        showError("#token-dialog-error", "The hub does not accept this token.");
        return;
      }
      setHubToken("");
      showTokenDialogMode("enter");
      showError("#token-dialog-error", mode === "set"
        ? "Someone set the token of this hub in the meantime. Enter that token."
        : "Someone changed the token of this hub in the meantime. Enter the new token.");
    }).then(function () {
      btn.disabled = false;
    });
  });
}
