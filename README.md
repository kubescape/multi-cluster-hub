# Kubescape Hub

The Kubescape Hub is a read-only multi-cluster data plane for
[Kubescape](https://github.com/kubescape/kubescape). Member clusters stream
Kubescape CRD data (vulnerability summaries, configuration scan results, …)
to the hub via a synchronizer, and the hub presents an aggregated,
latest-state view across the fleet.

This repository is work in progress. Member clusters can be added and can
connect. The hub keeps a copy of the objects that they announce and follows
their changes, but does not catch up yet on what it missed while a cluster was
disconnected. The UI pages with a **sample data** badge show invented numbers.

## Running the service

The hub keeps the objects of the member clusters in an S3 bucket, which must
exist. Locally, [SeaweedFS](https://github.com/seaweedfs/seaweedfs) is enough:

```
podman run -d --rm --name hub-test-s3 -p 127.0.0.1:8333:8333 docker.io/chrislusf/seaweedfs:4.57 server -s3
curl -X PUT http://127.0.0.1:8333/kubescape-hub
go run ./cmd/multi-cluster-hub -config configuration/config.json -secret-config configuration/secret-config.json
```

The UI is then at http://localhost:8080/. It is plain HTML, CSS and JavaScript
in [ui/](ui/), with no build step, and it is embedded in the hub binary.

The static configuration comes from two JSON files, with samples in
[configuration/](configuration/). `/etc/config/config.json` holds the plain
settings. `/etc/secret-config/config.json` holds the secrets, such as the keys
of the object store. Environment variables are only for local tweaks:
`KS_LOGGER_NAME` and `KS_LOGGER_LEVEL` override the log settings of the file.

For debugging, set `syncDebugLogPath` in the config file. The hub then appends
every synchronizer message it receives and sends to that file, one JSON line
each. The file holds objects of the member clusters and has no size limit, so
this mode is off by default.

## Behind a path prefix

The hub can be published under a path of a shared host, for example
`https://x.y.z/ks-multi-hub/`. Set that URL as the hub's external address. The
gateway in front of the hub must then do three things:

- Strip the prefix before it forwards a request to the hub.
- Redirect `/ks-multi-hub` to `/ks-multi-hub/`. The UI uses relative URLs, and
  they need the trailing slash.
- Also route `/api/v3/servicediscovery` at the root of the host to the hub.
  Member clusters cannot use a path in the hub address yet
  ([kubescape/backend#70](https://github.com/kubescape/backend/issues/70)), so
  they fetch service discovery from the root.

## Tests

`go test -race ./...` needs the store of "Running the service" and fails
without it. The store's address is in
[internal/s3store/s3storetest/store.json](internal/s3store/s3storetest/store.json).
`HUB_TEST_S3_ENDPOINT` overrides it as a local tweak. Each test uses a bucket
of its own and removes it.

## End-to-end test

```
go test -tags e2e -count=1 ./e2e
```

The tests need `helm`, `kubectl`, the same store and the cluster of the current
kube context. Each starts the hub on this machine and adds a cluster. It then
runs the Helm command the hub returns, with the chart of a `helm-charts`
checkout next to this repository, and uninstalls the release at the end. They
refuse to run when the cluster already has a `kubescape` release.

- `TestMemberClusterConnects` waits until the cluster shows as Connected.
- `TestRealClientFollowsTheContract` checks what the in-cluster synchronizer
  sends and what the hub asks for, in the hub's debug log, and that the hub's
  copy follows the cluster. It creates, changes and deletes config maps in a
  namespace of its own, and restarts its hub once.

The flags `-chart`, `-hub-host`, `-connect-timeout` and `-sync-debug-log` go
after `./e2e`.

## Branches and pipeline

- Pull requests to `staging` and `main` run vet, tests, and an image build.
- A push to `staging` pushes the image to `ghcr.io` and sets it in
  `deploy/staging/values.yaml`.
- Merging `staging` into `main` opens a pull request that sets the same image
  in `deploy/prod/values.yaml`. The Kubescape maintainers are asked to review it.
