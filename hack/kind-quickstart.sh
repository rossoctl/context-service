#!/usr/bin/env bash

set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly ROOT_DIR
readonly CLUSTER_NAME="${KIND_CLUSTER_NAME:-context-service}"
readonly KUBE_CONTEXT="kind-${CLUSTER_NAME}"
readonly HOST_PORT="${CONTEXT_SERVICE_PORT:-8080}"
IMAGE="context-service:kind-$(date -u +%Y%m%d%H%M%S)-$$"
readonly IMAGE
readonly NAMESPACE="context-service"
readonly DEMO_TOKENS_SECRET="context-service-demo-tokens"
# Static bearer tokens for these subjects are generated once per cluster (demo only).
readonly DEMO_SUBJECTS=(user:demo user:owner user:alice user:bob agent:reader agent:writer agent:outsider)
readonly DEFAULT_DEMO_SUBJECT="user:demo"
readonly LOCAL_PATH_VERSION="v0.0.37"
readonly LOCAL_PATH_MANIFEST="https://raw.githubusercontent.com/rancher/local-path-provisioner/${LOCAL_PATH_VERSION}/deploy/local-path-storage.yaml"

# Set DOCKER_BUILD_FLAGS to --load when using Podman
DOCKER_BUILD_FLAGS=${DOCKER_BUILD_FLAGS:-""}

usage() {
  cat <<'EOF'
Usage: hack/kind-quickstart.sh [up|demo|demo-clean|smoke|env [SUBJECT]|token [SUBJECT]|down]

  up      Create or reuse a Kind cluster and deploy Context Service.
  demo    Create example contexts, mount them in a Pod, then show their status.
  demo-clean
          Delete the example resources but keep the Kind cluster.
  smoke   Verify authentication, scoped RBAC, storage discovery, and a context PVC lifecycle.
  env     Print CS_URL and CS_TOKEN exports for a demo subject (default user:demo):
            eval "$(hack/kind-quickstart.sh env)"
  token   Print the demo token for SUBJECT (default user:demo).
  down    Delete the quickstart Kind cluster.

Environment:
  KIND_CLUSTER_NAME      Cluster name (default: context-service)
  CONTEXT_SERVICE_PORT   Host port for the service (default: 8080)
  DOCKER_BUILD_FLAGS     Additional Docker build flags (for example: --load)
EOF
}

require() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "missing required command: $1" >&2
    exit 1
  fi
}

kubectl_kind() {
  kubectl --context "$KUBE_CONTEXT" "$@"
}

wait_for_http() {
  local endpoint="$1"
  local attempts=60
  local response

  for ((attempt = 1; attempt <= attempts; attempt++)); do
    if response="$(curl --silent --show-error --fail --connect-timeout 2 --max-time 5 "$endpoint" 2>/dev/null)"; then
      printf '%s' "$response"
      return 0
    fi
    sleep 2
  done

  echo "timed out waiting for $endpoint" >&2
  return 1
}

create_cluster() {
  local cluster_config
  local mapped_port

  if ! [[ "$HOST_PORT" =~ ^[0-9]+$ ]] || ((HOST_PORT < 1 || HOST_PORT > 65535)); then
    echo "CONTEXT_SERVICE_PORT must be an integer from 1 to 65535" >&2
    exit 1
  fi

  if kind get clusters 2>/dev/null | grep -Fxq "$CLUSTER_NAME"; then
    mapped_port="$(docker inspect "${CLUSTER_NAME}-control-plane" \
      --format '{{(index (index .HostConfig.PortBindings "30080/tcp") 0).HostPort}}' 2>/dev/null || true)"
    if [[ "$mapped_port" != "$HOST_PORT" ]]; then
      echo "Kind cluster $CLUSTER_NAME maps Context Service to port ${mapped_port:-none}, not $HOST_PORT" >&2
      echo "Run 'make kind-down' before changing CONTEXT_SERVICE_PORT" >&2
      exit 1
    fi
    echo "Reusing Kind cluster $CLUSTER_NAME"
    return
  fi

  cluster_config="$(mktemp)"
  trap 'rm -f "${cluster_config:-}"' RETURN
  sed "s/hostPort: 8080/hostPort: ${HOST_PORT}/" \
    "$ROOT_DIR/deploy/kind/cluster.yaml" >"$cluster_config"
  kind create cluster --name "$CLUSTER_NAME" --config "$cluster_config" --wait 2m
}

