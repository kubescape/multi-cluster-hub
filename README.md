# Kubescape Hub

The Kubescape Hub is a read-only multi-cluster data plane for
[Kubescape](https://github.com/kubescape/kubescape). Member clusters stream
Kubescape CRD data (vulnerability summaries, configuration scan results, …)
to the hub via a synchronizer, and the hub presents an aggregated,
latest-state view across the fleet.

This repository currently contains a **static UI mockup** (user-perspective
prototype) of the hub and the **scaffold of the hub service**. The service
only answers a health check so far — all UI data is hardcoded mock data shaped
like a future REST API.

## Running the service

```
go run ./cmd/multi-cluster-hub -config configuration/config.json
curl http://localhost:8080/healthz
```

The static configuration comes from a JSON file. The default path is
`/etc/config/config.json`; [configuration/config.json](configuration/config.json)
is a sample. Environment variables are only for local tweaks: `KS_LOGGER_NAME`
and `KS_LOGGER_LEVEL` override the log settings of the file.

## Behind a path prefix

The hub can be published under a path of a shared host, for example
`https://x.y.z/ks-multi-hub/`. Set that URL as the hub's external address. The
gateway in front of the hub must then do two things:

- Strip the prefix before it forwards a request to the hub.
- Also route `/api/v3/servicediscovery` at the root of the host to the hub.
  Member clusters cannot use a path in the hub address yet
  ([kubescape/backend#70](https://github.com/kubescape/backend/issues/70)), so
  they fetch service discovery from the root.

## Branches and pipeline

- Pull requests to `staging` and `main` run vet, tests, and an image build.
- A push to `staging` pushes the image to `ghcr.io` and sets it in
  `deploy/staging/values.yaml`.
- Merging `staging` into `main` opens a pull request that sets the same image
  in `deploy/prod/values.yaml`. The Kubescape maintainers are asked to review it.

## Opening the mockup

No build step, no dependencies. Just open the file in a browser:

```
ui/index.html
```

(e.g. `xdg-open ui/index.html` or drag it into a browser window — it works
from `file://`.)
