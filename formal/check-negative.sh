#!/usr/bin/env bash
# Apply one defect at a time in an isolated checkout, never in the working tree.
set -euo pipefail
cd "$(dirname "$0")"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
cp lean-toolchain lakefile.toml lake-manifest.json Verify.lean ClientParity.lean Configuration.lean ServiceOperations.lean Authentication.lean Hosting.lean Maintenance.lean Namespaces.lean "$work/"
for mutation in frequency membership staging publication conjunct pictograph regional mark punctuation unrequested empty version late stale assumption declaration; do
  python3 - "$mutation" > "$work/Searchlight.lean" <<'PY'
import sys
from pathlib import Path

edits = {
    "frequency": ("true, false => -1", "true, false => 0"),
    "membership": ("true, false  => [.removal]", "true, false  => []"),
    "staging": ("blocks ≤ 48", "blocks ≤ 64"),
    "publication": ("observed ≤ 16", "observed ≤ 17"),
    "conjunct": ("conjunct left false", "conjunct left true"),
    "pictograph": (".zwj :: xs => pictograph xs", ".zwj :: xs => !pictograph xs"),
    "regional": ("!oddRI xs", "oddRI xs"),
    "mark": ("!significant x ||", "false ||"),
    "punctuation": ("ps.head? == some x", "ps.head? != some x"),
    "unrequested": ("| none => selected rest fields", "| none => fields"),
    "empty": ("(name, text) :: selected rest fields",
              'if text = "" then selected rest fields else (name, text) :: selected rest fields'),
    "version": ("d.version = hitVersion", "d.version ≥ hitVersion"),
    "late": ("if c.registered < cut then", "if c.registered < cut + 10 then"),
    "stale": ("(fresh : cut < start)", "(fresh : start < cut)"),
    "assumption": ("end Searchlight\n", "axiom unsupported : False\nend Searchlight\n"),
    "declaration": ("theorem membership", "set_option linter.defProp false in\ndef membership"),
}
source = Path("Searchlight.lean").read_text()
before, after = edits[sys.argv[1]]
assert source.count(before) == 1
print(source.replace(before, after))
PY
  (
    cd "$work"
    case "$mutation" in
      assumption|declaration)
        lake build
        if lake env lean -DwarningAsError=true Verify.lean > log 2>&1; then
          echo "Audit missed $mutation" >&2
          exit 1
        fi
        grep -E 'depends on Searchlight.unsupported|Missing required theorem Searchlight.membership' log
        ;;
      *)
        if lake build > log 2>&1; then
          echo "Model accepted $mutation" >&2
          exit 1
        fi
        grep 'error: Searchlight.lean:' log
        ;;
    esac
  )
done
