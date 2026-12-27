# Make the hub reachable

One address serves people and member clusters. People use the UI and the API there.
Member clusters fetch service discovery and keep a websocket open to the hub.

## The external address

The external address is the URL that member clusters reach the hub at, such as
`https://hub.example.com`. The hub puts it in the Helm command of every cluster you add.
It refuses to add a cluster until it has one.

The hub takes it from the first of these that is set:

1. the Settings page of the UI, or `PUT /api/v1/settings`;
2. `config.externalAddress` in the chart's values;
3. the ingress host, with `https` when `ingress.tls.secretName` is set.

Once set on the Settings page, the address no longer follows the chart's values.
A changed address does not reach clusters that are connected already: run their
Helm command again with the new `server`.

## With an ingress

```sh
helm upgrade multi-cluster-hub deploy/charts/multi-cluster-hub \
  --namespace kubescape-hub --reuse-values \
  --set ingress.enabled=true \
  --set ingress.host=hub.example.com
```

- `ingress.className` picks the ingress controller. Empty means the cluster's default.
- `ingress.tls.secretName` names a TLS Secret for the host.
- `ingress.annotations` passes settings to the controller.

## Websockets

Each member cluster keeps one websocket open and pings every 50 seconds. A proxy in front
of the hub must pass websockets and allow at least 60 seconds without traffic. Some
controllers close idle connections sooner. On ingress-nginx, set:

```yaml
ingress:
  annotations:
    nginx.ingress.kubernetes.io/proxy-read-timeout: "3600"
```

## Without an ingress

A `NodePort` or `LoadBalancer` service works too. Set the address yourself:

```sh
helm upgrade multi-cluster-hub deploy/charts/multi-cluster-hub \
  --namespace kubescape-hub --reuse-values \
  --set service.type=NodePort --set service.nodePort=30080 \
  --set config.externalAddress=http://192.0.2.10:30080
```

Plain HTTP works, but the cluster credentials and the token then cross the network in
clear. Use it only on a network you trust.

## Behind a path prefix

The hub can be published under a path of a shared host, such as
`https://x.y.z/ks-multi-hub/`. With the chart's ingress, set
`ingress.pathPrefix=/ks-multi-hub`: the derived address then ends with it. Otherwise,
set the whole URL as the external address.

The gateway or ingress controller must then:

- strip the prefix before it forwards a request to the hub;
- redirect `/ks-multi-hub` to `/ks-multi-hub/`, because the UI uses relative URLs;
- route `/api/v3/servicediscovery` at the root of the host to the hub.
  The chart's ingress adds this route.

The one limit: member clusters cannot use a path in the hub address yet
([kubescape/backend#70](https://github.com/kubescape/backend/issues/70)). Their Helm
command gets the host only, and they fetch service discovery at the root of the host.
