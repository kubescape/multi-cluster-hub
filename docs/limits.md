# Known limitations

## Member clusters

- Member clusters cannot use a path in the hub's address
  ([kubescape/backend#70](https://github.com/kubescape/backend/issues/70)).
  Behind a path prefix, the gateway must also route service discovery at the root of
  the host. See [reachability.md](reachability.md#behind-a-path-prefix).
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
- The hub does not move data between SQLite and Postgres, or between buckets.
  A change of either starts an empty hub, and every cluster must be added again.
  The empty hub may also have no token: check the UI at once, and set one.
- Removing a cluster always purges its data. There is no removal that keeps it.
- Once the external address is set on the Settings page, the chart's value no longer
  changes it.

## The token

- The hub keeps only a hash of its token and cannot show it.
- The UI cannot reset a lost token. The hub then needs its row `hubTokenHash` deleted from
  the table `settings` of its database. With the bundled Postgres:

```sh
kubectl exec --namespace kubescape-hub deployment/multi-cluster-hub-postgres -- \
  psql -U hub -d hub -c "DELETE FROM settings WHERE name = 'hubTokenHash'"
```

  The hub then has no token, and its next visitor sets one. Do this only while others
  cannot reach the hub. With SQLite, the database file is on the hub's volume.
