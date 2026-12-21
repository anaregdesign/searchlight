#!/usr/bin/env bash
# Adapted from Flashlight's disposable kind check. See ../LICENSE.flashlight.
# With no arguments build the current checkout. With a package, use its image.
set -euo pipefail
if (( $# > 1 )); then
    echo 'usage: deploy/helm/kind-smoke.sh [absolute-path-to-released-chart.tgz]' >&2
    exit 2
fi
cd -- "$(dirname -- "$0")/../.."
export GOWORK="$PWD/go.work"
work=$(mktemp -d "${TMPDIR:-/tmp}/searchlight-kind.XXXXXXXX")
export KUBECONFIG="$work/kubeconfig" KIND_EXPERIMENTAL_PROVIDER=docker
unset HELM_KUBEAPISERVER HELM_KUBECONTEXT HELM_KUBETOKEN SEARCHLIGHT_TEST_RESTART
cluster="searchlight-$(openssl rand -hex 8)"
release=searchlight
namespace=chart-test
forward_pid=
local_image=
created=false
kube() {
    kubectl --context "kind-$cluster" --namespace "$namespace" "$@"
}
stop_forward() {
    if [[ -n "$forward_pid" ]]; then
        kill "$forward_pid" 2>/dev/null || true
        wait "$forward_pid" 2>/dev/null || true
        forward_pid=
    fi
}
cleanup() {
    local status=$?
    stop_forward
    if (( status != 0 )) && [[ -s "$KUBECONFIG" ]]; then
        kube get pods,pvc,jobs -o wide >&2 || true
        kube get events --sort-by=.lastTimestamp | tail -25 >&2 || true
        kube logs -l "app.kubernetes.io/instance=$release" --max-log-requests=20 \
            --prefix --tail=10 --pod-running-timeout=3s >&2 || true
    fi
    if [[ $created == true ]]; then
        kind delete cluster --name "$cluster" --kubeconfig "$KUBECONFIG" || status=1
    fi
    if [[ -n $local_image ]]; then
        docker image rm "$local_image" >/dev/null 2>&1 || true
    fi
    rm -rf -- "$work"
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

flags=(--kube-context "kind-$cluster" --namespace "$namespace" --wait --wait-for-jobs --timeout 6m)
if (( $# == 0 )); then
    helm package deploy/helm/searchlight-hitch --destination "$work"
    archive=("$work"/searchlight-hitch-*.tgz)
    chart="${archive[0]}"
    local_image="$cluster:integration"
    docker build --tag "$local_image" .
    flags+=(--set-string "server.image=$local_image")
else
    chart=$1
    test -f "$chart"
fi
export SEARCHLIGHT_TEST_DIR="$work/pki"
deploy/test-pki.sh "$SEARCHLIGHT_TEST_DIR"
clusters=$(kind get clusters)
if grep -Fxq "$cluster" <<<"$clusters"; then
    echo "Cluster already exists: $cluster" >&2
    exit 1
fi
created=true
kind create cluster --name "$cluster" --kubeconfig "$KUBECONFIG" --wait 4m \
    --image kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5 --config=- <<'KIND'
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes:
  - role: control-plane
  - role: worker
  - role: worker
  - role: worker
KIND
if [[ -n $local_image ]]; then
    kind load docker-image --name "$cluster" "$local_image"
fi
kube create namespace "$namespace"
kube create secret generic "$release-cluster" --from-literal=incarnation="$(openssl rand -hex 16)"
kube create secret generic "$release-gateway-signing" --from-file="$work/pki/signing-key"
kube create secret generic "$release-cursor" --from-file="$work/pki/cursor-key"
for role in store-1 store-2 store-3 coordinator client gateway server; do
    kube create secret generic "$release-$role-tls" --from-file="$work/pki/$role"
done

run_sdk() {
    local port i
    : >"$work/forward.log"
    kubectl --context "kind-$cluster" --namespace "$namespace" port-forward \
        --address 127.0.0.1 "service/$release" :8080 >"$work/forward.log" 2>&1 &
    forward_pid=$!
    for ((i=0; i<100; i++)); do
        port=$(sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]*\) -> .*/\1/p' "$work/forward.log")
        [[ -n "$port" ]] && break
        kill -0 "$forward_pid" 2>/dev/null || break
        sleep 0.2
    done
    if [[ -z "$port" ]]; then
        cat "$work/forward.log" >&2
        return 1
    fi
    SEARCHLIGHT_TEST_URL="https://127.0.0.1:$port" SEARCHLIGHT_TEST_PEER_URL="https://127.0.0.1:$port" \
        go test -count=1 -v -run '^TestIntegration' ./sdks/go
    stop_forward
}

helm install "$release" "$chart" "${flags[@]}"
kube get "job/$release-init" -o json | jq -e '.status.succeeded == 1'
kube get pods -l app.kubernetes.io/component=store -o json | jq -e \
    '[.items[].spec.nodeName] | unique | length == 3'
run_sdk

# No initialization during the rolling switch. Only the Gateways have Store credentials.
helm upgrade "$release" "$chart" "${flags[@]}" --set server.replicas=2,hitch.mode=gateway
for dep in "$release" "$release-maintain" "$release-gateway"; do
    kube rollout status "deployment/$dep" --timeout=2m
done
kube get "deployment/$release" "deployment/$release-maintain" -o json | jq -e '
    all(.items[].spec.template.spec;
        ([.volumes[].secret.secretName] | index("searchlight-coordinator-tls") == null) and
        ([.containers[0].env[].name] | index("SEARCHLIGHT_HITCH_SEEDS") == null))'
kube get jobs -o json | jq -e '.items | length == 0'
kube get "networkpolicy/$release-gateway" -o json | jq -e \
    '.spec.podSelector.matchLabels["hitch-route"] == "gateway"'
export SEARCHLIGHT_TEST_RESTART=1
run_sdk

helm uninstall "$release" --namespace "$namespace" --kube-context "kind-$cluster" --wait
kube get pvc -o json | jq -e '(.items | length) == 3 and all(.items[]; .status.phase == "Bound")'
helm install "$release" "$chart" "${flags[@]}" --set initialize=false
kube get jobs -o json | jq -e '.items | length == 0'
run_sdk
