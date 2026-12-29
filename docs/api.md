# Use the API

Everything the UI shows comes from the hub's REST API, so you can read the same data.
The hub serves its OpenAPI spec at `/api/v1/openapi.yaml`. The **REST API** page of the
UI lists every call, and can send it.

## The token

One token guards the UI, the API and `/metrics`. Send it as a bearer token.
The examples on these pages use two variables:

```sh
export HUB=https://hub.example.com
export TOKEN='<the hub token>'
curl -s -H "Authorization: Bearer $TOKEN" $HUB/api/v1/clusters | jq
```

To change the token, send the current one and the new one:

```sh
NEW_TOKEN=$(LC_ALL=C tr -dc A-Za-z0-9 < /dev/urandom | head -c 40)
curl -s -X PUT -H "Authorization: Bearer $TOKEN" -d "{\"token\": \"$NEW_TOKEN\"}" $HUB/api/v1/token
export TOKEN=$NEW_TOKEN
```

A token has 16 to 128 characters. The hub keeps only its hash and cannot show it.
The Settings page changes it too. A token marked "must change" gets `403` on every
call until it is changed; a wrong or missing token gets `401`.

## The five filters

Every list of workload data takes the same five filters: `cluster`, `namespace`,
`kind`, `workload` and `container`. `GET /api/v1/filters` returns the values they can
take, under the filters you pass:

```sh
curl -s -H "Authorization: Bearer $TOKEN" "$HUB/api/v1/filters?cluster=prod-us-east" | jq
curl -s -H "Authorization: Bearer $TOKEN" "$HUB/api/v1/vulnerabilities?namespace=default" | jq
curl -s -H "Authorization: Bearer $TOKEN" \
  "$HUB/api/v1/vulnerabilities/workloads?kind=deployment&severity=critical" | jq
curl -s -H "Authorization: Bearer $TOKEN" "$HUB/api/v1/compliance?framework=nsa" | jq
```

- `kind` is in lower case, such as `deployment`.
- `namespace=<cluster-wide>` keeps only cluster-scoped resources.
- Compliance has no `container` filter: configuration scans do not name containers.

| Call | Returns |
|---|---|
| `GET /api/v1/vulnerabilities` | Totals per cluster and severity |
| `GET /api/v1/vulnerabilities/workloads` | Counts per workload container, with `severity` |
| `GET /api/v1/compliance` | Framework scores per cluster, with `framework` |
| `GET /api/v1/workloads/{name}` | One workload across clusters |
| `GET /api/v1/frameworks`, `/api/v1/controls` | The frameworks and controls the hub scores |
| `POST /api/v1/controls/reload` | Loads a regolibrary release: see [compliance.md](compliance.md) |

The counts keep what Kubescape reports: six severities, and `all` beside `relevant`
(vulnerabilities in code that was loaded at runtime).

## The raw objects

The hub keeps every synced object as the cluster sent it. List the objects of one kind,
then fetch one:

```sh
curl -s -H "Authorization: Bearer $TOKEN" \
  "$HUB/api/v1/raw/prod-us-east/spdx.softwarecomposition.kubescape.io/v1beta1/vulnerabilitymanifestsummaries" \
  | jq -r '.items[] | "\(.namespace) \(.name)"'
curl -s -H "Authorization: Bearer $TOKEN" \
  "$HUB/api/v1/raw/prod-us-east/apps/v1/deployments/synchronizer?namespace=kubescape&format=yaml"
```

The path is the cluster, the API group (`core` for the core group), the version and
the plural resource. Leave out `namespace` for cluster-scoped objects. A Secret comes
without its values: see [sync.md](sync.md#secrets).

## Custom frameworks

The **Frameworks** page makes a framework from a list of controls, or imports a Kubescape
framework file. The hub scores it like those of the regolibrary catalogue, on its pages, in the API and
in `/metrics`. `POST /api/v1/frameworks` and `POST /api/v1/frameworks/import` do the same.

Next: [metrics.md](metrics.md) for Prometheus and Grafana.
