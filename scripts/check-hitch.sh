#!/usr/bin/env bash
# Build or exercise a release image against a fresh three-Store cluster.
set -euo pipefail
if (( $# == 0 )); then
    "$0" direct
    exec "$0" gateway
fi
if [[ $1 != direct && $1 != gateway ]] || (( $# > 2 )) || [[ $# == 2 && $2 != --serve ]]; then
    echo 'usage: scripts/check-hitch.sh [direct|gateway [--serve]]' >&2
    exit 2
fi
cd -- "$(dirname -- "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/searchlight-compose.XXXXXXXX")
work=$(cd "$work" && pwd -P)
project="searchlight-$(openssl rand -hex 8)"
export SEARCHLIGHT_HITCH_MODE=$1 SEARCHLIGHT_TEST_DIR="$work/pki"
export INCARNATION="$(openssl rand -hex 16)"
local_image="$project:integration"
export SEARCHLIGHT_TEST_IMAGE=${SEARCHLIGHT_TEST_IMAGE:-$local_image}
unset SEARCHLIGHT_HITCH_SEEDS SEARCHLIGHT_HITCH_ENDPOINT SEARCHLIGHT_TEST_RESTART COMPOSE_PROFILES
infrastructure=(store-1 store-2 store-3)
if [[ $1 == gateway ]]; then
    export STORE_NET=stores HITCH_IDENTITY=client SEARCHLIGHT_HITCH_ENDPOINT=https://gateway:8443
    export COMPOSE_PROFILES=gateway
    infrastructure+=(gateway)
else
    export STORE_NET=edge HITCH_IDENTITY=coordinator
    export SEARCHLIGHT_HITCH_SEEDS='["https://store-1:8443","https://store-2:8443","https://store-3:8443"]'
fi
files=(--file deploy/compose/compose.yaml)
if [[ -n ${SEARCHLIGHT_TEST_SUBNET:-} || -n ${SEARCHLIGHT_TEST_STORE_SUBNET:-} ]]; then
    files+=(--file deploy/compose/subnet.yaml)
fi
compose() {
    docker compose --project-name "$project" "${files[@]}" "$@"
}
cleanup() {
    local status=$?
    if (( status != 0 )); then
        compose logs --tail 25 >&2 || true
    fi
    compose down --volumes --remove-orphans --timeout 5 || status=1
    if [[ $SEARCHLIGHT_TEST_IMAGE == "$local_image" ]]; then
        docker image rm "$local_image" >/dev/null 2>&1 || true
    fi
    rm -rf -- "$work"
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

if [[ $SEARCHLIGHT_TEST_IMAGE == "$local_image" ]]; then
    docker build --tag "$local_image" .
fi
deploy/test-pki.sh "$SEARCHLIGHT_TEST_DIR"
compose up --detach "${infrastructure[@]}"
if [[ $1 == gateway ]]; then
    docker network inspect "${project}_stores" | jq -e '
        .[0].Internal and (.[0].Containers | length == 4)' >/dev/null
fi
# A retry verifies the same immutable manifest after the Catalog elects a leader.
for ((i=0; ; i++)); do
    if compose run --rm --no-deps initialize >"$work/init.log" 2>&1; then
        break
    fi
    if (( i >= 15 )); then
        cat "$work/init.log" >&2
        exit 1
    fi
    sleep 1
done
compose run --rm --no-deps initialize
compose up --detach server peer maintenance
if [[ $1 == gateway ]]; then
    docker inspect $(compose ps -q server peer maintenance) | jq -e --arg net "${project}_edge" '
        length == 3 and all(.[]; (.NetworkSettings.Networks | keys) == [$net] and
          (.Config.Env | all(startswith("SEARCHLIGHT_HITCH_SEEDS=") | not)) and
          (.Mounts | all(.Source | endswith("/coordinator") | not)))' >/dev/null
fi
wait_status() {
    local url=$1 want=$2 code i
    for ((i=0; i<60; i++)); do
        if code=$(curl --disable --silent --noproxy '*' --max-time 4 --output /dev/null \
            --write-out '%{http_code}' --cacert "$SEARCHLIGHT_TEST_DIR/server/ca.pem" "$url") &&
            [[ $code == "$want" ]]; then
            return
        fi
        sleep 0.5
    done
    echo "Expected HTTP $want from $url, got $code" >&2
    return 1
}
wait_servers() {
    SEARCHLIGHT_TEST_URL="https://$(compose port server 8080)"
    SEARCHLIGHT_TEST_PEER_URL="https://$(compose port peer 8080)"
    export SEARCHLIGHT_TEST_URL SEARCHLIGHT_TEST_PEER_URL
    wait_status "$SEARCHLIGHT_TEST_URL/readyz" 204
    wait_status "$SEARCHLIGHT_TEST_PEER_URL/readyz" 204
    test -n "$(compose ps --status running -q maintenance)"
}
wait_servers
if [[ ${2:-} == --serve ]]; then
    printf 'Searchlight %s\nWriter credentials %s/writer\nStop with Ctrl+C.\n' \
        "$SEARCHLIGHT_TEST_URL" "$SEARCHLIGHT_TEST_DIR"
    compose logs --follow server peer maintenance
    exit
fi

go test -count=1 -v -run '^TestIntegration' ./sdk
compose restart --timeout 20 server peer
wait_servers
SEARCHLIGHT_TEST_RESTART=1 go test -count=1 -v -run '^TestIntegration' ./sdk
compose stop --timeout 5 store-1 store-2 store-3
wait_status "$SEARCHLIGHT_TEST_URL/readyz" 503
wait_status "$SEARCHLIGHT_TEST_URL/livez" 204
