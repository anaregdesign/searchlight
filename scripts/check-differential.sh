#!/usr/bin/env bash
# Run against fresh output from the same model used for the proof audit.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

(
    cd formal
    lake build
    lake env lean -DwarningAsError=true --run UnicodeDifferential.lean > "$tmp/boundaries"
    lake env lean -DwarningAsError=true --run ProjectionDifferential.lean > "$tmp/projections"
    lake env lean -DwarningAsError=true --run Differential.lean > "$tmp/traces"
)
SEARCHLIGHT_LEAN_TRACES="$tmp/traces" SEARCHLIGHT_PROJECTION_TRACES="$tmp/projections" \
    GOWORK="$PWD/go.work" go test -tags leandiff -race -count=1 -v \
    -run '^TestLean(History|Projection)$' ./sdks/go/direct/internal/store | tee "$tmp/test"
# A renamed or missing test must fail the check.
grep -q '^--- PASS: TestLeanHistory ' "$tmp/test"
grep -q '^--- PASS: TestLeanProjection ' "$tmp/test"
SEARCHLIGHT_BOUNDARY_TRACES="$tmp/boundaries" GOWORK="$PWD/go.work" go test -tags leandiff -race -count=1 -v \
    -run '^TestLeanBoundaries$' ./sdks/go/direct/internal/index | tee "$tmp/boundary-test"
grep -q '^--- PASS: TestLeanBoundaries ' "$tmp/boundary-test"
