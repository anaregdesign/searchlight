#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/searchlight-modules.XXXXXXXX")
trap 'chmod -R u+w "$work" && rm -rf -- "$work"' EXIT

# Before the first pb tag, CI checks the exact module archive against both
# consumers' committed sums. Keep unpublished content out of the shared cache.
if [[ ${GITHUB_ACTIONS:-} == true ]] && ! git show-ref --verify --quiet refs/tags/pb/v0.0.0; then
    [[ $(git rev-parse --is-shallow-repository) == false ]] || {
        echo 'Fetch all tags before checking the initial pb release.' >&2
        exit 1
    }
    module=github.com/anaregdesign/searchlight/pb
    proxy="$work/proxy/$module/@v"
    mkdir -p "$proxy"
    cp -R pb "$work/proxy/$module@v0.0.0"
    cp pb/go.mod "$proxy/v0.0.0.mod"
    printf 'v0.0.0\n' > "$proxy/list"
    printf '{"Version":"v0.0.0","Time":"%s"}\n' "$(git log -1 --format=%cI)" > "$proxy/v0.0.0.info"
    (cd "$work/proxy" && zip -qDr "$proxy/v0.0.0.zip" "$module@v0.0.0")
    export GOMODCACHE="$work/modcache" GOFLAGS="${GOFLAGS:-} -modcacherw"
    export GONOSUMDB="$module" GOPROXY="file://$work/proxy,https://proxy.golang.org,direct"
fi

check_packages() {
    go vet "$@"
    go test -race -count=1 "$@"
    go build "$@"
}

for module in pb sdk server; do
    echo "Checking standalone $module"
    (
        cd "$module"
        export GOWORK=off
        go mod tidy -diff
        go mod verify
        go list -deps -test ./... > "$work/$module.deps"
        if grep -E '^github\.com/clipperhouse/uax29(/|$)' "$work/$module.deps"; then
            echo "Unexpected Unicode dependency in $module" >&2
            exit 1
        fi
        if [[ $module == sdk ]] && grep -E '^github\.com/anaregdesign/(hitch|searchlight/server)(/|$)' "$work/sdk.deps"; then
            echo 'The SDK must remain independent of Hitch and the Server.' >&2
            exit 1
        fi
        check_packages ./...
    )
done

echo 'Checking workspace'
export GOWORK="$PWD/go.work"
check_packages ./pb/... ./sdk/... ./server/...
