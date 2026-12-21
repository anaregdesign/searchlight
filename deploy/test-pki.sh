#!/usr/bin/env bash
# Adapted from Flashlight's test-pki.sh. See LICENSE.flashlight.
# Disposable issuers. Never mount a CA signing key in a container.
set -euo pipefail
umask 077
if [[ $# != 1 ]]; then
    echo "usage: $0 NEW_DIRECTORY" >&2
    exit 2
fi
mkdir -m 700 -- "$1"
cd -- "$1"
trap 'rm -f -- issuer.key issuer.pem leaf.csr' EXIT
serial=1
issuer() {
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -sha256 -days 1 \
        -config /dev/null -subj "/CN=$1 test CA" -keyout issuer.key -out issuer.pem \
        -addext 'basicConstraints=critical,CA:TRUE' -addext 'keyUsage=critical,keyCertSign'
}
leaf() {
    local role=$1 usage=$2 sans=$3
    mkdir "$role"
    cp issuer.pem "$role/ca.pem"
    openssl req -new -newkey ec -pkeyopt ec_paramgen_curve:prime256v1 -nodes -sha256 \
        -config /dev/null -subj "/CN=$role" -keyout "$role/key.pem" -out leaf.csr
    openssl x509 -req -in leaf.csr -CA issuer.pem -CAkey issuer.key -set_serial "$serial" \
        -sha256 -days 1 -out "$role/cert.pem" -extfile /dev/stdin <<EXT
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature
extendedKeyUsage=$usage
subjectAltName=$sans
EXT
    serial=$((serial + 1))
    # Docker mounts only a leaf directory. Its parent stays private to this user.
    chmod 755 "$role"
    chmod 644 "$role"/*.pem
}

issuer Hitch
for id in 1 2 3; do
    leaf "store-$id" serverAuth,clientAuth "DNS:store-$id,URI:hitch://store/$id"
done
leaf coordinator clientAuth URI:hitch://coordinator/searchlight
leaf client clientAuth URI:hitch://client/searchlight
leaf gateway serverAuth "DNS:gateway,URI:hitch://gateway/searchlight"

issuer Sibling
for role in writer metrics; do
    leaf "sibling-$role" clientAuth "URI:spiffe://searchlight-fixture/$role"
done

issuer Searchlight
leaf server serverAuth "DNS:searchlight,DNS:server,IP:127.0.0.1"
for role in reader writer metrics unknown; do
    leaf "$role" clientAuth "URI:spiffe://searchlight-fixture/$role"
done
leaf ambiguous clientAuth "URI:spiffe://searchlight-fixture/writer,URI:spiffe://searchlight-fixture/metrics"
leaf unnamed clientAuth "DNS:writer"
for key in signing-key cursor-key; do
    openssl rand -out "$key" 32
    chmod 644 "$key"
done
