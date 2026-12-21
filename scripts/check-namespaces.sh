#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
(
    cd formal
    lake env leanchecker Namespaces
    lake env lean -DwarningAsError=true --run ../scripts/verify-namespaces.lean > "$out/traces" || { cat "$out/traces" >&2; exit 1; }
)
SEARCHLIGHT_NAMESPACE_TRACES="$out/traces" go test -tags leandiff -race -count=1 -v \
    -run '^TestLeanNamespaces$' ./sdks/go/direct | tee "$out/tests"
grep -q '^--- PASS: TestLeanNamespaces ' "$out/tests"
