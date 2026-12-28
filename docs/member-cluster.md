# What changes in a member cluster

The Helm command from the hub installs or upgrades the `kubescape-operator` chart,
as the release `kubescape` in the namespace `kubescape`. It sets these values:

| Value | Effect |
|---|---|
| `clusterName` | The cluster's name in the hub. |
| `server` | The hub's host, with its path prefix if it has one. A bare host means HTTPS; `http://` is kept as given. Every component then asks the hub for service discovery. |
| `account`, `accessKey` | The cluster's credentials, kept in the Secret `cloud-secret`. |
| `capabilities.syncVulnerabilities=enable` | The synchronizer also sends the vulnerability manifests, their summaries and the VEX documents. |
| `capabilities.syncConfigurationScanSummaries=enable` | It also sends the configuration-scan summaries of the workloads. |
| `synchronizer.readOnlyRBAC=true` | The synchronizer may only `get`, `list` and `watch`. |

The hub is read-only. It never writes to a member cluster, so the synchronizer needs no
write access there. Kubescape's other components keep their usual permissions.

The rest of the operator is the chart's default. Kubescape scans the cluster as usual
and keeps its results as objects in the cluster. The synchronizer opens one websocket to
the hub and sends those objects, and the cluster's own objects, such as workloads.

## Kubescape is installed already

The command runs `helm upgrade --install` without `--reuse-values`. Values you set
earlier go back to the chart's defaults, unless you add them to the command, for example
with `-f my-values.yaml`.

## Send fewer kinds

Two chart values restrict the kinds that the synchronizer sends:

- `synchronizer.excludeKinds` drops the kinds it names.
- `synchronizer.includeKinds` keeps only the kinds it names. It wins over `excludeKinds`.

Name a kind by its resource, such as `pods`, or by `resource.group` where two groups
share a name, such as `networkpolicies.projectcalico.org`. Add the value to the end of
the Helm command. For example, to drop pods and replica sets:

```
--set 'synchronizer.excludeKinds={pods,replicasets}'
```

Or to keep only what the hub's pages use:

```
--set 'synchronizer.includeKinds={configmaps,vulnerabilitymanifests,vulnerabilitymanifestsummaries,openvulnerabilityexchangecontainers,workloadconfigurationscansummaries}'
```

Keep `configmaps` in the list. The synchronizer reports its list of kinds through a
ConfigMap. Without it, the hub cannot ask again for a kind of which it holds nothing.

A restriction changes what the synchronizer sends, not its permissions. The hub keeps
what it got before: objects of a dropped kind stay until you remove the cluster.

