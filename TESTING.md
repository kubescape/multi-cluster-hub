# Tests

## Unit and store tests

`go test -race ./...` needs an S3-compatible store and a Postgres server, and
fails without them. Start both with docker:

```
docker run -d --rm --name hub-test-s3 -p 127.0.0.1:8333:8333 docker.io/chrislusf/seaweedfs:4.57 server -s3
docker run -d --rm --name hub-test-postgres -p 127.0.0.1:5432:5432 -e POSTGRES_USER=hub-test -e POSTGRES_PASSWORD=hub-test -e POSTGRES_DB=hub-test docker.io/library/postgres:18.7-alpine
```

Their addresses are in
[internal/s3store/s3storetest/store.json](internal/s3store/s3storetest/store.json) and
[internal/sqlstore/sqlstoretest/postgres.json](internal/sqlstore/sqlstoretest/postgres.json).
`HUB_TEST_S3_ENDPOINT` overrides the store's address locally.

Each test creates its own bucket and, on Postgres, its own database, and
removes them at the end. The store tests run on SQLite and on Postgres.
CI starts both servers the same way.

## Known vulnerabilities

The job `vulncheck` of CI fails when the code reaches a known vulnerability,
except those it allows by name, which have no fix. Run the same scan locally:

```
go run golang.org/x/vuln/cmd/govulncheck@v1.11.0 -tags e2e ./...
```

## The chart

The chart's unit tests need the [helm-unittest](https://github.com/helm-unittest/helm-unittest) plugin. The release workflow runs them too:

```
helm unittest deploy/charts/multi-cluster-hub
```

To try a change of the chart, install it from the checkout in place of the published one:
`helm install multi-cluster-hub deploy/charts/multi-cluster-hub`, with the options of [docs/install.md](docs/install.md).

## End-to-end tests

`go test -tags e2e -count=1 ./e2e` also needs `kubectl` and the cluster of the current kube context:

- The tests of `client_test.go` run the synchronizer's client code and a hub
  in the test process. They only create namespaces with a few objects.
- The other three also need `helm`. They start the hub binary, run the Helm
  command it returns with the chart of a `helm-charts` checkout next to this
  repository, and uninstall the release at the end. They refuse to run when
  the cluster has a `kubescape` release. One waits minutes for a scan.
- `TestInstalledHub` runs only with `-cluster-provider kind`, and also needs
  `kind` and `docker`. It builds the hub image and creates a kind cluster.
  There it installs the hub with its chart, first with the bundled Postgres
  and two replicas, then with the defaults. The kind cluster and the cluster
  of the current kube context join that hub as two members. At the end it
  deletes the kind cluster and the image.

These flags go after `./e2e`:

- `-chart`, `-hub-host`, `-connect-timeout`, `-scan-timeout`,
  `-sync-debug-log` and `-kubescape-image`. `-chart ''` uses the released
  chart of the Helm repository `kubescape`.
- `-cluster-provider kind`, and `-container-cli` for a tool other than `docker`.
- `-database postgres` runs the hubs of all tests on Postgres, each with a
  database of its own. They need the Postgres server above.

A machine for all e2e tests needs about 4 CPUs, 16 GiB of memory and 40 GiB of
free disk: each member cluster requests about 1 CPU, 2.3 GiB and 5 GiB of disk.

## The e2e job in CI

The job `e2e` of `.github/workflows/ci.yaml` runs all e2e tests on kind, with the
released member chart. It is off until that chart supports the hub. To turn it
on, set the repository variable `E2E_ON_KIND` to `true` (Settings, Secrets and
variables, Actions, Variables).

## Load run

`go run ./hack/load-run` connects 50 simulated member clusters to a hub of its
own and measures ingest and reads. It is not a test. [hack/load-run/README.md](hack/load-run/README.md)
says what it does, what it needs, and how it cleans up.
