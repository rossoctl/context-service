#!/usr/bin/env bash
# End-to-end check of the managed upload flow on the quickstart Kind cluster:
# upload -> freeze -> export, plus the rejections from CS issue #45. Run it
# with `make kind-upload-e2e`, which creates or reuses the cluster first.

set -Eeuo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
readonly ROOT_DIR
readonly CLUSTER_NAME="${KIND_CLUSTER_NAME:-context-service}"
readonly KUBE_CONTEXT="kind-${CLUSTER_NAME}"
readonly HOST_PORT="${CONTEXT_SERVICE_PORT:-8080}"
readonly ENDPOINT="http://127.0.0.1:${HOST_PORT}"
readonly NAMESPACE="context-service"
# A quickstart demo subject: Moca-style calls delegate to it, and contextctl
# authenticates as it with its demo token.
readonly SUBJECT="user:demo"
readonly CONTEXT_NAME="upload-e2e-$$"
readonly CONSUMER_POD="upload-e2e-consumer-$$"
readonly CONTEXTCTL="${CONTEXTCTL:-$ROOT_DIR/bin/contextctl}"

WORK="$(mktemp -d)"
readonly WORK
TOKEN=""
DEMO_TOKEN=""
HTTP_STATUS=""
BODY=""

step() { echo "==> $*"; }
fail() { echo "FAIL: $*" >&2; exit 1; }

require() {
  command -v "$1" >/dev/null 2>&1 || fail "missing required command: $1"
}

kubectl_kind() {
  kubectl --context "$KUBE_CONTEXT" "$@"
}

# json_field JSON KEY prints the first string value for KEY.
json_field() {
  sed -n "s/.*\"$2\":\"\([^\"]*\)\".*/\1/p" <<<"$1" | head -n 1
}

# request METHOD PATH [curl args...] sets HTTP_STATUS and BODY.
# Set OUTPUT to keep the response body in a file instead.
request() {
  local method="$1" path="$2" output="${OUTPUT:-$WORK/body}"
  shift 2
  HTTP_STATUS="$(curl --silent --show-error --connect-timeout 2 --max-time 300 \
    --request "$method" --output "$output" --write-out '%{http_code}' "$@" "$ENDPOINT$path")"
  BODY=""
  [[ "$output" != "$WORK/body" ]] || BODY="$(cat "$WORK/body")"
}

# trusted METHOD PATH [curl args...] calls a control-plane route as Moca would.
trusted() {
  local method="$1" path="$2"
  shift 2
  request "$method" "$path" --header "Authorization: Bearer $TOKEN" \
    --header "X-Context-Subject: $SUBJECT" "$@"
}

expect_status() {
  local want="$1" what="$2"
  [[ "$HTTP_STATUS" == "$want" ]] || fail "$what: HTTP $HTTP_STATUS, want $want: $BODY"
}

contextctl_e2e() {
  env -u HTTPS_PROXY -u https_proxy \
    CS_URL="$ENDPOINT" CS_TOKEN="$DEMO_TOKEN" CS_NAMESPACE="$NAMESPACE" \
    CS_CONTEXT_HOME="$WORK/home" KUBECONFIG="$WORK/kubeconfig" "$CONTEXTCTL" "$@"
}

cleanup() {
  kubectl_kind -n "$NAMESPACE" delete pod "$CONSUMER_POD" --ignore-not-found --wait=false >/dev/null 2>&1 || true
  if [[ -n "$TOKEN" ]]; then
    trusted DELETE "/internal/v1/namespaces/$NAMESPACE/contexts/$CONTEXT_NAME" >/dev/null 2>&1 || true
  fi
  rm -rf "$WORK"
}
trap cleanup EXIT

