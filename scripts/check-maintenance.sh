#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
(
    cd formal
    lake env leanchecker Maintenance
    lake env lean -DwarningAsError=true --run ../scripts/verify-maintenance.lean > "$out/traces" || { cat "$out/traces" >&2; exit 1; }
)
SEARCHLIGHT_MAINTENANCE_TRACES="$out/traces" go test -tags leandiff -race -count=1 -v \
    -run '^TestLean(Maintenance|StageDeadline)$' ./sdks/go/direct ./sdks/go/direct/internal/store | tee "$out/tests"
grep -q '^--- PASS: TestLeanMaintenance ' "$out/tests"
grep -q '^--- PASS: TestLeanStageDeadline ' "$out/tests"
