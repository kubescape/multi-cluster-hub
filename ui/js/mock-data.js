/* Kubescape Hub — mock data store.
 * Shaped like a future REST API would return. All state is in-memory only.
 */

/* Helpers to make timestamps look fresh whenever the page is opened. */
function minutesAgo(m) {
  return new Date(Date.now() - m * 60 * 1000).toISOString();
}
function hoursAgo(h) {
  return minutesAgo(h * 60);
}
function daysAgo(d) {
  return hoursAgo(d * 24);
}

var MOCK = {
  /* GET /api/v1/settings */
  settings: {
    externalAddress: "hub.kubescape.example.com:443",
    externalAddressSource: "Helm value (hub.externalAddress)",
    apiToken: "kshub_9f3c1a7e-****-****-****-f2d4c8a1b0e3"
  },

  /* GET /api/v1/clusters */
  clusters: [
    {
      id: "prod-us-east",
      name: "prod-us-east",
      status: "Connected",
      lastSeen: minutesAgo(1),
      dataAsOf: minutesAgo(3),
      objectCount: 1842,
      syncedKinds: ["VulnerabilityManifestSummary", "ConfigurationScanSummary", "Workload", "SBOMSummary"]
    },
    {
      id: "prod-eu-west",
      name: "prod-eu-west",
      status: "Connected",
      lastSeen: minutesAgo(2),
      dataAsOf: minutesAgo(5),
      objectCount: 1617,
      syncedKinds: ["VulnerabilityManifestSummary", "ConfigurationScanSummary", "Workload", "SBOMSummary"]
    },
    {
      id: "prod-ap-south",
      name: "prod-ap-south",
      status: "Stale",
      lastSeen: hoursAgo(7),
      dataAsOf: hoursAgo(7),
      objectCount: 1390,
      syncedKinds: ["VulnerabilityManifestSummary", "ConfigurationScanSummary", "Workload"]
    },
    {
      id: "staging",
      name: "staging",
      status: "Connected",
      lastSeen: minutesAgo(1),
      dataAsOf: minutesAgo(2),
      objectCount: 644,
      syncedKinds: ["VulnerabilityManifestSummary", "ConfigurationScanSummary", "Workload", "SBOMSummary"]
    },
    {
      id: "dev-sandbox",
      name: "dev-sandbox",
      status: "Connected",
      lastSeen: minutesAgo(4),
      dataAsOf: minutesAgo(9),
      objectCount: 212,
      syncedKinds: ["VulnerabilityManifestSummary", "ConfigurationScanSummary"]
    },
    {
      id: "edge-retail-01",
      name: "edge-retail-01",
      status: "Disconnected",
      lastSeen: daysAgo(3),
      dataAsOf: daysAgo(3),
      objectCount: 97,
      syncedKinds: ["VulnerabilityManifestSummary"]
    }
  ],

  /* GET /api/v1/vulnerabilities/workloads
   * Rows are workloads with vulnerability counts (latest state only). */
  vulnWorkloads: [
    { cluster: "prod-us-east", namespace: "payments",  workload: "payments-api",    kind: "Deployment",  image: "registry.example.com/payments-api:2.14.1", critical: 3, high: 11, medium: 24, low: 40 },
    { cluster: "prod-us-east", namespace: "web",       workload: "nginx-frontend",  kind: "Deployment",  image: "nginx:1.25.3",                              critical: 1, high: 4,  medium: 9,  low: 17 },
    { cluster: "prod-us-east", namespace: "kube-system", workload: "coredns",       kind: "Deployment",  image: "registry.k8s.io/coredns/coredns:v1.11.1",   critical: 0, high: 1,  medium: 3,  low: 6 },
    { cluster: "prod-us-east", namespace: "data",      workload: "postgres",        kind: "StatefulSet", image: "postgres:15.4",                             critical: 0, high: 6,  medium: 13, low: 22 },

    { cluster: "prod-eu-west", namespace: "web",       workload: "nginx-frontend",  kind: "Deployment",  image: "nginx:1.25.3",                              critical: 1, high: 4,  medium: 9,  low: 17 },
    { cluster: "prod-eu-west", namespace: "payments",  workload: "payments-api",    kind: "Deployment",  image: "registry.example.com/payments-api:2.13.0", critical: 5, high: 14, medium: 27, low: 44 },
    { cluster: "prod-eu-west", namespace: "messaging", workload: "rabbitmq",        kind: "StatefulSet", image: "rabbitmq:3.12-management",                  critical: 0, high: 3,  medium: 8,  low: 15 },

    { cluster: "prod-ap-south", namespace: "web",      workload: "nginx-frontend",  kind: "Deployment",  image: "nginx:1.24.0",                              critical: 2, high: 7,  medium: 12, low: 20 },
    { cluster: "prod-ap-south", namespace: "data",     workload: "redis-cache",     kind: "StatefulSet", image: "redis:7.2.1",                               critical: 0, high: 2,  medium: 5,  low: 9 },

    { cluster: "staging",      namespace: "web",       workload: "nginx-frontend",  kind: "Deployment",  image: "nginx:1.25.3",                              critical: 1, high: 4,  medium: 9,  low: 17 },
    { cluster: "staging",      namespace: "payments",  workload: "payments-api",    kind: "Deployment",  image: "registry.example.com/payments-api:2.15.0-rc1", critical: 2, high: 8, medium: 19, low: 31 },

    { cluster: "dev-sandbox",  namespace: "default",   workload: "demo-app",        kind: "Deployment",  image: "ghcr.io/example/demo-app:latest",           critical: 8, high: 21, medium: 35, low: 52 },

    { cluster: "edge-retail-01", namespace: "pos",     workload: "pos-gateway",     kind: "DaemonSet",   image: "registry.example.com/pos-gateway:1.3.7",    critical: 1, high: 5,  medium: 10, low: 14 }
  ],

  /* GET /api/v1/compliance
   * Per-cluster configuration-scan scores by framework (0-100). */
  compliance: [
    { cluster: "prod-us-east",   frameworks: { NSA: 84, MITRE: 79, CIS: 88 } },
    { cluster: "prod-eu-west",   frameworks: { NSA: 81, MITRE: 76, CIS: 85 } },
    { cluster: "prod-ap-south",  frameworks: { NSA: 68, MITRE: 61, CIS: 72 } },
    { cluster: "staging",        frameworks: { NSA: 74, MITRE: 70, CIS: 77 } },
    { cluster: "dev-sandbox",    frameworks: { NSA: 42, MITRE: 38, CIS: 51 } },
    { cluster: "edge-retail-01", frameworks: { NSA: 59, MITRE: 55, CIS: 63 } }
  ],

  /* Per-workload, per-cluster compliance score used by the workload detail view. */
  workloadCompliance: {
    "nginx-frontend": { "prod-us-east": 91, "prod-eu-west": 89, "prod-ap-south": 73, "staging": 82 },
    "payments-api":   { "prod-us-east": 77, "prod-eu-west": 71, "staging": 80 },
    "postgres":       { "prod-us-east": 85 },
    "coredns":        { "prod-us-east": 95 },
    "rabbitmq":       { "prod-eu-west": 83 },
    "redis-cache":    { "prod-ap-south": 70 },
    "demo-app":       { "dev-sandbox": 44 },
    "pos-gateway":    { "edge-retail-01": 61 }
  }
};

