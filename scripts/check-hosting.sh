#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
(
 cd formal
 lake env leanchecker Hosting
 lake env lean -DwarningAsError=true --run ../scripts/verify-hosting.lean > "$out/traces" || { cat "$out/traces" >&2; exit 1; }
)
SEARCHLIGHT_HOSTING_TRACES="$out/traces" go test -tags leandiff -race -count=1 -v \
  -run '^TestLeanHosting(Settings|Runtime)$' ./server/hosting ./sdks/go/direct/internal/api | tee "$out/tests"
for test in TestLeanHostingSettings TestLeanHostingRuntime; do
  grep -q "^--- PASS: $test " "$out/tests"
done
