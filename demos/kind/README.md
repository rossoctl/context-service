# Kind demo

Run Context Service and several ready-made examples on a local Kubernetes cluster.

Requires Docker, Kind, `kubectl`, `curl`, and Go.

```sh
make kind-demo
export PATH="$PWD/bin:$PATH"
eval "$(hack/kind-quickstart.sh env)"
contextctl status
```

The `env` step exports `CS_URL`, a `CS_TOKEN` for `user:demo`, and `CS_STORAGE_CLASS`. The
NodePort and static tokens are demo-only; see [Authentication](../../docs/authentication.md).

The demo creates several context types and mounts them in a sample agent Pod.

Clean up when finished:

```sh
make kind-demo-clean
make kind-down
```

See [Getting started](../../docs/getting-started.md) for a guided walkthrough and deployment
options.