/* ---- tiny in-memory "API" helpers used by app.js ---- */

var MockStore = {
  getClusters: function () { return MOCK.clusters; },

  getCluster: function (id) {
    return MOCK.clusters.filter(function (c) { return c.id === id; })[0] || null;
  },

  removeCluster: function (id, purgeData) {
    MOCK.clusters = MOCK.clusters.filter(function (c) { return c.id !== id; });
    if (purgeData) {
      MOCK.vulnWorkloads = MOCK.vulnWorkloads.filter(function (w) { return w.cluster !== id; });
      MOCK.compliance = MOCK.compliance.filter(function (c) { return c.cluster !== id; });
    }
  },

  addCluster: function (name) {
    var cluster = {
      id: name,
      name: name,
      status: "Disconnected", // pending first sync
      lastSeen: null,
      dataAsOf: null,
      objectCount: 0,
      syncedKinds: []
    };
    MOCK.clusters.push(cluster);
    return cluster;
  },

  /* Placeholder credential generation (a real hub would mint these server-side). */
  generateCredentials: function (clusterName) {
    var rand = Math.random().toString(16).slice(2, 10);
    return {
      clientId: "hub-client-" + clusterName,
      token: "kshub_" + rand + "-xxxx-xxxx-xxxx-placeholder"
    };
  },

  getSettings: function () { return MOCK.settings; },

  setExternalAddress: function (addr) { MOCK.settings.externalAddress = addr; },

  getVulnWorkloads: function () { return MOCK.vulnWorkloads; },

  getCompliance: function () { return MOCK.compliance; },

  getWorkloadNames: function () {
    var seen = {};
    MOCK.vulnWorkloads.forEach(function (w) { seen[w.workload] = true; });
    return Object.keys(seen).sort();
  },

  getWorkloadInstances: function (name) {
    return MOCK.vulnWorkloads.filter(function (w) { return w.workload === name; });
  },

  getWorkloadComplianceScore: function (name, cluster) {
    var m = MOCK.workloadCompliance[name];
    return m && m[cluster] !== undefined ? m[cluster] : null;
  },

  /* Most recent dataAsOf across connected clusters — shown in page headers. */
  latestDataAsOf: function () {
    var latest = null;
    MOCK.clusters.forEach(function (c) {
      if (c.dataAsOf && (!latest || c.dataAsOf > latest)) latest = c.dataAsOf;
    });
    return latest;
  }
};
