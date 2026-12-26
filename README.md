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
When a write fails in the object store or the database, the hub closes the cluster's connection and answers 503 while the store cannot be reached; the cluster shows as disconnected, retries with backoff, and catches up when it connects.

## Running the service

To install the hub on one machine, use the compose bundle in
[deploy/compose/](deploy/compose/README.md). The rest of this section runs it from source.

The hub keeps the objects of the member clusters in an S3 bucket, which must
exist. Locally, [SeaweedFS](https://github.com/seaweedfs/seaweedfs) is enough:

```
docker run -d --rm --name hub-test-s3 -p 127.0.0.1:8333:8333 docker.io/chrislusf/seaweedfs:4.57 server -s3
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

## Grafana

[deploy/grafana/kubescape-hub.json](deploy/grafana/kubescape-hub.json) is a
dashboard on the hub's `/metrics`, for Grafana 10.4 or later. Import it and pick a
Prometheus data source. Its description says how to scrape the hub with the token.

![Clusters](deploy/grafana/clusters.png)
![Vulnerabilities](deploy/grafana/vulnerabilities.png)
![Compliance](deploy/grafana/compliance.png)

## Known limitations

- A member cluster that excludes `configmaps` (chart value
  `synchronizer.excludeKinds`) also hides its list of synced kinds from the
  hub. The hub then cannot ask again for a kind it holds nothing of.
- The hub has not been load-tested with many clusters yet. A run with 50
  clusters ([hack/load-run](hack/load-run/README.md)) is planned once the code is public.

## Tests

[TESTING.md](TESTING.md) says what the tests need and how to run them: the
unit and store tests need an S3 store and a Postgres server, and the
end-to-end tests need a cluster. It also points to the load run of 50
simulated clusters.

## Branches and pipeline

- Pull requests to `staging` and `main` run vet, tests, and an image build.
- A push to `staging` pushes the image to `ghcr.io` and sets it in
  `deploy/staging/values.yaml`.
- Merging `staging` into `main` opens a pull request that sets the same image
  in `deploy/prod/values.yaml`. The Kubescape maintainers are asked to review it.
