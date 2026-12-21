#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
work=$(mktemp -d "${TMPDIR:-/tmp}/searchlight-modules.XXXXXXXX")
trap 'chmod -R u+w "$work" && rm -rf -- "$work"' EXIT

# A new bindings version must be testable before its tag exists. Construct
# the exact module from this checkout and verify both consumers' go.sum
# entries in an isolated cache. Tagged builds use normal Go resolution.
module=github.com/anaregdesign/searchlight/pb
version=$(awk -v name="$module" '$1 == name {print $2}' sdks/go/go.mod)
[[ "$version" =~ ^v[0-9]+[.][0-9]+[.][0-9]+$ ]]
if ! git show-ref --verify --quiet "refs/tags/pb/$version"; then
    [[ $(git rev-parse --is-shallow-repository) == false ]] || {
        echo 'Fetch all tags before checking a new pb version.' >&2
        exit 1
    }
    proxy="$work/proxy/$module/@v"
    mkdir -p "$proxy"
    cp -R pb "$work/proxy/$module@$version"
    cp pb/go.mod "$proxy/$version.mod"
    printf '%s\n' "$version" > "$proxy/list"
    printf '{"Version":"%s","Time":"%s"}\n' "$version" "$(git log -1 --format=%cI)" > "$proxy/$version.info"
    (cd "$work/proxy" && zip -qDr "$proxy/$version.zip" "$module@$version")
    export GOMODCACHE="$work/modcache" GOFLAGS="${GOFLAGS:-} -modcacherw"
    export GONOSUMDB="$module" GOPROXY="file://$work/proxy,https://proxy.golang.org,direct"
fi

check_packages() {
    go vet "$@"
    go test -race -count=1 "$@"
    go build "$@"
}

for module in pb sdks/go server; do
    echo "Checking standalone $module"
    (
        cd "$module"
        export GOWORK=off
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
        check_packages ./...
    )
done

echo 'Checking workspace'
export GOWORK="$PWD/go.work"
check_packages ./pb/... ./sdks/go/... ./server/...
