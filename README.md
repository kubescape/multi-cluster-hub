# Kubescape Multi-Cluster Hub

The Kubescape Multi-Cluster Hub shows the [Kubescape](https://github.com/kubescape/kubescape)
results of many clusters in one place: one UI, one REST API and one `/metrics`.
Each member cluster runs the standard Kubescape operator chart and streams its results
to the hub. The hub is read-only: it never writes to a member cluster.

![Install the hub, connect a cluster, see its results](docs/images/quickstart.gif)

## Quick start

You need a Kubernetes cluster, Helm 3, `kubectl`, `curl` and `jq`. These three steps
install the hub and connect the cluster it runs in.

**1. Install the hub** with a token of your own:

```sh
git clone https://github.com/kubescape/multi-cluster-hub.git && cd multi-cluster-hub
export TOKEN=$(LC_ALL=C tr -dc A-Za-z0-9 < /dev/urandom | head -c 40)
helm install multi-cluster-hub deploy/charts/multi-cluster-hub \
  --namespace kubescape-hub --create-namespace \
  --set hubToken.initial=value --set hubToken.value=$TOKEN \
  --set config.externalAddress=http://multi-cluster-hub.kubescape-hub.svc:8080
kubectl rollout status deployment/multi-cluster-hub --namespace kubescape-hub
```

**2. Add a cluster.** The hub returns the Helm command that connects it:

```sh
kubectl port-forward --namespace kubescape-hub service/multi-cluster-hub 8080 >/dev/null 2>&1 &
export HUB=http://localhost:8080
curl -s -X POST -H "Authorization: Bearer $TOKEN" -d '{"name": "my-cluster"}' \
  $HUB/api/v1/clusters | jq -r .helmCommand > connect.sh
```

**3. Run the command in the member cluster.** It installs the Kubescape operator:

```sh
helm repo add kubescape https://kubescape.github.io/helm-charts/
sh connect.sh && rm connect.sh
curl -s -H "Authorization: Bearer $TOKEN" $HUB/api/v1/clusters \
  | jq -r '.items[] | "\(.name) \(.status)"'
```

Within a minute the last command prints `my-cluster Connected`. Open
http://localhost:8080/ and sign in with the token (`echo $TOKEN`). Vulnerabilities and
compliance scores follow once Kubescape has scanned the cluster, after a few minutes.

To connect other clusters, give the hub an address they reach
([reachability.md](docs/reachability.md)), then [connect them](docs/connect.md).

## Documentation

1. [Install the hub on Kubernetes](docs/install.md), and its
   [options](docs/install-options.md): Postgres, your own bucket, more replicas.
   Or [on one machine with compose](deploy/compose/README.md).
2. [Make it reachable](docs/reachability.md): the external address, an ingress,
   websockets, a path prefix.
3. [Connect a cluster](docs/connect.md), and
   [what changes in the member cluster](docs/member-cluster.md).
4. [Use the API](docs/api.md), and [metrics and the Grafana dashboard](docs/metrics.md).
   [Compliance frameworks](docs/compliance.md) and the regolibrary catalogue they come from.
5. [How the hub keeps its copy](docs/sync.md), and what it does when something fails.
6. [Known limitations](docs/limits.md).
7. [Develop the hub](docs/development.md): run it from source, tests, the pipeline.
