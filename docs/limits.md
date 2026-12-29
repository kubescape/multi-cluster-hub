# Known limitations

## Member clusters

- A member that excludes `configmaps` also hides its list of synced kinds from the hub.
  The hub then cannot ask again for a kind of which it holds nothing.
- A kind that a member stops sending stays in the hub until the cluster is removed.

## The hub

- The hub limits neither the kinds nor the number of objects that a member cluster sends.
  One cluster can fill the stores, and lengthen every reconciliation of its own.
- The hub has not been load-tested with many clusters yet.
- It is single-tenant: one token for everyone, with no users and no roles.
  Every holder of the token can add and remove clusters.
- SQLite allows one hub process. More need Postgres.
- Changing the database (SQLite or Postgres) or the bucket of an installed hub is not supported. Choose them at install.
- Removing a cluster always purges its data. There is no removal that keeps it.

## The token

- The hub keeps only a hash of its token and cannot show it.
  [install.md](install.md#reset-a-lost-token) shows how to reset a lost one.
