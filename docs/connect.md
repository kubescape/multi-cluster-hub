# Connect a cluster

A member cluster runs the standard Kubescape operator chart with the hub as its server.
The hub gives you the Helm command for each cluster. The hub needs its external address
first: see [reachability.md](reachability.md).

## Add the cluster to the hub

In the UI, open **Clusters**, then **+ Add cluster**. Enter a name and press
**Generate credentials**. Copy the Helm command that the dialog shows.

Or with the API, as set up in [api.md](api.md):

```sh
curl -s -X POST -H "Authorization: Bearer $TOKEN" -d '{"name": "prod-us-east"}' \
  $HUB/api/v1/clusters | jq -r .helmCommand > connect-prod-us-east.sh
```

- The name is the cluster's name in the hub. It has lower-case letters, digits and
  `-`, up to 63 characters, and is unique.
- The command holds the cluster's access key. The hub shows it only once and keeps
  only a hash. Keep the command secret, and delete the file once it has run.

## Run the command in the member cluster

Point `kubectl` at the member cluster. The command needs the Kubescape Helm repository:

```sh
helm repo add kubescape https://kubescape.github.io/helm-charts/
helm repo update
sh connect-prod-us-east.sh
```

The command installs the Kubescape operator in the namespace `kubescape`, or upgrades it
there. Keep its `clusterName`: the hub turns away a cluster that connects with a name
other than the one it was added with. [member-cluster.md](member-cluster.md) says what
the command changes in the cluster, and how to send fewer kinds of objects.

## See it connected

The cluster shows as **Connected** on the Clusters page, usually within a minute.
Or ask the API:

```sh
curl -s -H "Authorization: Bearer $TOKEN" $HUB/api/v1/clusters \
  | jq -r '.items[] | "\(.name) \(.status) \(.objectCount)"'
```

Vulnerabilities and compliance scores come later, once Kubescape in the cluster has
scanned. On a new cluster that takes some minutes.

Add your other clusters the same way. Each gets its own name and command.

## The reconciliation interval

The hub and the cluster compare what they hold at every connect, and then at an interval.
The interval is `1h` by default. To change it for one cluster, press its interval on
the Clusters page, or:

```sh
curl -s -X PATCH -H "Authorization: Bearer $TOKEN" -d '{"reconcileInterval": "30m"}' \
  $HUB/api/v1/clusters/prod-us-east
```

`"0"` keeps only the comparison at connect, and `null` returns to the hub's default.
[sync.md](sync.md) says more on how the hub keeps its copy.

## Remove a cluster

On the Clusters page, press **Remove**, select the purge box and press
**Revoke & remove**. Or:

```sh
curl -s -X DELETE -H "Authorization: Bearer $TOKEN" "$HUB/api/v1/clusters/prod-us-east?purge=true"
```

Removal revokes the cluster's credentials, closes its connection, and purges its data:
every object it synced and every row derived from them. The hub refuses a removal
without purge, so that no data stays without its cluster.

The member cluster keeps running Kubescape, and its synchronizer keeps trying to
connect. To stop that, uninstall Kubescape there:

```sh
helm uninstall kubescape --namespace kubescape
```

Helm leaves the namespace `kubescape` and Kubescape's CRDs in the cluster.

To connect it again, add it again. It gets a new account and access key.
