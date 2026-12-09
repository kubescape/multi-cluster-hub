# Kubescape Hub

The Kubescape Hub is a read-only multi-cluster data plane for
[Kubescape](https://github.com/kubescape/kubescape). Member clusters stream
Kubescape CRD data (vulnerability summaries, configuration scan results, …)
to the hub via a synchronizer, and the hub presents an aggregated,
latest-state view across the fleet.

This repository currently contains a **static UI mockup** (user-perspective
prototype) of the hub. There is no backend yet — all data is hardcoded mock
data shaped like a future REST API.

## Opening the mockup

No build step, no dependencies. Just open the file in a browser:

```
ui/index.html
```

(e.g. `xdg-open ui/index.html` or drag it into a browser window — it works
from `file://`.)
