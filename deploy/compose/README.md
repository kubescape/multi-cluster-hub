# The hub on one machine

This directory runs the Kubescape Multi-Cluster Hub with compose, for a VM or any
single host. To connect clusters afterwards, see [docs/connect.md](../../docs/connect.md).
It runs:

- the hub, on SQLite;
- [SeaweedFS](https://github.com/seaweedfs/seaweedfs) as its S3 store;
- `hub-health`, which reports the hub's health;
- Postgres, optionally.

## Start

1. In `config.json`, set `externalAddress` to the address member clusters reach,
   not `localhost`. The Settings page of the UI can change it later.
2. Run `docker compose up -d` in this directory.
3. Open `http://<host>:8080/` and set the hub's token. A new hub has no token, and its
   first visitor sets one, so do this before others can reach the port.

Environment variables, in the shell or in a `.env` file next to `compose.yaml`:

| Variable | Default | Use |
|---|---|---|
| `HUB_IMAGE` | `ghcr.io/kubescape/multi-cluster-hub:0.1.0` | another hub image |
| `HUB_PORT` | `8080` | the host port of the hub |
| `POSTGRES_PASSWORD` | none | the `postgres` profile, below |

## Data

Data lives in named volumes: the hub's database in `hub-data`, the objects in
`seaweedfs-data`, and Postgres in `postgres-data`. `down` and then `up` keep them.
`down --volumes` deletes them, and the hub starts clean, with no token.

## Health

The `hub-health` service checks the hub's `GET /healthz` every 30 seconds.
`docker compose ps` shows the result on that service.

## The store

SeaweedFS is not published: only the hub reaches it. It runs without keys, so
`secret-config.json` has empty keys. At its first start it creates the bucket named
in `config.json`, and the hub starts once the bucket exists.

To use your own S3 store, set `objectStore` in `config.json` and its keys in
`secret-config.json`. The bucket must exist, because the hub never creates one.
The bundled SeaweedFS still runs.

## Postgres

The `postgres` profile runs Postgres in place of SQLite:

1. Set `POSTGRES_PASSWORD`.
2. Put the same password in `secret-config.json`: `"postgres": {"password": "..."}`.
3. Add to `config.json`:
   `"postgres": {"host": "postgres", "database": "hub", "user": "hub", "sslMode": "disable"}`.
4. Run `docker compose --profile postgres up -d`.

The hub restarts until Postgres is ready. Without `POSTGRES_PASSWORD`, Postgres
does not start and its log says why.

## TLS and a reverse proxy

This bundle serves plain HTTP. A reverse proxy for TLS must pass websockets and keep
them open: member clusters ping every 50 seconds. For a path prefix, see
[reachability.md](../../docs/reachability.md#behind-a-path-prefix).

## Why it looks this way

- **The bucket is created by SeaweedFS's healthcheck,** not by a one-shot service.
  Some compose implementations cannot start a service whose dependency has
  dependencies of its own, and `up` then hangs. For the same reason, no `depends_on`
  is more than one link deep.
- **The hub's volume is `/home/nonroot`.** The image is distroless and runs as
  `nonroot`, which can write only to its home. `databasePath` is relative to it.
- **The hub's container is read-only,** without capabilities, and cannot gain
  privileges. It writes only to its volume and to `/tmp`, so a `syncDebugLogPath`
  must be under `/home/nonroot` too.
- **`hub-health` is a separate container,** because the hub's image has no shell
  and no curl to run a healthcheck.