up() {
  require docker
  require kind
  require kubectl
  require curl

  docker info >/dev/null
  create_cluster

  kubectl_kind apply -f "$LOCAL_PATH_MANIFEST"
  kubectl_kind -n local-path-storage rollout status deployment/local-path-provisioner --timeout=2m

  docker build ${DOCKER_BUILD_FLAGS} --tag "$IMAGE" "$ROOT_DIR"
  kind load docker-image --name "$CLUSTER_NAME" "$IMAGE"

  kubectl_kind apply -f "$ROOT_DIR/deploy/kind/namespace.yaml"
  kubectl_kind apply -f "$ROOT_DIR/deploy/context-service.yaml"
  kubectl_kind apply -f "$ROOT_DIR/deploy/context-service-admission-policy.yaml"
  # Remove any cluster-wide grant of the namespaced permissions; apply does not
  # delete objects that are no longer in the manifest.
  kubectl_kind delete clusterrolebinding,clusterrole context-service-workspaces --ignore-not-found >/dev/null
  kubectl_kind -n "$NAMESPACE" set image deployment/context-service \
    context-service="$IMAGE"
  ensure_demo_tokens
  kubectl_kind -n "$NAMESPACE" set env deployment/context-service --from="secret/$DEMO_TOKENS_SECRET"
  # Demo only: a NodePort exposes the API on the node, and static demo tokens never expire.
  # Production deployments keep the ClusterIP Service and use CS_OIDC_ISSUER (docs/authentication.md).
  kubectl_kind -n "$NAMESPACE" patch service context-service --type merge \
    --patch '{"metadata":{"labels":{"context.rossoctl.io/demo-only":"true"},"annotations":{"context.rossoctl.io/demo-only":"NodePort for the Kind quickstart; do not use in production"}},"spec":{"type":"NodePort","ports":[{"name":"http","port":8080,"targetPort":"http","nodePort":30080}]}}'
  kubectl_kind -n "$NAMESPACE" rollout status deployment/context-service --timeout=2m
  wait_for_http "http://127.0.0.1:${HOST_PORT}/healthz" >/dev/null

  echo "Context Service is ready at http://127.0.0.1:${HOST_PORT} (demo-only NodePort)"
  echo "Point contextctl at it with: eval \"\$(hack/kind-quickstart.sh env)\""
}

random_token() {
  od -An -tx1 -N24 /dev/urandom | tr -d ' \n'
}

# ensure_demo_tokens creates the demo token Secret once and keeps it across 'up' runs.
ensure_demo_tokens() {
  local entries=() subject
  if kubectl_kind -n "$NAMESPACE" get secret "$DEMO_TOKENS_SECRET" >/dev/null 2>&1; then
    return
  fi
  for subject in "${DEMO_SUBJECTS[@]}"; do
    entries+=("${subject}=$(random_token)")
  done
  kubectl_kind -n "$NAMESPACE" create secret generic "$DEMO_TOKENS_SECRET" \
    --from-literal=CS_DEMO_TOKENS="$(IFS=,; echo "${entries[*]}")" >/dev/null
  kubectl_kind -n "$NAMESPACE" label secret "$DEMO_TOKENS_SECRET" context.rossoctl.io/demo-only=true >/dev/null
}

demo_token() {
  local subject="${1:-$DEFAULT_DEMO_SUBJECT}" entries token
  entries="$(kubectl_kind -n "$NAMESPACE" get secret "$DEMO_TOKENS_SECRET" \
    -o jsonpath='{.data.CS_DEMO_TOKENS}' | base64 --decode)"
  token="$(tr ',' '\n' <<<"$entries" | sed -n "s/^${subject}=//p")"
  if [[ -z "$token" ]]; then
    echo "no demo token for $subject; known subjects: ${DEMO_SUBJECTS[*]}" >&2
    return 1
  fi
  printf '%s\n' "$token"
}

print_env() {
  local token
  token="$(demo_token "${1:-}")"
  printf 'export CS_URL=%q\nexport CS_TOKEN=%q\nexport CS_STORAGE_CLASS=local-path\n' \
    "http://127.0.0.1:${HOST_PORT}" "$token"
}

contextctl_demo() {
  CS_URL="http://127.0.0.1:${HOST_PORT}" CS_TOKEN="$(demo_token)" CS_STORAGE_CLASS=local-path \
    "$ROOT_DIR/bin/contextctl" "$@"
}

demo_exists() {
  contextctl_demo "$1" get "$2" >/dev/null 2>&1
}

