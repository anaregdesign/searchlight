#!/usr/bin/env bash
set -euo pipefail
umask 077
[[ $(docker context inspect --format '{{.Endpoints.docker.Host}}') == unix://* ]]
[[ -z ${DOCKER_HOST:-} || $DOCKER_HOST == unix://* ]]
cd "$(dirname "$0")/.."
name=searchlight-receiver-$(openssl rand -hex 6)
work=$(mktemp -d "${TMPDIR:-/tmp}/searchlight.XXXXXX")
cleanup(){
  local rc=$?
  set +e
  if ((rc)); then
    for i in {1..3}; do docker logs --tail 8 "$name-store-$i" >&2; done
  fi
  for i in {1..9}; do docker rm -fv "$name-store-$i" >/dev/null 2>&1 & done
  wait
  docker rm -fv "$name-test" >/dev/null 2>&1
  docker network rm "$name" >/dev/null 2>&1
  rm -rf -- "$work"
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
source scripts/testdata/consumer.sh
CGO_ENABLED=0 GOOS=linux GOARCH="$(docker version --format '{{.Server.Arch}}')" \
  test_consumer -tags live -c -o "$work/receiver" "$direct_module"
chmod 755 "$work/receiver"
openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -days 1 \
  -subj "/CN=$name" -config /dev/null -addext basicConstraints=critical,CA:TRUE \
  -addext keyUsage=critical,keyCertSign -keyout "$work/hitch.key" -out "$work/hitch.pem" 2>/dev/null
cert(){
  local dir="$work/$1"
  mkdir "$dir"; cp "$work/hitch.pem" "$dir/ca.pem"
  openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -config /dev/null \
    -subj "/CN=$1" -keyout "$dir/key.pem" -out "$work/request.csr" 2>/dev/null
  openssl x509 -req -in "$work/request.csr" -CA "$dir/ca.pem" -CAkey "$work/hitch.key" \
    -set_serial "0x$(openssl rand -hex 16)" -days 1 -out "$dir/cert.pem" -extfile /dev/stdin 2>/dev/null <<CRT
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=$2
subjectAltName=$3
CRT
  chmod 755 "$dir"; chmod 644 "$dir"/*.pem
}
cert writer clientAuth URI:spiffe://searchlight.test/writer
cert operator clientAuth URI:hitch://operator/ops
cert coordinator clientAuth URI:hitch://coordinator/client
docker network create ${SEARCHLIGHT_TEST_SUBNET:+--subnet "$SEARCHLIGHT_TEST_SUBNET"} "$name" >/dev/null
store=ghcr.io/anaregdesign/hitch-store@sha256:0d3f2a8920b3e4d1c63bfec1a3bd72142f0368c76413bdcb5024010b125d0328
release_only=${SEARCHLIGHT_TEST_RELEASE_ONLY:-0}
if [[ $release_only == 1 && -n ${SEARCHLIGHT_TEST_VERSION:-} ]]; then
  echo "The shared-shard release test requires the checkout's test harness" >&2
  exit 2
fi
seeds=1=https://store-1:8443,2=https://store-2:8443,3=https://store-3:8443
incarnation=$(openssl rand -hex 16)
positions=(searchlight.t{0..8}/searchlight-maintenance/0)
grants=
topics='['
for i in {0..8}; do
  grants="${grants:+$grants,}coordinator/client=searchlight.t$i,operator/ops=searchlight.t$i"
  if ((i)); then topics+=','; fi
  topics+='{"keyspace":"searchlight.t'"$i"'","id":"searchlight-maintenance","partitions":1,"publishers":["client"],"groups":{"searchlight-maintain":["client"]},"retention_bytes":1048576,"retention_millis":3600000}'
done
for i in {0..9}; do
  grants+=",coordinator/client=searchlight.idle$i,operator/ops=searchlight.idle$i"
  topics+=',{"keyspace":"searchlight.idle'"$i"'","id":"searchlight-maintenance","partitions":1,"publishers":["client"],"groups":{"searchlight-maintain":["client"]},"retention_bytes":1048576,"retention_millis":3600000}'
done
for ns in missingtopic wrongtopic deniedpub policyok missedevent; do
  grants+=",coordinator/client=searchlight.$ns,operator/ops=searchlight.$ns"
done
topics+=',{"keyspace":"searchlight.wrongtopic","id":"searchlight-maintenance","partitions":2,"publishers":["client"],"groups":{"searchlight-maintain":["client"]},"retention_bytes":1048576,"retention_millis":3600000}'
topics+=',{"keyspace":"searchlight.deniedpub","id":"searchlight-maintenance","partitions":1,"publishers":["other"],"groups":{"searchlight-maintain":["client"]},"retention_bytes":1048576,"retention_millis":3600000}'
topics+=',{"keyspace":"searchlight.policyok","id":"searchlight-maintenance","partitions":1,"publishers":["client"],"groups":{"searchlight-maintain":["client"]},"retention_bytes":1048576,"retention_millis":3600000}'
topics+=',{"keyspace":"searchlight.missedevent","id":"searchlight-maintenance","partitions":1,"publishers":["client"],"groups":{"searchlight-maintain":["client"]},"retention_bytes":1048576,"retention_millis":3600000}'
topics+=']'
splits=$(python3 scripts/testdata/leaders.py splits "${positions[@]}")
store_count=9
if [[ $release_only == 1 ]]; then
  store=ghcr.io/anaregdesign/hitch-store@sha256:0af45d2edc42ff36050e1817cfb1a91df72153be376328857b5c8579f3d0fe27
  store_count=3
  splits=
fi
for ((id=1; id<=store_count; id++)); do
  if [[ $id = 4 ]]; then python3 scripts/testdata/leaders.py ready --tls "$work/operator" --name "$name" "${positions[@]}"; fi
  cert "store-$id" serverAuth,clientAuth "DNS:store-$id,URI:hitch://store/$id"
  args=()
  if ((id<=3)); then
    args+=(--env HITCH_STORE_BOOTSTRAP=true --env HITCH_CLUSTER_INCARNATION="$incarnation" -p 127.0.0.1::8443)
    if [[ -n $splits ]]; then args+=(--env HITCH_STORE_SPLITS="$splits"); fi
  fi
  docker run --network "$name" --detach --network-alias "store-$id" --name "$name-store-$id" \
    --mount type=volume,target=/var/lib/hitch --mount "type=bind,source=$work/store-$id,target=/tls,readonly" \
    --env HITCH_STORE_ID="$id" --env HITCH_STORE_DATA_DIR=/var/lib/hitch \
    --env HITCH_STORE_KEYSPACE_GRANTS="$grants" \
    --env HITCH_STORE_MESSAGING="$topics" \
    --env HITCH_STORE_SEEDS="$seeds" "${args[@]}" \
    --env HITCH_TLS_CA_FILE=/tls/ca.pem --env HITCH_TLS_CERT_FILE=/tls/cert.pem \
    --env HITCH_TLS_KEY_FILE=/tls/key.pem "$store" >/dev/null
done
if [[ $release_only == 1 ]]; then
  python3 scripts/testdata/leaders.py ready --tls "$work/operator" --name "$name" "${positions[@]}"
else
  python3 scripts/testdata/leaders.py spread --tls "$work/operator" --name "$name" "${positions[@]}"
  python3 scripts/testdata/leaders.py check --tls "$work/operator" --name "$name" "${positions[@]}"
fi

tests='TestLiveReceiver'
if [[ -z ${SEARCHLIGHT_TEST_VERSION:-} ]]; then
  tests+='|TestLiveMaintenanceIdleCounts|TestLiveMaintenancePolicy|TestLiveMaintenanceMissedEvent'
fi
if [[ $release_only == 1 ]]; then
  tests=TestLiveMaintenanceRelease
fi
docker run --rm --name "$name-test" --network "$name" --entrypoint /receiver \
   -v "$work/receiver:/receiver:ro" -v "$work/writer:/writer:ro" -v "$work/operator:/operator:ro" -v "$work/coordinator:/coordinator:ro" \
   "$store" -test.v -test.timeout=4m -test.run "^($tests)$" | tee "$work/tests.log"
IFS='|' read -ra checks <<< "$tests"
for check in "${checks[@]}"; do
  grep -q "^--- PASS: $check " "$work/tests.log"
done
if [[ $release_only != 1 ]]; then
  python3 scripts/testdata/leaders.py check --tls "$work/operator" --name "$name" "${positions[@]}"
fi
