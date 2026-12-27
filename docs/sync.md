# How the hub keeps its copy

Member clusters send their objects to the hub through the Kubescape synchronizer.
This page says what the hub does with them, and what happens when something fails.

## Keeping up

- The hub keeps a copy of each member's objects and follows their changes.
- It serves the copies under `/api/v1/raw`.
- At every connect, the hub and the cluster compare what they hold, and the hub
  asks for what it missed.
- They compare again at the cluster's own interval, set in the UI, or else at the
  config file's `reconcileInterval` (`1h` by default).

## Who may connect

- A cluster connects with the account and access key from its Helm command.
- The hub turns away a synchronizer older than `v0.0.175`.

## When the stores fail

- When a write fails in the object store or the database, the hub closes the
  cluster's connection.
- While a store cannot be reached, the hub answers 503 to new connections.
- The cluster shows as disconnected. Its synchronizer retries with backoff and
  keeps what it could not send.
- When the store works again, the cluster connects and the hub catches up.
  After a long outage this can take up to about a minute and a half, because of
  the synchronizer's backoff.
- A message the hub refuses, such as a malformed object, is logged and skipped.
  The connection stays open.

## Secrets

- If a member syncs Secrets, the hub keeps them without their values: it drops
  `data`, `stringData`, and the `kubectl.kubernetes.io/last-applied-configuration`
  annotation. Name and other metadata stay.
- The debug sync log leaves out the same values.
