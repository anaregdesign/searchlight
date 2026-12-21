#!/usr/bin/env bash
# Called only from a fresh scripts/check-hitch.sh fixture.
set -euo pipefail
work=$1
container=$2
out=${SEARCHLIGHT_BENCH_OUTPUT:?Set SEARCHLIGHT_BENCH_OUTPUT to a new directory}
[[ "$out" == /* ]] || { echo "Use an absolute output path" >&2; exit 2; }
mkdir "$out"
go build -trimpath -buildvcs=false -o "$work/bench" ./sdks/go/cmd/searchlight-bench
image=$(docker inspect --format '{{.Image}}' "$container")
revision=$(docker image inspect "$image" --format '{{index .Config.Labels "org.opencontainers.image.revision"}}')
dirty=false
if [[ -n $(git status --porcelain) ]]; then dirty=true; fi
jq -n --arg mode "$SEARCHLIGHT_HITCH_MODE" --arg image "$image" --arg revision "$revision" \
    --arg ref "$SEARCHLIGHT_TEST_IMAGE" --arg commit "$(git rev-parse HEAD)" --argjson dirty "$dirty" \
    --arg go "$(go version)" --arg utc "$(date -u +%FT%TZ)" \
    --arg runner "$(shasum -a 256 "$work/bench" | cut -d' ' -f1)" \
    --arg fixture "$(cat scripts/check-hitch.sh deploy/test-pki.sh deploy/compose/{compose,prometheus,subnet}.yaml | shasum -a 256 | cut -d' ' -f1)" \
    --argjson docker "$(docker info --format '{"cpus":{{.NCPU}},"memory":{{.MemTotal}},"arch":"{{.Architecture}}","version":"{{.ServerVersion}}"}')" \
    '{mode:$mode,image_id:$image,image_source:$revision,image_reference:$ref,checkout:$commit,dirty:$dirty,go:$go,started:$utc,runner_sha256:$runner,fixture_sha256:$fixture,docker:$docker}' > "$out/environment.json"
if ! "$work/bench" -scenario "${SEARCHLIGHT_BENCH_SCENARIO:-transit}" \
    -documents "${SEARCHLIGHT_BENCH_DOCUMENTS:-512}" -samples "${SEARCHLIGHT_BENCH_SAMPLES:-40}" \
    -projection="${SEARCHLIGHT_BENCH_PROJECTION:-true}" > "$out/workload.json"; then
    jq -c '{scenario,error,errors,failed:[.stages[]? | select(.errors>0) | {name,rpc_errors,first_error}]}' \
        "$out/workload.json" >&2
    exit 1
fi

# Only this benchmark calls the Server on the new fixture. Wait for a
# scrape containing the final RPC before accepting the related measurements.
expected=$(jq -er 'select(.errors==0) | .rpcs' "$out/workload.json")
for ((i=0; i<20; i++)); do
    curl --disable --silent --show-error --fail --noproxy '*' --max-time 5 --get \
        --data-urlencode 'query={job="searchlight",instance="server:8080",__name__=~"searchlight_.+(_count|_sum|_total|_bytes|_backlog|_runs)|process_cpu_seconds_total|process_resident_memory_bytes"}' \
        "$SEARCHLIGHT_BENCH_PROMETHEUS/api/v1/query" | jq -e '
        select(.status=="success").data.result |
        map({metric:.metric,value:(.value[1]|tonumber)})' > "$out/metrics.json"
    if jq -e --argjson n "$expected" '
        ([.[]|select(.metric.__name__=="searchlight_rpc_duration_seconds_count")|.value]|add)==$n and
        ([.[]|select(.metric.__name__=="searchlight_rpc_requests_total" and .metric.code=="ok")|.value]|add)==$n and
        ([.[]|select(.metric.__name__=="searchlight_http_request_duration_seconds_count" and .metric.outcome=="success")|.value]|add)==$n and
        any(.[]; .metric.__name__=="searchlight_hitch_request_duration_seconds_count")' "$out/metrics.json" >/dev/null; then
        echo "Verified $expected RPCs against Prometheus. Results saved to $out"
        exit 0
    fi
    sleep 1
done
echo "Prometheus did not account for $expected benchmark RPCs" >&2
exit 1
