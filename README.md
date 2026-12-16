# Kubescape Hub

The Kubescape Hub is a read-only multi-cluster data plane for
[Kubescape](https://github.com/kubescape/kubescape). Member clusters stream
Kubescape CRD data (vulnerability summaries, configuration scan results, …)
to the hub via a synchronizer, and the hub presents an aggregated,
latest-state view across the fleet.

This repository is work in progress. Member clusters can be added and can
connect. The hub keeps a copy of their objects, follows their changes, and
serves the copies under `/api/v1/raw`. At every connect, and then at the
cluster's own interval or the config file's `reconcileInterval` (`1h` by default),
it catches up on what it missed. It turns away a synchronizer older than `v0.0.175`.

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
A new hub has no token: its first visitor sets one in the UI, so do that
before the hub is public. The token then guards the UI, the API and `/metrics`
(`"metricsWithoutToken": true` in the config file opens that one). To reset a
lost token, delete the row `hubTokenHash` of the `settings` table.

The static configuration comes from two JSON files, with samples in
[configuration/](configuration/). `/etc/config/config.json` holds the plain
settings. `/etc/secret-config/config.json` holds the secrets, such as the keys
of the object store. Environment variables are only for local tweaks:
`KS_LOGGER_NAME` and `KS_LOGGER_LEVEL` override the log settings of the file.

For debugging, set `syncDebugLogPath` in the config file. The hub then appends
every synchronizer message it receives and sends to that file, one JSON line
each. Off by default: the file holds cluster objects and has no size limit.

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

## Known limitations

- A member cluster that excludes `configmaps` (chart value
  `synchronizer.excludeKinds`) also hides its list of synced kinds from the
  hub. The hub then cannot ask again for a kind it holds nothing of.

## Tests

`go test -race ./...` needs the store of "Running the service" and a Postgres
server, and fails without them. Each test removes its own bucket and database.

```
podman run -d --rm --name hub-test-postgres -p 127.0.0.1:5432:5432 -e POSTGRES_USER=hub-test -e POSTGRES_PASSWORD=hub-test -e POSTGRES_DB=hub-test docker.io/library/postgres:18.7-alpine
```

Their addresses are in [store.json](internal/s3store/s3storetest/store.json) and
[postgres.json](internal/sqlstore/sqlstoretest/postgres.json). `HUB_TEST_S3_ENDPOINT` overrides the first.

The end-to-end tests, `go test -tags e2e -count=1 ./e2e`, also need `kubectl`
and the cluster of the current kube context:

- The tests of `client_test.go` run the synchronizer's client code and a hub
  in the test process. They only create namespaces with a few objects.
- The other three also need `helm`. They start the hub binary, run the Helm
  command it returns with the chart of a `helm-charts` checkout next to this
  repository, and uninstall the release at the end. They refuse to run when
  the cluster has a `kubescape` release. One waits minutes for a scan.

The flags `-chart`, `-hub-host`, `-connect-timeout`, `-scan-timeout`, `-sync-debug-log` and
`-database` (`postgres` runs the hub of `client_test.go` on Postgres) go after `./e2e`.

## Branches and pipeline

- Pull requests to `staging` and `main` run vet, tests, and an image build.
- A push to `staging` pushes the image to `ghcr.io` and sets it in
  `deploy/staging/values.yaml`.
- Merging `staging` into `main` opens a pull request that sets the same image
  in `deploy/prod/values.yaml`. The Kubescape maintainers are asked to review it.
