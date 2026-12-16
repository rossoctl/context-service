# How context uploads work

Moca authenticates the user and runs the workload. The client uploads context bytes directly to
Context Service. Context Service stores each upload as one content-addressed revision in the Context
PVC and streams the frozen revision back to Moca as a portable bundle. Context Service never creates
Sandboxes, and Moca never mounts the Context PVC.

![Context upload and bundle export flow](context-upload.svg)

## Flow

1. Moca creates a Context for the user with `POST /internal/v1/contexts`.
2. Moca requests an upload capability and gives the client its `uploadUrl` and `token`.
3. The client sends the `.context` bundle with `PUT /v1/uploads/{id}`. For a `workspace`
   Context, `contextctl ctx pack DIR -o FILE` builds the bundle from a plain directory and checks
   the limits below before upload. See
   [Bundle a directory](context-portability.md#bundle-a-directory).
4. A short-lived helper Pod mounts the Context PVC and materializes the bundle in
   `.context-service/materialized/<revision>`. It checks the archive structure, Context type,
   paths, checksums, and size limits, and it rejects symbolic links and unsafe paths.
5. Context Service deletes the helper Pod and publishes the revision.
6. Moca freezes that exact revision. Later uploads and publications are rejected.
7. Moca downloads the frozen revision. A read-only helper Pod streams the bundle through Context
   Service without buffering it.
8. Moca deletes the Context when the session no longer needs it.

## Safety boundaries

- Only Moca holds `CS_CONTROL_PLANE_TOKEN`. Store it in the `context-service-control-plane` Secret.
- The client receives a capability, not the service token or PVC name.
- The capability token is an ES256 JWT (`iss` `context-service`, `aud` `context-service-upload`,
  `sub` `upload:<id>`, five-minute `exp`). A gateway can check it against
  `GET /.well-known/jwks.json` before the request reaches Context Service, which still checks the
  token against the capability it issued.
- Store the signing key, a P-256 private key in PEM, in Secret `context-service-upload-signing` (key
  `key.pem`) so the JWKS stays the same across restarts:
  `openssl genpkey -algorithm EC -pkeyopt ec_paramgen_curve:P-256 -out key.pem`. Without it,
  Context Service generates a key at startup, and a gateway that cached the old JWKS rejects new
  tokens until it refreshes.
- A capability is bound to one Context and its PVC UID, so a recreated PVC invalidates it.
- A capability succeeds once and expires after five minutes. A failed attempt can retry until it
  expires. Concurrent redemption is rejected. Grant revocation does not cancel an issued capability.
- Uploads to one PVC run one at a time, and freeze fails while an upload is in progress.
- A frozen Context also refuses `contextctl ctx sync push` over kubectl. `contextctl` checks
  `frozenRevision` before it creates the transfer Pod and again right before it moves the PVC's
  `current` pointer. The server also refuses to publish a revision on a frozen Context. The kubectl
  path does not take the server's per-PVC upload lock, so a freeze that lands between the second
  check and the move still lets `current` move, and the publication then fails with
  `409 context_frozen`. These checks cover `contextctl` only: a principal that can create Pods
  mounting the PVC can still write to it, so do not give users that permission in Context
  namespaces.
- Compressed bundles are limited to 256 MiB. Expanded content is limited to 1 GiB or 90 percent of
  the PVC, whichever is smaller.
- Export requires the service bearer, a delegated subject, `read` access, and a revision that is
  both current and frozen on the same PVC UID. Context Service checks the UID again after the helper
  starts.
- Materialized directories use `0755`. Materialized files use `0644`, or `0755` when the bundle
  marks them owner-executable. The revision covers that executable bit, and verification rejects any
  other mode.
- Bundles with files under `workspace/` require a Context Service that knows that root. Upgrade the
  server before clients upload packed workspace bundles.
- Helper Pods run as non-root without a service-account token, and they use the image digest of the
  running Context Service, or `CS_UPLOAD_IMAGE`.

## Helper Pods

Uploads and exports run in a short-lived helper Pod in the Context's namespace. The helper uses the
digest-pinned image of the running Context Service (or `CS_UPLOAD_IMAGE`), runs as non-root, and
gets no service-account token. These settings on the Context Service Deployment control it:

| Variable | Default | Purpose |
|---|---|---|
| `CS_HELPER_START_TIMEOUT` | `45s` | How long to wait for the helper to run, including binding the Context PVC. Go duration, at most `240s` so it fits the five-minute capability and the helper's 300-second deadline. The default stays under the 50-second idle timeout of IBM Cloud load balancers; see [Slow volume binding](#slow-volume-binding). |
| `CS_HELPER_IMAGE_PULL_SECRETS` | none | Comma-separated pull Secret names set on the helper Pod. |
| `CS_HELPER_SERVICE_ACCOUNT` | namespace `default` | ServiceAccount the helper runs as. Its `imagePullSecrets` apply to the helper; its token is never mounted. |

### Slow volume binding

Context Service does not wait for the Context PVC to bind before it creates the helper Pod. With a
`WaitForFirstConsumer` storage class the PVC binds only once a Pod uses it, so the first upload
waits for provisioning inside `CS_HELPER_START_TIMEOUT`. IBM Storage Scale (Spectrum Scale) takes
20 to 35 seconds to bind a new PVC; an independent fileset per PVC can take 70 to 120 seconds under
load.

The upload request is idle while it waits. The `45s` default stays under the 50-second idle timeout
of IBM Cloud load balancers and common 60-second proxy timeouts. Raise it only when every load
balancer and proxy in front of Context Service allows a longer idle request; otherwise the client
sees a dropped connection instead of an error.

If the wait runs out because the Context PVC is still `Pending` or the helper Pod is not scheduled
(for any reason, including a lack of CPU or memory, since that can also clear on its own), the upload
returns `503 storage_not_ready` with `Retry-After: 10`. The upload capability stays
valid, so retry the same request with the same capability; provisioning that has started keeps going
in the meantime. Export returns the same `503 storage_not_ready` to Moca, with the cause in the
message.

Other start failures name their cause: a container is waiting with a reason such as
`ImagePullBackOff` or `CreateContainerConfigError`, or the Pod failed. Image pull and container
configuration errors fail at once instead of waiting for the timeout and return `500`. The uploader
receives only `context upload failed` or `context storage is not ready yet`; the cause, such as
`context PVC ... is still Pending`, is in the Context Service log.

### Private registries

When the Context Service image is in a private registry, the helper needs pull credentials in every
namespace that holds Contexts. Context Service does not copy Secrets between namespaces, so create
the Secret in each Context namespace yourself:

```bash
kubectl -n team1 create secret docker-registry context-service-pull \
  --docker-server=registry.example.com --docker-username=... --docker-password=...
```

Then set either `CS_HELPER_IMAGE_PULL_SECRETS=context-service-pull` on the Deployment, or create a
ServiceAccount with that Secret in `imagePullSecrets` in each namespace and set
`CS_HELPER_SERVICE_ACCOUNT` to its name. A missing or wrong Secret fails the upload with the
kubelet's pull error and a hint to set these variables.

## Test it on Kind

`make kind-upload-e2e` creates or reuses the quickstart cluster and runs
[`hack/kind-upload-e2e.sh`](../hack/kind-upload-e2e.sh). The script creates the
`context-service-control-plane` Secret if it is missing and acts for the quickstart's `user:demo`:
delegated control-plane calls name that subject, and `contextctl` uses its demo token. It uploads a
packed bundle, reads it as a non-root consumer through a read-only mount, freezes it, and exports
it. It also checks that an invalid bundle, a reused capability, a new capability after freeze, and a
sync push to the frozen Context are all rejected. Set `KIND_CLUSTER_NAME` and `CONTEXT_SERVICE_PORT`
to use another cluster.

## Replicas

Run exactly one Context Service replica (`replicas: 1` in `deploy/context-service.yaml`). Three
pieces of upload state live in each process's memory:

- **Capability record.** Whether a capability was issued, is in use, or was redeemed. The token's
  signature is not enough on its own: a replica that did not issue the capability has no record of
  it and rejects the upload, so uploads behind a load balancer would fail at random.
- **Per-PVC lock.** It keeps uploads to one PVC one at a time and makes freeze fail during an
  upload. Across replicas, a freeze could race an upload.
- **Signing key**, unless it comes from the `context-service-upload-signing` Secret. Replicas
  with generated keys would reject each other's tokens.

A restart invalidates outstanding capabilities. Clients request a new one, which is cheap because
capabilities last five minutes. Multi-replica support is tracked in
[issue #95](https://github.com/rossoctl/context-service/issues/95).

