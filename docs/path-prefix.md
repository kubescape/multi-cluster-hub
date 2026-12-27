# Behind a path prefix

The hub can be published under a path of a shared host, for example
`https://x.y.z/ks-multi-hub/`. Set that URL as the hub's external address.

The gateway in front of the hub must then do three things:

- Strip the prefix before it forwards a request to the hub.
- Redirect `/ks-multi-hub` to `/ks-multi-hub/`. The UI uses relative URLs, and
  they need the trailing slash.
- Also route `/api/v3/servicediscovery` at the root of the host to the hub.
  Member clusters cannot use a path in the hub address yet
  ([kubescape/backend#70](https://github.com/kubescape/backend/issues/70)), so
  they fetch service discovery from the root.
