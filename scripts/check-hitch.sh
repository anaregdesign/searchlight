#!/usr/bin/env bash
# Build or exercise a release image against a fresh three-Store cluster.
set -euo pipefail
if (( $# == 0 )); then
    "$0" direct
    exec "$0" gateway
fi
if [[ $1 != direct && $1 != gateway ]] || (( $# > 2 )) || [[ $# == 2 && $2 != --serve && $2 != --benchmark ]]; then
    echo 'usage: scripts/check-hitch.sh [direct|gateway [--serve|--benchmark]]' >&2
    exit 2
fi
cd -- "$(dirname -- "$0")/.."
export GOWORK="$PWD/go.work"
work=$(mktemp -d "${TMPDIR:-/tmp}/searchlight-compose.XXXXXXXX")
work=$(cd "$work" && pwd -P)
project="searchlight-$(openssl rand -hex 8)"
export SEARCHLIGHT_HITCH_MODE=$1 SEARCHLIGHT_TEST_DIR="$work/pki"
export INCARNATION="$(openssl rand -hex 16)"
export ARTICLE_PARTITIONS=2 ARTICLE_EPOCH="$(openssl rand -hex 16)"
local_image="$project:integration"
export SEARCHLIGHT_TEST_IMAGE=${SEARCHLIGHT_TEST_IMAGE:-$local_image}
unset SEARCHLIGHT_HITCH_SEEDS SEARCHLIGHT_HITCH_ENDPOINT SEARCHLIGHT_TEST_RESTART COMPOSE_PROFILES PROMETHEUS_REPOSITORY
infrastructure=(store-1 store-2 store-3)
if [[ $1 == gateway ]]; then
    export STORE_NET=stores HITCH_IDENTITY=client SEARCHLIGHT_HITCH_ENDPOINT=https://gateway:8443
    export COMPOSE_PROFILES=gateway
    infrastructure+=(gateway)
else
    export STORE_NET=edge HITCH_IDENTITY=coordinator
    export SEARCHLIGHT_HITCH_SEEDS='1=https://store-1:8443,2=https://store-2:8443,3=https://store-3:8443'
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
if [[ -n ${SEARCHLIGHT_TEST_VERSION:-} && $SEARCHLIGHT_TEST_IMAGE == "$local_image" ]]; then
    echo "Supply the published SEARCHLIGHT_TEST_IMAGE for this version" >&2
    exit 1
fi
source scripts/testdata/consumer.sh

if [[ $SEARCHLIGHT_TEST_IMAGE == "$local_image" ]]; then
    docker build --tag "$local_image" .
fi
deploy/test-pki.sh "$SEARCHLIGHT_TEST_DIR"
if ! compose pull --policy missing prometheus; then
    # Try the other official registry with exactly the same pinned digest.
    export PROMETHEUS_REPOSITORY=prom/prometheus
    compose pull --policy missing prometheus
fi
compose run --rm --no-deps --entrypoint /bin/promtool prometheus check config /etc/prometheus/prometheus.yml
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
compose up --detach server peer maintenance prometheus
if [[ $1 == gateway ]]; then
    docker inspect $(compose ps -q server peer maintenance) | jq -e --arg net "${project}_edge" '
        length == 3 and all(.[]; (.NetworkSettings.Networks | keys) == [$net] and
          (.Config.Env | all(startswith("SEARCHLIGHT_HITCH_SEEDS=") | not)) and
          (.Mounts | all(.Source | endswith("/coordinator") | not)))' >/dev/null
fi
wait_status() {
    local url=$1 want=$2 code i
    for ((i=0; i<60; i++)); do
        if code=$(curl --disable --silent --noproxy '*' --max-time 4 --output "$work/probe-body" --dump-header "$work/probe-headers" \
            --write-out '%{http_code}' "$url") &&
            [[ $code == "$want" ]]; then
            test ! -s "$work/probe-body"
            grep -Eiq '^cache-control: no-store[[:space:]]*$' "$work/probe-headers"
            code=$(curl --disable --silent --noproxy '*' --max-time 4 --head --output "$work/probe-headers" \
                --write-out '%{http_code}' "$url")
            [[ $code == "$want" ]]
            grep -Eiq '^cache-control: no-store[[:space:]]*$' "$work/probe-headers"
            return
        fi
        sleep 0.5
    done
    echo "Expected HTTP $want from $url, got $code" >&2
    return 1
}
# After a restart Docker Desktop can report ":0" before publishing the new
# loopback port. Resolve it before constructing URLs for the whole test pass.
published_address() {
    local address i
    for ((i=0; i<30; i++)); do
        if address=$(compose port "$1" "$2") && [[ $address =~ ^127\.0\.0\.1:[1-9][0-9]*$ ]]; then
            printf '%s\n' "$address"
            return
        fi
        sleep 0.2
    done
    echo "No loopback port published for $1:$2" >&2
    return 1
}
wait_servers() {
    SEARCHLIGHT_TEST_URL="https://$(published_address server 8080)"
    SEARCHLIGHT_TEST_PEER_URL="https://$(published_address peer 8080)"
    export SEARCHLIGHT_TEST_URL SEARCHLIGHT_TEST_PEER_URL
    health_url="http://$(published_address server 8081)"
    wait_status "$health_url/readyz" 204
    wait_status "http://$(published_address maintenance 8081)/readyz" 204
    wait_status "http://$(published_address peer 8081)/readyz" 204
    test -n "$(compose ps --status running -q maintenance)"
}
wait_servers
prometheus="http://$(published_address prometheus 9090)"
wait_samples() {
    local query=$1 expected=$2 reply i
    for ((i=0; i<30; i++)); do
        if reply=$(curl --disable --silent --fail --noproxy '*' --max-time 3 \
            --get --data-urlencode "query=$query" "$prometheus/api/v1/query") &&
            jq -e --arg expected "$expected" '
                .status == "success" and .data.resultType == "vector" and
                ([.data.result[] | select((.value[1] | tonumber) > 0) | .metric.instance]
                  | sort | join(",")) == $expected' <<< "$reply" > /dev/null; then
            printf 'Verified %s on %s\n' "$query" "$expected"
            return
        fi
        sleep 1
    done
    echo "No positive Prometheus samples for $query on $expected, got $reply" >&2
    return 1
}
targets=maintenance:8080,peer:8080,server:8080
wait_samples 'up{job="searchlight"}' "$targets"
if [[ ${2:-} == --benchmark ]]; then
    export SEARCHLIGHT_BENCH_PROMETHEUS="$prometheus"
    benchmarks/measure.sh "$work" "$(compose ps -q server)"
    exit
fi
if [[ ${2:-} == --serve ]]; then
    printf 'Searchlight %s\nWriter credentials %s/writer\nPrometheus %s\nStop with Ctrl+C.\n' \
        "$SEARCHLIGHT_TEST_URL" "$SEARCHLIGHT_TEST_DIR" "$prometheus"
    compose logs --follow server peer maintenance prometheus
    exit
fi

# Keep deliberate failures out of the clean benchmark and interactive fixtures.
# A trusted issuer, a matching name among several, or an asserted header
# alone must never be sufficient to identify an application.
expect_denial() {
    local role=$1 path=$2 want=$3 code
    local args=(-H 'Authorization: Bearer forged' -H 'X-Client-URI: spiffe://searchlight-fixture/metrics')
    if [[ $role != missing ]]; then
        args+=(--cert "$SEARCHLIGHT_TEST_DIR/$role/cert.pem" --key "$SEARCHLIGHT_TEST_DIR/$role/key.pem")
    fi
    if [[ $path != /metrics ]]; then
        args+=(-H 'Content-Type: application/proto' -H 'Connect-Protocol-Version: 1' --data-binary '')
    fi
    code=$(curl --disable --silent --show-error --noproxy '*' --max-time 5 --output /dev/null \
        --write-out '%{http_code}' --cacert "$SEARCHLIGHT_TEST_DIR/server/ca.pem" \
        "${args[@]}" "$SEARCHLIGHT_TEST_URL$path")
    if [[ $code != "$want" ]]; then
        echo "Expected $want for $role at $path, got $code" >&2
        exit 1
    fi
}
# With no certificate TLS must reject even a formerly anonymous path.
if curl --disable --silent --noproxy '*' --max-time 5 --output /dev/null \
    --cacert "$SEARCHLIGHT_TEST_DIR/server/ca.pem" "$SEARCHLIGHT_TEST_URL/readyz"; then
    echo "RPC listener accepted a client without a certificate" >&2
    exit 1
fi
for role in unnamed ambiguous; do
    expect_denial "$role" /metrics 401
    expect_denial "$role" /searchlight.v1.SearchlightService/DescribeIndex 401
done
expect_denial reader /metrics 403

# Test both public clients on the same index, with no Store ports on the host.
CGO_ENABLED=0 GOOS=linux GOARCH="$(docker version --format '{{.Server.Arch}}')" \
    test_consumer -c -o "$work/parity" "$direct_module"
chmod 755 "$work/parity"
compose run --rm --no-deps --entrypoint /parity \
    --volume "$work/parity:/parity:ro" --volume "$SEARCHLIGHT_TEST_DIR/writer:/writer:ro" \
    --volume "$SEARCHLIGHT_TEST_DIR/cursor-key:/cursor-key:ro" \
    --env SEARCHLIGHT_TEST_PARITY=1 initialize -test.v -test.run '^TestDirectRemote$' | tee "$work/parity.log"
grep -q '^--- PASS: TestDirectRemote ' "$work/parity.log"
# Exercise a public consumer with a listener that also trusts another CA.
CGO_ENABLED=0 GOOS=linux GOARCH="$(docker version --format '{{.Server.Arch}}')" \
    test_consumer -c -o "$work/hosting" "$PWD/scripts/testdata/hosting_test.go"
chmod 755 "$work/hosting"
mounts=()
for role in writer reader metrics sibling-writer sibling-metrics; do
    mounts+=(--volume "$SEARCHLIGHT_TEST_DIR/$role:/$role:ro")
done
# Only this consumer enables notifications. The standalone replicas exercise
# mixed deployments with ordinary writers and the polling maintenance command.
event_indexes=$(compose config --format json | jq -cer '.services.initialize.environment.SEARCHLIGHT_INDEXES | fromjson | map(.maintenance_events=true)')
compose run --rm --no-deps --entrypoint /hosting --env "SEARCHLIGHT_INDEXES=$event_indexes" \
    --volume "$work/hosting:/hosting:ro" "${mounts[@]}" \
    --volume "$SEARCHLIGHT_TEST_DIR/server:/tls:ro" \
    --volume "$SEARCHLIGHT_TEST_DIR/cursor-key:/cursor-key:ro" \
    --env SEARCHLIGHT_TEST_HOSTING=1 --env SEARCHLIGHT_CURSOR_KEY_FILE=/cursor-key \
    --env SEARCHLIGHT_TLS_CLIENT_CA_FILE=/tls/ca.pem \
    --env 'SEARCHLIGHT_TLS_METRICS_CLIENT_URIS=["spiffe://searchlight-fixture/metrics"]' \
    initialize -test.v -test.run '^TestHostedServer$' | tee "$work/hosting.log"
grep -q '^--- PASS: TestHostedServer ' "$work/hosting.log"
test_consumer -count=1 -v -run '^TestIntegration$' "$remote_module"
if [[ ${SEARCHLIGHT_TEST_NODE:-0} == 1 ]]; then
    node sdks/node/test/integration.mjs
fi
wait_samples 'sum by (instance) (searchlight_rpc_requests_total{job="searchlight",method="Search",code="ok"})' 'peer:8080,server:8080'
wait_samples 'sum by (instance) (searchlight_rpc_duration_seconds_count{job="searchlight",method="Search"})' 'peer:8080,server:8080'
wait_samples 'sum by (instance) (searchlight_http_request_duration_seconds_count{job="searchlight",operation="search",outcome="success"})' 'peer:8080,server:8080'
wait_samples 'sum by (instance) (searchlight_hitch_request_duration_seconds_count{job="searchlight"})' "$targets"
wait_samples 'sum by (instance) (searchlight_maintenance_duration_seconds_count{job="searchlight",component="maintenance"})' 'maintenance:8080'
compose restart --timeout 20 server peer
wait_servers
SEARCHLIGHT_TEST_RESTART=1 test_consumer -count=1 -v -run '^TestIntegration$' "$remote_module"
# Fence every writer before building a new history. A retry must recognize
# the exact existing copy, including tombstones, before it writes anything.
compose stop --timeout 20 server peer maintenance
registration() {
    compose config --format json | jq -cer '.services.initialize.environment.SEARCHLIGHT_INDEXES | fromjson | .[0]'
}
source_index=$(registration)
export ARTICLE_PARTITIONS=4 ARTICLE_EPOCH="$(openssl rand -hex 16)"
destination_index=$(registration)
for attempt in first resume; do
    echo "Testing offline rebuild ($attempt)"
    compose run --rm --no-deps --entrypoint /usr/local/bin/searchlight-rebuild \
        --env "SEARCHLIGHT_REBUILD_SOURCE=$source_index" \
        --env "SEARCHLIGHT_INDEXES=[$destination_index]" initialize
done
compose up --detach --force-recreate server peer maintenance
wait_servers
SEARCHLIGHT_TEST_RESTART=1 test_consumer -count=1 -v -run '^TestIntegration$' "$remote_module"
compose stop --timeout 5 store-1 store-2 store-3
wait_status "$health_url/readyz" 503
wait_status "$health_url/livez" 204
