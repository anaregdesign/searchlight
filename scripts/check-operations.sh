#!/usr/bin/env bash
# Run after lake build. A renamed or skipped test must not satisfy the check.
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
(
  cd formal
  lake env leanchecker ServiceOperations
  lake env lean -DwarningAsError=true --run ../scripts/verify-operations.lean > "$out/families" || { cat "$out/families" >&2; exit 1; }
)
diff -u sdks/go/direct/internal/api/testdata/prometheus.tsv "$out/families"
check_contract() {
  go test -count=1 -v -run "^$2$" "./$1" | tee "$out/result"
  grep -q "^--- PASS: $2 " "$out/result"
}
check_contract sdks/go/direct/internal/api TestMetricContract
check_contract sdks/go/direct/internal/api TestProbeContract
(cd formal && lake env lean -DwarningAsError=true --run ../scripts/verify-probes.lean) > "$out/probes"
diff -u server/internal/health/testdata/probes.txt "$out/probes"
check_contract server/internal/health TestPrivateProbes
