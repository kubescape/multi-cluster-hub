# Install the hub on Kubernetes

The Kubescape Multi-Cluster Hub runs in any Kubernetes cluster, installed with its
Helm chart. This page installs it with the defaults. [install-options.md](install-options.md)
adds Postgres, your own bucket and more replicas. For a VM without Kubernetes, use the
[compose bundle](../deploy/compose/README.md).

## What you need

- A Kubernetes cluster and Helm 3.8 or later, which installs charts from OCI registries.
- A default storage class. The hub asks for two volumes: 1 GiB and 10 GiB.
- An address that the member clusters can reach. [reachability.md](reachability.md)
  says how. You can set it after the install.

## Install

The chart is published on `ghcr.io`, next to the hub's image:

```sh
helm install multi-cluster-hub oci://ghcr.io/kubescape/charts/multi-cluster-hub \
  --namespace kubescape-hub --create-namespace
kubectl rollout status deployment/multi-cluster-hub --namespace kubescape-hub
```

Helm takes the latest release; `--version` picks another. Each chart release runs the
image of the same version.

The defaults run:

- one hub process, with SQLite on its own volume;
- [SeaweedFS](https://github.com/seaweedfs/seaweedfs), an S3-compatible store for the
  objects of the member clusters;
- three short Jobs. They generate the credentials, create the bucket, and set the
  first hub token.

## Sign in

Open the UI from your machine:

```sh
kubectl port-forward --namespace kubescape-hub service/multi-cluster-hub 8080
```

Then open http://localhost:8080/. Read the generated first token in another terminal:

```sh
kubectl get secret --namespace kubescape-hub multi-cluster-hub-credentials \
  -o jsonpath='{.data.initialHubToken}' | base64 -d; echo
```

Sign in with it. The hub asks you for a new token at once. Until you set one, it
serves no data. The new token guards the UI, the API and `/metrics`.
[api.md](api.md) shows how to change it with `curl`.

## Reset a lost token

Put a new token of 16 to 128 characters in a file, then run:

```sh
kubectl exec -i --namespace kubescape-hub deployment/multi-cluster-hub -- \
  multi-cluster-hub reset-token < new-token.txt
```

The old token stops working at once. With `-must-change` before `<`, the new token
must be changed at its first use.

## Next

1. Give the hub an address that member clusters reach: [reachability.md](reachability.md).
2. Connect your clusters: [connect.md](connect.md).

## Upgrade

Run `helm upgrade` with the same values. The Jobs run again and change nothing that exists:
the credentials and the token stay.

## Uninstall

```sh
helm uninstall multi-cluster-hub --namespace kubescape-hub
kubectl delete secret --namespace kubescape-hub multi-cluster-hub-credentials
kubectl delete namespace kubescape-hub
```

Uninstall deletes the volumes and so all synced data. It keeps the Secret
`multi-cluster-hub-credentials`, so that a reinstall gets the same keys. The second
command removes it.

Uninstalling the hub does not touch the member clusters. Remove them first:
[connect.md](connect.md#remove-a-cluster).
