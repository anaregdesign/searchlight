#!/usr/bin/env bash
# Render each supported topology and reject ambiguous connection settings.
set -euo pipefail
cd -- "$(dirname -- "$0")"
work=$(mktemp -d "${TMPDIR:-/tmp}/searchlight-check.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
helm lint --strict searchlight-hitch
helm package searchlight-hitch --destination "$work"
charts=("$work"/searchlight-hitch-*.tgz)
tar -tf "${charts[0]}" | grep -Fx 'searchlight-hitch/prometheus.yaml' > /dev/null
render() {
    helm template searchlight "${charts[0]}" --namespace chart-test "$@"
}
reject() {
    if render "$@" > /dev/null 2>&1; then
        echo "Invalid settings rendered successfully: $*" >&2
        return 1
    fi
}
count() {
    local n
    n=$(grep -cF -- "$1" "$work/out" || true)
    if [[ $n != "$2" ]]; then
        echo "Expected $2 occurrences of $1, got $n" >&2
        exit 1
    fi
}

render > "$work/out"
count 'kind: StatefulSet' 3
count 'kind: Job' 1
count 'name: SEARCHLIGHT_HITCH_SEEDS' 3
count 'name: SEARCHLIGHT_HITCH_ENDPOINT' 0
count 'name: SEARCHLIGHT_METRICS_LISTEN_ADDR' 1
count 'name: SEARCHLIGHT_TLS_METRICS_CLIENT_URIS' 2
count 'secretName: searchlight-server-tls' 2
count 'secretName: searchlight-cursor' 1
count 'coordinator/searchlight=articles,coordinator/searchlight=secondary' 3
render --set hitch.mode=gateway --is-upgrade > "$work/out"
count 'kind: Job' 0
count 'kind: NetworkPolicy' 1
count 'name: SEARCHLIGHT_HITCH_SEEDS' 0
count 'name: SEARCHLIGHT_HITCH_ENDPOINT' 2
count 'secretName: searchlight-client-tls' 2
render --set hitch.external=true,initialize=false \
    --set-json 'hitch.seeds=["https://a:8443","https://b:8443","https://c:8443"]' > "$work/out"
count 'kind: StatefulSet' 0
count 'kind: Job' 0
count 'name: SEARCHLIGHT_HITCH_SEEDS' 2
render --set hitch.mode=gateway,hitch.external=true,hitch.endpoint=https://edge:8443,hitch.gatewayCIDR=10.0.0.4/32 > "$work/out"
count 'name: SEARCHLIGHT_HITCH_ENDPOINT' 3
count 'kind: StatefulSet' 0
count 'kind: Deployment' 2
count 'coordinator' 0
count 'cidr: "10.0.0.4/32"' 1
reject --set hitch.external=true
reject --set hitch.external=true,hitch.mode=gateway,hitch.endpoint=https://edge:8443
reject --set hitch.mode=unexpected
reject --set hitch.mode=direct,hitch.endpoint=https://edge:8443
reject --set-json 'indexes=[]'
reject --set-json 'indexes=[{"name":"a","keyspace":"a","fields":["f"],"partitions":3,"readers":[],"writers":[]}]'
reject --set-json 'indexes=[{"name":"a","keyspace":"same","fields":["f"],"partitions":1,"readers":[],"writers":[]},{"name":"b","keyspace":"same","fields":["g"],"partitions":2,"readers":[],"writers":[]}]'