# The quickstart does not configure a control-plane token. Create one, and
# restart the service if the running Pod does not have it yet.
ensure_control_plane_token() {
  local encoded
  encoded="$(kubectl_kind -n "$NAMESPACE" get secret context-service-control-plane \
    -o jsonpath='{.data.token}' 2>/dev/null || true)"
  if [[ -n "$encoded" ]]; then
    TOKEN="$(base64 --decode <<<"$encoded")"
  else
    TOKEN="$(openssl rand -hex 32)"
    kubectl_kind -n "$NAMESPACE" create secret generic context-service-control-plane \
      --from-literal=token="$TOKEN" >/dev/null
  fi
  # 401 means the running Pod has no token (or an old one).
  trusted POST "/internal/v1/namespaces/$NAMESPACE/contexts/token-probe/freeze" \
    --header 'Content-Type: application/json' --data '{"revision":"x"}'
  if [[ "$HTTP_STATUS" == "401" ]]; then
    kubectl_kind -n "$NAMESPACE" rollout restart deployment/context-service >/dev/null
    kubectl_kind -n "$NAMESPACE" rollout status deployment/context-service --timeout=2m >/dev/null
    for _ in $(seq 1 30); do
      curl --silent --fail --max-time 2 "$ENDPOINT/healthz" >/dev/null 2>&1 && break
      sleep 2
    done
    trusted POST "/internal/v1/namespaces/$NAMESPACE/contexts/token-probe/freeze" \
      --header 'Content-Type: application/json' --data '{"revision":"x"}'
    [[ "$HTTP_STATUS" != "401" ]] || fail "control-plane token is not accepted after restart"
  fi
}

issue_capability() {
  trusted POST "/v1/namespaces/$NAMESPACE/contexts/$CONTEXT_NAME/upload-capabilities"
}

upload() {
  local url="$1" token="$2" file="$3"
  request PUT "$url" --header "Authorization: Bearer $token" \
    --header 'Content-Type: application/vnd.rossoctl.context' --data-binary "@$file"
}

