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
        go get "$direct_module@$SEARCHLIGHT_TEST_VERSION" \
            "github.com/anaregdesign/searchlight/server/hosting@$SEARCHLIGHT_TEST_VERSION"
        for name in "$direct_module" github.com/anaregdesign/searchlight/server; do
            [[ $(go list -m -f '{{.Version}}' "$name") = "$SEARCHLIGHT_TEST_VERSION" ]]
        done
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
