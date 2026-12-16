# Getting started

This guide covers local setup, the example demo, and deployment.

## Guided Kind quickstart

Install Docker, Kind, `kubectl`, `curl`, and Go first.

### Build `contextctl`

```sh
make build
export PATH="$PWD/bin:$PATH"
```

### Start Context Service

```sh
make kind-up
eval "$(hack/kind-quickstart.sh env)"

contextctl whoami
contextctl sc list
```

The `env` step exports `CS_URL`, `CS_STORAGE_CLASS=local-path`, and a demo `CS_TOKEN` for
`user:demo`; `contextctl whoami` prints the subject the service sees. Use
`hack/kind-quickstart.sh env agent:reader` (or `token agent:reader`) to act as another demo
subject. The NodePort and static tokens are demo-only; see [Authentication](authentication.md).

### Create a context

```sh
contextctl ctx create demo
contextctl ctx list
```

A new context may show `provisioning` until a workload mounts it. Mount the PVC named in its
`attachment.claimName` in your own Pod or sandbox; Context Service does not create execution
environments.

### See what was created

```sh
contextctl status

# Refresh continuously
watch contextctl status
```

### Clean up

```sh
contextctl ctx delete demo
make kind-down
```

Context Service runs at `http://127.0.0.1:8080`, and every `/v1` call needs a token. Run
`make kind-smoke` to test the context lifecycle automatically.

## Ready-made demo

Create several ready-to-explore examples and display them together:

```sh
make kind-demo
export PATH="$PWD/bin:$PATH"
eval "$(hack/kind-quickstart.sh env)"
contextctl status
```

The demo includes:

- `demo-workspace`, `demo-memory`, and `demo-artifacts` contexts mounted by a sample agent Pod

```sh
make kind-demo-clean
make kind-down
```

## Deploy to Kubernetes

```sh
kubectl apply -f deploy/context-service.yaml
kubectl -n context-service rollout status deployment/context-service
```

Before production, update the namespace and Context Service image in
[`deploy/context-service.yaml`](../deploy/context-service.yaml). Context Service only manages
Contexts in its own namespace unless you list more; see
[Managed namespaces](managed-namespaces.md). To limit it to helper-shaped Pods, also apply
[`deploy/context-service-admission-policy.yaml`](../deploy/context-service-admission-policy.yaml).

If OpenShift `restricted-v2` rejects UID `65532`, remove `runAsUser` and `runAsGroup` from the
Deployment so OpenShift can assign them.

## CLI

The resource aliases `ctx` and `sc` are available for interactive use. For example,
`contextctl ctx list` is equivalent to `contextctl context list`.

Copy and edit the example configuration, then load it into your shell:

```sh
cp .env.example .env
# Edit .env and replace the token placeholder.
set -a
source .env
set +a
```

The local `.env` contains credentials and is ignored by Git. `.env.example` is safe to commit.

If the gateway accepts OIDC tokens, set `CS_OIDC_ISSUER` instead of `CS_TOKEN` and run
`contextctl login`. See [Signing in](sign-in.md) and [Authentication](authentication.md). Run
`contextctl whoami` to check which subject the service derived from your credential.

Run `contextctl help` or `contextctl help context` for all options and examples.