main() {
  local cap_url cap_token revision workspace_path logs output

  require kubectl
  require kind
  require curl
  require openssl
  [[ -x "$CONTEXTCTL" ]] || fail "bin/contextctl is missing; run 'make build' first"
  unset HTTPS_PROXY https_proxy
  curl --silent --fail --max-time 5 "$ENDPOINT/healthz" >/dev/null ||
    fail "Context Service is not reachable at $ENDPOINT; run 'make kind-up' first"
  # contextctl sync uses kubectl directly; give it this cluster only.
  kind get kubeconfig --name "$CLUSTER_NAME" >"$WORK/kubeconfig"
  ensure_control_plane_token
  DEMO_TOKEN="$(KIND_CLUSTER_NAME="$CLUSTER_NAME" "$ROOT_DIR/hack/kind-quickstart.sh" token "$SUBJECT")" ||
    fail "no demo token for $SUBJECT; run 'make kind-up' to create the demo token Secret"

  step "Pack a workspace bundle"
  mkdir -p "$WORK/src/bin" "$WORK/home"
  echo "hello from upload-e2e" >"$WORK/src/README.md"
  printf '#!/bin/sh\necho executable-ok\n' >"$WORK/src/bin/run.sh"
  chmod 755 "$WORK/src/bin/run.sh"
  contextctl_e2e ctx pack "$WORK/src" -o "$WORK/bundle.context" --name "$CONTEXT_NAME" >/dev/null
  head -c 4096 /dev/urandom >"$WORK/garbage.context"

  step "Create Context $CONTEXT_NAME through the control-plane API"
  trusted POST /internal/v1/contexts --header 'Content-Type: application/json' \
    --data "{\"name\":\"$CONTEXT_NAME\",\"namespace\":\"$NAMESPACE\",\"type\":\"workspace\",\"storage\":{\"backend\":\"pvc\",\"size\":\"128Mi\",\"accessMode\":\"ReadWriteOnce\",\"storageClass\":\"local-path\"}}"
  expect_status 201 "create context"

  step "Reject an invalid bundle without publishing a revision"
  issue_capability
  expect_status 201 "issue capability for invalid bundle"
  upload "$(json_field "$BODY" uploadUrl)" "$(json_field "$BODY" token)" "$WORK/garbage.context"
  [[ "$HTTP_STATUS" == 4* ]] || fail "invalid bundle: HTTP $HTTP_STATUS, want 4xx: $BODY"
  trusted GET "/v1/namespaces/$NAMESPACE/contexts/$CONTEXT_NAME"
  expect_status 200 "get context after invalid upload"
  [[ -z "$(json_field "$BODY" currentRevision)" ]] || fail "invalid upload published a revision: $BODY"

  step "Upload the bundle with a one-time capability"
  issue_capability
  expect_status 201 "issue capability"
  cap_url="$(json_field "$BODY" uploadUrl)"
  cap_token="$(json_field "$BODY" token)"
  upload "$cap_url" "$cap_token" "$WORK/bundle.context"
  expect_status 201 "upload bundle"
  revision="$(json_field "$BODY" revision)"
  workspace_path="$(json_field "$BODY" workspacePath)"
  [[ "$revision" =~ ^[0-9a-f]{64}$ ]] || fail "upload returned no revision: $BODY"
  echo "    revision $revision"

  step "Reject reuse of the capability"
  upload "$cap_url" "$cap_token" "$WORK/bundle.context"
  expect_status 401 "reused capability"

  step "Read the revision as a non-root consumer through a read-only mount"
  kubectl_kind -n "$NAMESPACE" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Pod
metadata:
  name: $CONSUMER_POD
spec:
  restartPolicy: Never
  securityContext:
    runAsNonRoot: true
    runAsUser: 1000
    runAsGroup: 1000
  containers:
    - name: consumer
      image: busybox:1.36
      command:
        - sh
        - -c
        - |
          set -e
          root=/context/$workspace_path/workspace
          cat "\$root/README.md"
          "\$root/bin/run.sh"
          ls /context/.context-service/materialized
          if touch /context/write-probe 2>/dev/null; then echo writable; exit 1; fi
          echo read-only-ok
      volumeMounts:
        - {name: context, mountPath: /context, readOnly: true}
  volumes:
    - name: context
      persistentVolumeClaim: {claimName: context-$CONTEXT_NAME, readOnly: true}
EOF
  kubectl_kind -n "$NAMESPACE" wait --for=jsonpath='{.status.phase}'=Succeeded \
    "pod/$CONSUMER_POD" --timeout=2m >/dev/null ||
    fail "consumer Pod did not succeed: $(kubectl_kind -n "$NAMESPACE" logs "$CONSUMER_POD" 2>&1)"
  logs="$(kubectl_kind -n "$NAMESPACE" logs "$CONSUMER_POD")"
  for expected in "hello from upload-e2e" executable-ok read-only-ok; do
    grep -Fq "$expected" <<<"$logs" || fail "consumer output missing '$expected': $logs"
  done
  # Only the valid upload is visible; the invalid one left no revision behind.
  [[ "$(grep -Ec '^[0-9a-f]{64}$' <<<"$logs")" == 1 ]] || fail "unexpected materialized revisions: $logs"
  kubectl_kind -n "$NAMESPACE" delete pod "$CONSUMER_POD" --wait=true >/dev/null

  step "Freeze the revision"
  trusted POST "/internal/v1/namespaces/$NAMESPACE/contexts/$CONTEXT_NAME/freeze" \
    --header 'Content-Type: application/json' --data "{\"revision\":\"$revision\"}"
  expect_status 200 "freeze"
  [[ "$(json_field "$BODY" frozenRevision)" == "$revision" ]] || fail "freeze response: $BODY"

  step "Reject new upload capabilities on the frozen Context"
  issue_capability
  expect_status 409 "capability after freeze"

  step "Reject a direct PVC sync push to the frozen Context"
  contextctl_e2e ctx create local-e2e --type workspace --backend filesystem >/dev/null
  if output="$(contextctl_e2e ctx sync push local-e2e --remote-name "$CONTEXT_NAME" 2>&1)"; then
    fail "sync push to a frozen Context succeeded: $output"
  fi
  grep -Fq "is frozen" <<<"$output" || fail "sync push failed for another reason: $output"
  if [[ -n "$(kubectl_kind -n "$NAMESPACE" get pods -l context.rossoctl.io/purpose=sync -o name)" ]]; then
    fail "sync push created a helper Pod for a frozen Context"
  fi

  step "Export the frozen revision and verify it"
  OUTPUT="$WORK/export.context" trusted GET \
    "/internal/v1/namespaces/$NAMESPACE/contexts/$CONTEXT_NAME/revisions/$revision/bundle"
  expect_status 200 "export"
  # Import verifies the bundle's checksums; then compare its files with the source.
  contextctl_e2e ctx import "$WORK/export.context" --name exported-e2e >/dev/null
  diff -r "$WORK/src" "$WORK/home/exported-e2e/workspace" >/dev/null ||
    fail "exported files differ from the uploaded ones: $(diff -r "$WORK/src" "$WORK/home/exported-e2e/workspace" 2>&1)"
  [[ -x "$WORK/home/exported-e2e/workspace/bin/run.sh" ]] || fail "exported bundle lost the executable bit"

  echo "Upload e2e passed: upload -> freeze -> export, with rejections enforced"
}

main "$@"
