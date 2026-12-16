# Tests

## Unit and store tests

`go test -race ./...` needs an S3-compatible store and a Postgres server, and
fails without them. Start both with podman:

```
podman run -d --rm --name hub-test-s3 -p 127.0.0.1:8333:8333 docker.io/chrislusf/seaweedfs:4.57 server -s3
podman run -d --rm --name hub-test-postgres -p 127.0.0.1:5432:5432 -e POSTGRES_USER=hub-test -e POSTGRES_PASSWORD=hub-test -e POSTGRES_DB=hub-test docker.io/library/postgres:18.7-alpine
```

Their addresses are in
[internal/s3store/s3storetest/store.json](internal/s3store/s3storetest/store.json) and
[internal/sqlstore/sqlstoretest/postgres.json](internal/sqlstore/sqlstoretest/postgres.json).
`HUB_TEST_S3_ENDPOINT` overrides the store's address locally.

Each test creates its own bucket and, on Postgres, its own database, and
removes them at the end. The store tests run on SQLite and on Postgres.
CI starts both servers the same way.

## End-to-end tests

`go test -tags e2e -count=1 ./e2e` also needs `kubectl` and the cluster of the
current kube context:

- The tests of `client_test.go` run the synchronizer's client code and a hub
  in the test process. They only create namespaces with a few objects.
- The other three also need `helm`. They start the hub binary, run the Helm
  command it returns with the chart of a `helm-charts` checkout next to this
  repository, and uninstall the release at the end. They refuse to run when
  the cluster has a `kubescape` release. One waits minutes for a scan.

These flags go after `./e2e`:

- `-chart`, `-hub-host`, `-connect-timeout`, `-scan-timeout`,
  `-sync-debug-log` and `-kubescape-image`.
- `-database postgres` runs the hubs of all tests on Postgres, each with a
  database of its own. They need the Postgres server above.
