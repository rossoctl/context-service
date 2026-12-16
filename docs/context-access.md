# Context access and consumers

PVC-backed contexts use explicit grants. A subject is a platform identity written as `kind:name`,
where kind is `user`, `agent`, `workload`, or `service`.

The creator receives `read`, `write`, `attach`, `derive`, and `administer`. No other subject can
discover or read the context until granted access. Listing is filtered, and an unauthorized direct
lookup returns `404` so it does not reveal the context's existence.

```sh
eval "$(hack/kind-quickstart.sh env user:owner)"   # Kind; elsewhere, contextctl login
contextctl ctx create research --type state
contextctl ctx grant research --subject agent:reader --permissions read,attach
contextctl ctx grant research --subject agent:writer --permissions read,write,attach
contextctl ctx grants research
```

Use another identity's token to inspect the view available to it:

```sh
CS_TOKEN="$(hack/kind-quickstart.sh token agent:reader)" contextctl ctx list --backend pvc
CS_TOKEN="$(hack/kind-quickstart.sh token agent:reader)" contextctl ctx access research
```

`read` permits discovery and metadata access. `write` permits publishing revisions. `attach`
permits registering a consumer, `derive` permits creating derived context, and `administer` permits
changing grants or deleting the context. `write`, `attach`, and `derive` grants also require `read`.

## Identity boundary

Context Service authorizes the subject it derives from the caller's verified token. OIDC users
are `user:<sub>` (or the claim in `CS_OIDC_SUBJECT_CLAIM`). `X-Context-Subject` is honored only
from the control plane, which delegates the subject it acts for. See
[Authentication](authentication.md).

An in-cluster service account maps to `service:NAMESPACE/SERVICE_ACCOUNT`. This keeps Kubernetes
out of the public subject schema while giving the platform a deterministic mapping.

There is no anonymous fallback, and no caller can be `user:anonymous`. A context owned by
`user:anonymous` is reachable only after a real subject is added to its
`context.rossoctl.io/access-grants` annotation; see
[Authentication](authentication.md#deployment-requirements-for-callers).
`service:context-service-admin` is the bootstrap administrative identity for platform recovery, and
no token or delegation can claim it.

## Consumers and safe deletion

`contextctl ctx consumers NAME` combines declared consumers with Pods currently mounting the
context PVC. It reports the intended access mode and whether the consumer is active.

Normal deletion returns `409 Conflict` while either kind of consumer exists. Remove the attachment
or Pod first. `contextctl ctx delete NAME --force` is an explicit override and may leave Kubernetes
volume deletion waiting for a Pod to release it.

Grant and consumer changes are retained as a bounded audit trail and shown with:

```sh
contextctl ctx audit NAME
```