create_demo_context() {
  local name="$1"
  local type="$2"
  local size="$3"

  if demo_exists ctx "$name"; then
    echo "Reusing context $name"
    return
  fi
  contextctl_demo ctx create "$name" --type "$type" --size "$size" >/dev/null
}

demo_clean() {
  require kubectl
  require curl
  if [[ ! -x "$ROOT_DIR/bin/contextctl" ]]; then
    echo "bin/contextctl is missing; run 'make build' first" >&2
    exit 1
  fi

  wait_for_http "http://127.0.0.1:${HOST_PORT}/healthz" >/dev/null
  kubectl_kind -n "$NAMESPACE" delete pod demo-agent --ignore-not-found --wait=true >/dev/null
  for context_name in demo-workspace demo-memory demo-artifacts; do
    contextctl_demo ctx delete "$context_name" >/dev/null 2>&1 || true
  done
  echo "Demo resources deleted"
}

demo() {
  require kubectl
  require curl
  if [[ ! -x "$ROOT_DIR/bin/contextctl" ]]; then
    echo "bin/contextctl is missing; run 'make build' first" >&2
    exit 1
  fi

  wait_for_http "http://127.0.0.1:${HOST_PORT}/healthz" >/dev/null

  echo "Creating example contexts..."
  create_demo_context demo-workspace workspace 1Gi
  create_demo_context demo-memory memory 256Mi
  create_demo_context demo-artifacts artifacts 512Mi

  kubectl_kind -n "$NAMESPACE" apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: Pod
metadata:
  name: demo-agent
  labels:
    app.kubernetes.io/name: context-service-demo
spec:
  restartPolicy: Never
  containers:
    - name: agent
      image: busybox:1.36
      command: ["sh", "-c", "sleep infinity"]
      volumeMounts:
        - {name: workspace, mountPath: /workspace}
        - {name: memory, mountPath: /memory}
        - {name: artifacts, mountPath: /artifacts}
  volumes:
    - name: workspace
      persistentVolumeClaim: {claimName: context-demo-workspace}
    - name: memory
      persistentVolumeClaim: {claimName: context-demo-memory}
    - name: artifacts
      persistentVolumeClaim: {claimName: context-demo-artifacts}
EOF
  kubectl_kind -n "$NAMESPACE" wait --for=condition=Ready pod/demo-agent --timeout=2m >/dev/null

  contextctl_demo status
  echo
  echo "Explore with: contextctl status"
  echo "Clean up with: make kind-demo-clean"
}

# check_rbac asserts the service account is scoped to its managed namespace.
check_rbac() {
  local account="system:serviceaccount:${NAMESPACE}:context-service"
  local check verb resource namespace want got
  for check in \
    "create pods $NAMESPACE yes" "create pods/exec $NAMESPACE yes" "delete persistentvolumeclaims $NAMESPACE yes" \
    "list storageclasses - yes" \
    "create pods kube-system no" "create pods/exec default no" "get configmaps kube-system no" \
    "list persistentvolumeclaims default no" "get secrets $NAMESPACE no"; do
    read -r verb resource namespace want <<<"$check"
    if [[ "$namespace" == "-" ]]; then
      got="$(kubectl_kind auth can-i "$verb" "$resource" --as "$account" 2>/dev/null || true)"
    else
      got="$(kubectl_kind auth can-i "$verb" "$resource" -n "$namespace" --as "$account" 2>/dev/null || true)"
    fi
    if [[ "$got" != "$want" ]]; then
      echo "RBAC check failed: can-i $verb $resource in ${namespace} = $got, want $want" >&2
      exit 1
    fi
  done

  # The admission policy rejects Pods that are not helper-shaped.
  local denial
  denial="$(kubectl_kind -n "$NAMESPACE" run rbac-probe --image=busybox:1.36 --restart=Never \
    --as "$account" --dry-run=server -- true 2>&1 || true)"
  if ! grep -q "context-service-helper-pods" <<<"$denial"; then
    echo "admission policy did not reject a non-helper Pod: $denial" >&2
    exit 1
  fi
}

