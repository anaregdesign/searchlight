#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
sdk="$PWD"
consumer=$(mktemp -d)
trap 'rm -rf -- "$consumer"' EXIT
case "${1:-}" in
    "") artifact="$consumer/$(npm pack --silent --pack-destination "$consumer")" ;;
    searchlight-sdk@*) artifact=$1 ;;
    /*) artifact=$1 ;;
    *) artifact="$sdk/$1" ;;
esac

# Keep the fixture on the checkout's Go workspace. Resolve JS imports only from
# the new project, where the package must supply all its own runtime dependencies.
export GOWORK="$sdk/../../go.work"
mkdir "$consumer/test"
cp test/{fixture.go,client.test.mjs,consumer.ts} "$consumer/test/"
cd "$consumer"
echo '{"private":true,"type":"module"}' > package.json
npm install --ignore-scripts --no-audit --no-fund "$artifact"
"$sdk/node_modules/.bin/tsc" --strict --noEmit --target es2023 --module nodenext test/consumer.ts
node --test test/client.test.mjs
bun test ./test/client.test.mjs
