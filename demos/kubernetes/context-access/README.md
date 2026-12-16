# Context access

Start the Kind environment, then create a private context as its owner. The quickstart issues a
demo token for each subject used below:

```sh
make kind-up
eval "$(hack/kind-quickstart.sh env user:owner)"
contextctl whoami
contextctl ctx create private --type state
```

Give one agent read-only access and another read-write access, then call the API as each agent
with its own token:

```sh
contextctl ctx grant private --subject agent:reader --permissions read,attach
contextctl ctx grant private --subject agent:writer --permissions read,write,attach

CS_TOKEN=$(hack/kind-quickstart.sh token agent:reader) contextctl ctx access private
CS_TOKEN=$(hack/kind-quickstart.sh token agent:writer) contextctl ctx access private
CS_TOKEN=$(hack/kind-quickstart.sh token agent:outsider) contextctl ctx list --backend pvc
```

The demo tokens are static and for the Kind quickstart only. See
[Authentication](../../../docs/authentication.md).

Create a real Pod that mounts the context read-only:

```sh
kubectl apply -f demos/kubernetes/context-access/reader-pod.yaml
kubectl -n context-service wait --for=condition=Ready pod/context-reader --timeout=90s
contextctl ctx consumers private
```

Deletion is blocked while the Pod is using the context:

```sh
contextctl ctx delete private
kubectl -n context-service delete pod/context-reader
contextctl ctx delete private
```

The first delete should return `409 Conflict`; the second succeeds.
