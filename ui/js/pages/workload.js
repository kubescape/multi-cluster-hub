/* Kubescape Multi-Cluster Hub UI — Workload detail page. The workload is in the address: workload.html?name=… */

var workloadFilters = { cluster: "", namespace: "", kind: "", workload: "", container: "" };
var workloadLoads = 0; // only the newest load may show its answer

/* The workload comes from the address, so a link to the page opens the same workload. */
function renderWorkloadDetail() {
  workloadFilters.workload = new URLSearchParams(location.search).get("name") || "";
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
        : '<span class="score-cell ' + scoreCellClass(i.complianceScore) + '">' + esc(fmtScore(i.complianceScore)) + "</span>") +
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

/* A new workload goes into the address, so that the back button returns to the one before. */
function wireWorkloadFilters() {
  filterNames.forEach(function (name) {
    $("#workload-filter-" + name).addEventListener("change", function () {
      if (name === "workload") {
        history.pushState(null, "", "workload.html" + query({ name: this.value }));
        renderWorkloadDetail();
        return;
      }
      workloadFilters[name] = this.value;
      loadWorkloadDetail();
    });
  });
  window.addEventListener("popstate", renderWorkloadDetail);
}

startPage({ render: renderWorkloadDetail, refresh: loadWorkloadDetail, wire: wireWorkloadFilters });
