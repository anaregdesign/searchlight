#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/searchlight-modules.XXXXXXXX")
trap 'chmod -R u+w "$work" && rm -rf -- "$work"' EXIT

# Stage unpublished first-party versions from this checkout, with checksums
# isolated from the public module cache. Never include a nested module in
# its parent's archive. A real tag always uses normal Go verification.
stage_dependency() {
    local dir=$1 consumer=$2 name="github.com/anaregdesign/searchlight/$1" version proxy
    version=$(awk -v name="$name" '$1 == name {print $2}' "$consumer/go.mod")
    [[ "$version" =~ ^v[0-9]+[.][0-9]+[.][0-9]+$ ]]
    if git show-ref --verify --quiet "refs/tags/$dir/$version"; then
        return
    fi
    [[ $(git rev-parse --is-shallow-repository) == false ]] || {
        echo "Fetch all tags before checking $dir/$version." >&2
        exit 1
    }
    echo "Staging $dir/$version"
    echo "$name $version" >> "$work/staged"
    proxy="$work/proxy/$name/@v"
    mkdir -p "$proxy"
    cp "$dir/go.mod" "$proxy/$version.mod"
    printf '%s\n' "$version" > "$proxy/list"
    printf '{"Version":"%s","Time":"%s"}\n' "$version" "$(git log -1 --format=%cI)" > "$proxy/$version.info"
    python3 - "$dir" "$name@$version" "$proxy/$version.zip" <<'PYTHON'
import os, sys, zipfile
from pathlib import Path
base, prefix, filename = sys.argv[1:]
with zipfile.ZipFile(filename, 'w', zipfile.ZIP_DEFLATED) as z:
    for root, dirs, files in os.walk(base):
        dirs[:] = [d for d in dirs if not (Path(root) / d / "go.mod").is_file()]
        for f in files:
            path = Path(root) / f
            if not path.is_symlink():
                z.write(path, prefix + "/" + path.relative_to(base).as_posix())
PYTHON
    export GOMODCACHE="$work/modcache" GOFLAGS="-modcacherw"
    export GONOSUMDB="${GONOSUMDB:+$GONOSUMDB,}$name" GOPROXY="file://$work/proxy,https://proxy.golang.org,direct"
}

check_packages() {
    go vet "$@"
    go test -race -count=1 "$@"
    go build "$@"
}

: > "$work/staged"
for module in pb sdks/go sdks/go/direct server; do
    case $module in
        sdks/go) stage_dependency pb sdks/go ;;
        sdks/go/direct) stage_dependency sdks/go sdks/go/direct ;;
        server) stage_dependency sdks/go/direct server ;;
    esac
    echo "Checking standalone $module"
    (
        cd "$module"
        export GOWORK=off
        if [[ ${1:-} == --tidy ]]; then
            # Refresh only unpublished checksums after editing local sources.
            while IFS= read -r pair; do
                awk -v wanted="$pair" '$1 " " $2 != wanted && $1 " " $2 != wanted "/go.mod"' go.sum > "$work/sums"
                mv "$work/sums" go.sum
            done < "$work/staged"
            go mod tidy
        fi
        go mod tidy -diff
        go mod verify
        deps="$work/${module##*/}.deps"
        go list -deps -test ./... > "$deps"
        if grep -E '^github\.com/clipperhouse/uax29(/|$)' "$deps"; then
            echo "Unexpected Unicode dependency in $module" >&2
            exit 1
        fi
        if [[ $module == sdks/go ]] && grep -E '^github\.com/anaregdesign/(hitch|searchlight/server)(/|$)' "$deps"; then
            echo 'The SDK must remain independent of Hitch and the Server.' >&2
            exit 1
        fi
        if [[ $module == sdks/go/direct ]] && grep -E '^github\.com/anaregdesign/searchlight/server(/|$)' "$deps"; then
            echo 'The Direct SDK must remain independent of the Server.' >&2
            exit 1
        fi
        check_packages ./...
    )
done

# Compile the combined consumer as an unrelated module. The server comes
# from this checkout. Its dependencies follow the same staged or tagged
# path as the standalone checks above.
(
    export GOWORK=off
    mkdir "$work/consumer"
    cp scripts/testdata/hosting_test.go "$work/consumer/"
    go -C "$work/consumer" mod init example.org/searchlight-consumer
    go -C "$work/consumer" mod edit -require github.com/anaregdesign/searchlight/server@v0.0.0 \
        -replace "github.com/anaregdesign/searchlight/server=$PWD/server"
    go -C "$work/consumer" mod tidy
    go -C "$work/consumer" test -race -count=1 -v -run '^TestServingModule$' | tee "$work/consumer.log"
    grep -q '^--- PASS: TestServingModule ' "$work/consumer.log"
)

echo 'Checking workspace'
export GOWORK="$PWD/go.work"
check_packages ./pb/... ./sdks/go/... ./sdks/go/direct/... ./server/...
