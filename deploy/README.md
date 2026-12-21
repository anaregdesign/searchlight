# Running Searchlight

## Disposable Compose installation

From the repository root on a machine with Docker Compose v2+, OpenSSL 3, curl, jq and the Go version in `go.work`, run one of these commands.

```sh
scripts/check-hitch.sh direct --serve
scripts/check-hitch.sh gateway --serve
```

Each launch builds this checkout, generates three disposable certificate authorities and starts three fresh Hitch Stores, two Searchlight Servers and one maintenance worker. Hitch Direct uses a coordinator identity. Gateway gives Searchlight only the client identity and the Gateway origin. The Gateway alone joins both the private Store network and the application network. Neither route publishes any Hitch port.

Use the printed HTTPS URL with `sdk.Open` and the files `ca.pem`, `cert.pem` and `key.pem` from the printed writer directory. In Namespace `main`, the indexes `articles` and `secondary` each have `body` and `title` fields. The former places two partitions on different shards. Namespace `preview` also has an independent `articles` index. The fixture binds to loopback. The certificates expire after a day. **Ctrl+C deletes the fixture, including its data.**

To run the tests instead, omit `--serve`. With no arguments `scripts/check-hitch.sh` exercises both routes in separate fixtures. Each run checks index initialization, executes the public SDK against both Servers, restarts the Servers and verifies retained state. It queries a local Prometheus instance and checks a fenced rebuild twice within the same Namespace. It also stops all Stores and checks for HTTP 503 on `/readyz` and 204 on `/livez`. The external consumer shares a listener with a second application issuer and rejects its matching writer and metrics identities. Set `SEARCHLIGHT_TEST_IMAGE` to an existing tagged or digest-pinned Searchlight image to skip the build. If Docker's default pools are full, set `SEARCHLIGHT_TEST_SUBNET` and `SEARCHLIGHT_TEST_STORE_SUBNET` to two distinct unused private IPv4 CIDRs.

Open the printed Prometheus URL during `--serve` to check the [scrape and latency queries](../docs/metrics.md).

## Distribution

The [Server release](../.github/workflows/release.yml) publishes the `server/vX.Y.Z` module and `ghcr.io/anaregdesign/searchlight:vX.Y.Z` image. The `pb`, `sdks/go` and `sdks/go/direct` modules have independent tags. Use the [configuration reference](../docs/configuration.md) and [runbook](../docs/runbook.md) to set up your own deployment with one Keyspace per Namespace.

The Store and Gateway checks adapt [Flashlight](https://github.com/anaregdesign/flashlight/tree/ed94002f3acbd85a9c5c5f902ac59a52d48cbe28). See [its license](LICENSE.flashlight).
