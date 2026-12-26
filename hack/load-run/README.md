# Load run

`go run ./hack/load-run` connects simulated member clusters (50 by default) to a
hub of its own. It prints the ingest throughput, the latency of the main reads,
and the size of the index and the bucket. It is not a test: `go test ./...` and
CI skip it. It has not run with 50 clusters yet; that run waits for other hardware.

## How to run it

- Run it from the root of the repository. It reads the test settings
  `internal/s3store/s3storetest/store.json` and
  `internal/sqlstore/sqlstoretest/postgres.json`, so it needs the S3 store of
  the tests and, for `-database postgres`, their Postgres server.
- It builds the hub with `-go` (default `go`) into its work directory and runs
  it there with its own config files, database, bucket and log.
- `go run ./hack/load-run -h` lists the flags. `-out` writes the results as JSON.
- Keep `-work-dir` (default: the user cache) off a RAM disk.

## Clean-up

- The run removes its bucket, database and work directory at the end, also
  after Ctrl-C, SIGTERM or a closed terminal. The hub dies with the run.
- A run that was killed leaves them. Before each creation the run writes the
  names into `run.json` in its directory, and a lock shows that it lives.
- The next run in the same `-work-dir` removes what dead runs left, and so does
  `-clean`. It touches only names with the prefix `hub-load-run-` (directories,
  buckets) or `hub_load_run_` (databases).

## The members

- A member is a real websocket to `/synchronizer` that speaks the synchronizer's
  own messages as the in-cluster client does. It announces every object at its
  first connect, answers the hub's requests and reconciliation batches, pings
  every 50 s, and reconnects after a lost connection.
- It holds the objects of a small cluster with the operator, with counts and
  sizes from a member's sync log, plus `-workloads` workloads. Each workload has
  pods, a service account, a config map, and an owner: mostly deployments with
  replica sets, then stateful sets, daemon sets and cron jobs.
- Every other workload has a sidecar whose image all of them share. Each
  container has a vulnerability summary, a relevant manifest and a VEX document;
  each image has one full manifest of `-manifest-kb`.
- Workloads, service accounts and roles have configuration scans with the
  controls of the extractor's test data.
- A change is a status patch of a pod, node or workload, or, for the share
  `-kubescape-share`, a new vulnerability or configuration scan result.

## Phases

1. First sync: all members connect at once, as after a restart of the hub. It
   ends when the hub holds every object, or when nothing new arrived for `-settle`.
2. Changes: each member makes `-changes-per-minute` changes for `-churn`.
3. Quiet: no changes; the reads run `-quiet-rounds` more rounds.

A reader sends the main reads one at a time during all phases, as one user of
the pages does: the totals, the workload list, the filters, compliance, one
workload and `/metrics`, with and without a cluster filter.

## Results

- Per phase: messages and bytes sent, changes, hub CPU time and peak RSS, and
  per read the count, errors, p50, p95 and maximum latency, and the size of the
  last answer.
- `missingAfterSync` is the objects the hub lost in the first sync, and
  `maxBacklog` the most messages one member had waiting for the hub to read them.
- Index: rows and bytes per table with its indexes (0 where the database does
  not tell); on SQLite the WAL file counts apart. Bucket: blobs and bytes.
- `hubProblems` counts the hub's warnings and errors by message. The full log
  is in the work directory and goes with it.
