# Sourced by both live suites after creating the temporary work directory.
# Without an explicit release version, CI exercises this checkout.
direct_module=./sdks/go/direct
remote_module=./sdks/go
if [[ -n ${SEARCHLIGHT_TEST_VERSION:-} ]]; then
    [[ $SEARCHLIGHT_TEST_VERSION =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]]
    export GOWORK=off
    direct_module=github.com/anaregdesign/searchlight/sdks/go/direct
    remote_module=github.com/anaregdesign/searchlight/sdks/go
    mkdir "$work/consumer"
    (
        cd "$work/consumer"
        go mod init example.org/searchlight-consumer
        # Direct has an independent release cadence. Use the published
        # Server's own requirement, even when this checkout has moved on.
        server_module=github.com/anaregdesign/searchlight/server
        go get "$server_module/hosting@$SEARCHLIGHT_TEST_VERSION"
        [[ $(go list -m -f '{{.Version}}' "$server_module") = "$SEARCHLIGHT_TEST_VERSION" ]]
        manifest=$(go list -m -f '{{.GoMod}}' "$server_module")
        required=$(go mod edit -json "$manifest" | jq -er --arg path "$direct_module" '
            .Require[] | select(.Path == $path) | .Version')
        [[ $(go list -m -f '{{.Version}}' "$direct_module") = "$required" ]]
        [[ -z $(go list -m -f '{{if .Replace}}{{.Path}}{{end}}' all) ]]
        go mod verify
    )
fi

test_consumer() {
    if [[ -n ${SEARCHLIGHT_TEST_VERSION:-} ]]; then
        (cd "$work/consumer" && go test -mod=readonly "$@")
    else
        go test "$@"
    fi
}
