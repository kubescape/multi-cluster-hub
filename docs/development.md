# Develop the hub

## Run it from source

The hub keeps the objects of the member clusters in an S3 bucket, which must
exist. Locally, [SeaweedFS](https://github.com/seaweedfs/seaweedfs) is enough:

```sh
docker run -d --rm --name hub-test-s3 -p 127.0.0.1:8333:8333 docker.io/chrislusf/seaweedfs:4.57 server -s3
curl -X PUT http://127.0.0.1:8333/kubescape-hub
go run ./cmd/multi-cluster-hub -config configuration/config.json -secret-config configuration/secret-config.json
```

The UI is then at http://localhost:8080/. Its first visitor sets the hub token.
The UI is plain HTML, CSS and JavaScript in [ui/](../ui/), with no build step, and it
is embedded in the hub binary.

## Configuration

The static configuration comes from two JSON files, with samples in
[configuration/](../configuration/). `-config` holds the plain settings and
`-secret-config` the secrets, such as the keys of the object store. The types and
their defaults are in [internal/config](../internal/config/). Environment variables are
only for local tweaks: `KS_LOGGER_NAME` and `KS_LOGGER_LEVEL` override the log
settings of the file.

## Debugging the sync

Set `syncDebugLogPath` in the config file. The hub then appends every synchronizer
message it receives and sends to that file, one JSON line each. Off by default: the
file holds cluster objects and has no size limit.

## Tests

[TESTING.md](../TESTING.md) says what the tests need and how to run them: the
unit and store tests need an S3 store and a Postgres server, and the
end-to-end tests need a cluster.

## Branches and pipeline

- Pull requests to `staging` and `main` run vet, tests, and an image build.
- A push to `staging` builds the image for `amd64` and `arm64`, pushes it to
  `ghcr.io`, attests it, and sets it in `deploy/staging/values.yaml`. Only this
  workflow pushes images.
- `staging` and `main` take changes only through pull requests. The workflow
  pushes its commit to `staging` with the deploy key in the secret
  `STAGING_DEPLOY_KEY`, which may bypass that rule.
- Merging `staging` into `main` opens a pull request that sets the same image
  in `deploy/prod/values.yaml`. The Kubescape maintainers are asked to review it.
- A tag `v<semver>` gives the PROD image that version and publishes the chart of
  the same version: [RELEASING.md](../RELEASING.md).
