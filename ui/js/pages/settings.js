/* Kubescape Multi-Cluster Hub UI — Settings page. */

function renderSettings() {
  $("#settings-saved").classList.add("hidden");
  $("#token-saved").classList.add("hidden");
  $("#token-new").value = "";
  $("#token-must-change").checked = false;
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
      : "The current value was set here or through the API. It wins over the hub's config file until you use the configured address again.";
  $("#settings-reset").classList.toggle("hidden", s.externalAddressSource !== "settings");
}

/* Sends the new value and shows the result: "" makes the config file's value apply again. */
function saveAddress(address) {
  showError("#settings-error", "");
  api("PUT", "api/v1/settings", { externalAddress: address }).then(function (s) {
    showSettings(s);
    var note = $("#settings-saved");
    note.classList.remove("hidden");
    setTimeout(function () { note.classList.add("hidden"); }, 2000);
  }).catch(function (err) {
    showError("#settings-error", err.message);
  });
}

function wireSettings() {
  $("#settings-form").addEventListener("submit", function (ev) {
    ev.preventDefault();
    var address = $("#settings-address").value.trim();
    /* An empty box would clear the address: only the reset button may do that. */
    if (!address) { $("#settings-address").focus(); return; }
    saveAddress(address);
  });
  $("#settings-reset").addEventListener("click", function () {
    saveAddress("");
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
    var mustChange = $("#token-must-change").checked;
    request("PUT", "api/v1/token", { token: token, mustChange: mustChange }).then(function () {
      if (mustChange) {
        setHubToken("");
        location.reload();
        return;
      }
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

/* A refresh loads only "data as of", not the form: it must not undo what the user types. */
startPage({ render: renderSettings, refresh: loadSettingsAsOf, wire: wireSettings });
