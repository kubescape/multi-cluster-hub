# Install options

These options change [the default install](install.md). Pick the database and the
store before you connect clusters: the hub does not move data from one to another.
Each setting has a comment in the chart's values, which `helm show values oci://ghcr.io/kubescape/charts/multi-cluster-hub` prints.

Each command below sets only its own values. On an existing install, add the values you
set before, such as the ingress, or Helm returns them to their defaults.

## Postgres and more replicas

SQLite allows exactly one hub process. With Postgres, the hub runs as many as you like.

With your own Postgres server, the database and the user must exist. Both are
named `hub` by default:

```sh
helm upgrade --install multi-cluster-hub oci://ghcr.io/kubescape/charts/multi-cluster-hub \
  --namespace kubescape-hub --create-namespace \
  --set postgres.host=postgres.example.com \
  --set postgres.password='<password>' \
  --set replicaCount=2
```

`postgres.port`, `postgres.database`, `postgres.user` and `postgres.sslMode` change
the rest. `sslMode` takes a libpq mode, such as `require`. Empty means `prefer`.

Or let the chart run a Postgres server, with a generated password:

```sh
helm upgrade --install multi-cluster-hub oci://ghcr.io/kubescape/charts/multi-cluster-hub \
  --namespace kubescape-hub --create-namespace \
  --set postgres.bundled.enabled=true \
  --set replicaCount=2
```

## Your own bucket

The hub keeps every synced object in an S3-compatible bucket. To use your own store
in place of the bundled SeaweedFS:

```sh
helm upgrade --install multi-cluster-hub oci://ghcr.io/kubescape/charts/multi-cluster-hub \
  --namespace kubescape-hub --create-namespace \
  --set seaweedfs.enabled=false \
  --set objectStore.endpoint=https://s3.example.com \
  --set objectStore.bucket=kubescape-hub \
  --set objectStore.accessKey='<access key>' \
  --set objectStore.secretKey='<secret key>'
```

- The bucket must exist. The hub checks it at start and never creates one.
- For AWS S3, leave `endpoint` empty and set `objectStore.region`.
- `objectStore.pathStyle` puts the bucket in the path (`true`) or the host name (`false`).
  Empty means the path with an endpoint, and the host name on AWS S3.
- Without keys, the hub does not sign its requests.

## The first token

`hubToken.initial` picks how the hub gets its first token:

| Value | First token |
|---|---|
| `generate` (default) | Random. You change it at the first sign-in. |
| `value` | `hubToken.value`, 16 to 128 characters. `hubToken.mustChange=true` asks for a new one at the first sign-in. |
| `firstVisitor` | None. The first visitor of the UI sets it. Do that before others can reach the hub. |

## Secrets from your own Secret

`existingSecret` names a Secret that you manage, in place of the ones the chart makes.
The comment of `existingSecret` in values.yaml lists its keys. The first visitor of the
UI then sets the token.

## Other settings

- `config.reconcileInterval`: how often the hub compares its copy with each cluster.
  `1h` by default. Each cluster can have its own, set on the Clusters page.
- `config.metricsWithoutToken: true` opens `/metrics` without the token.
- `config.catalogue.load` and `config.catalogue.url`: where the hub loads its compliance frameworks from, or `load: false` for an air-gapped hub. See [compliance.md](compliance.md).
- `resources`, `nodeSelector`, `tolerations` and `affinity` apply to the hub's pods.
- The chart runs every image by its digest. To run another image, set its `digest`, or set its `digest` empty and a `tag`: `--set image.digest= --set image.tag=<tag>`.