smoke() {
  local endpoint="http://127.0.0.1:${HOST_PORT}"
  local context_name="quickstart-$$"
  local consumer_name="context-${context_name}-consumer"
  local response

  require kubectl
  require curl
  if [[ ! -x "$ROOT_DIR/bin/contextctl" ]]; then
    echo "bin/contextctl is missing; run 'make build' first" >&2
    exit 1
  fi

  wait_for_http "$endpoint/healthz" >/dev/null
  local token auth status
  token="$(demo_token)"
  auth="Authorization: Bearer $token"

  # The public API refuses callers without a token, and ignores a forged subject header.
  status="$(curl --silent --output /dev/null --write-out '%{http_code}' --connect-timeout 2 --max-time 10 \
    --header 'X-Context-Subject: user:owner' "$endpoint/v1/storage-classes")"
  if [[ "$status" != "401" ]]; then
    echo "unauthenticated request returned $status, want 401" >&2
    exit 1
  fi
  response="$(curl --silent --show-error --fail --connect-timeout 2 --max-time 10 \
    --header "$auth" --header 'X-Context-Subject: user:owner' "$endpoint/v1/whoami")"
  if ! grep -q "\"subject\":\"$DEFAULT_DEMO_SUBJECT\"" <<<"$response"; then
    echo "whoami returned an unexpected subject: $response" >&2
    exit 1
  fi

  response="$(curl --silent --show-error --fail --connect-timeout 2 --max-time 10 \
    --header "$auth" "$endpoint/v1/storage-classes")"
  if ! grep -q '"name":"local-path"' <<<"$response"; then
    echo "local-path StorageClass was not returned: $response" >&2
    exit 1
  fi

  check_rbac

  cleanup_smoke() {
    kubectl_kind -n "$NAMESPACE" delete pod "$consumer_name" --ignore-not-found --wait=false >/dev/null 2>&1 || true
    curl --silent --show-error --connect-timeout 2 --max-time 10 --request DELETE --header "$auth" \
      "$endpoint/v1/namespaces/$NAMESPACE/contexts/$context_name" >/dev/null 2>&1 || true
  }
  trap cleanup_smoke EXIT

  response="$(curl --silent --show-error --fail \
    --connect-timeout 2 --max-time 10 \
    --header "$auth" --header 'Content-Type: application/json' \
    --data "{\"name\":\"$context_name\",\"namespace\":\"$NAMESPACE\",\"type\":\"workspace\",\"storage\":{\"backend\":\"pvc\",\"size\":\"128Mi\",\"accessMode\":\"ReadWriteOnce\",\"storageClass\":\"local-path\"}}" \
    "$endpoint/v1/contexts")"
  if ! grep -q "\"name\":\"$context_name\"" <<<"$response"; then
    echo "context creation returned an unexpected response: $response" >&2
    exit 1
  fi

  kubectl_kind -n "$NAMESPACE" apply -f - <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: $consumer_name
spec:
  restartPolicy: Never
  containers:
    - name: consumer
      image: busybox:1.36
      command: ["sh", "-c", "echo quickstart > /context/ready && sleep 3600"]
      volumeMounts:
        - name: context
          mountPath: /context
  volumes:
    - name: context
      persistentVolumeClaim:
        claimName: context-$context_name
EOF

  kubectl_kind -n "$NAMESPACE" wait --for=condition=Ready "pod/$consumer_name" --timeout=2m
  kubectl_kind -n "$NAMESPACE" wait --for=jsonpath='{.status.phase}'=Bound "pvc/context-$context_name" --timeout=2m

  response="$(curl --silent --show-error --fail --connect-timeout 2 --max-time 10 \
    --header "$auth" "$endpoint/v1/namespaces/$NAMESPACE/contexts/$context_name")"
  if ! grep -q '"status":"ready"' <<<"$response"; then
    echo "context did not become ready: $response" >&2
    exit 1
  fi

  kubectl_kind -n "$NAMESPACE" delete pod "$consumer_name" --wait=true >/dev/null
  curl --silent --show-error --fail --connect-timeout 2 --max-time 10 --request DELETE --header "$auth" \
    "$endpoint/v1/namespaces/$NAMESPACE/contexts/$context_name" >/dev/null
  kubectl_kind -n "$NAMESPACE" wait --for=delete "pvc/context-$context_name" --timeout=2m

  trap - EXIT

  echo "Smoke test passed: context storage lifecycle is working"
}

down() {
  require kind
  kind delete cluster --name "$CLUSTER_NAME"
}

case "${1:-up}" in
  up) up ;;
  demo) demo ;;
  demo-clean) demo_clean ;;
  smoke) smoke ;;
  env) print_env "${2:-}" ;;
  token) demo_token "${2:-}" ;;
  down) down ;;
  -h|--help|help) usage ;;
  *) usage >&2; exit 2 ;;
esac
