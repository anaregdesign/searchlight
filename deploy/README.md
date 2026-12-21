# Running Searchlight

## Disposable Compose installation

From the repository root on a machine with Docker Compose v2+, OpenSSL 3, curl, jq and the Go version in `go.work`, run one of these commands.

```sh
scripts/check-hitch.sh direct --serve
scripts/check-hitch.sh gateway --serve
```

Each launch builds this checkout, generates two disposable certificate authorities and starts three fresh Hitch Stores, two Searchlight Servers and one maintenance worker. Hitch Direct uses a coordinator identity. Gateway gives Searchlight only the client identity and the Gateway origin. The Gateway alone joins both the private Store network and the application network. Neither route publishes any Hitch port.

Use the printed HTTPS URL with `sdk.Open` and the files `ca.pem`, `cert.pem` and `key.pem` from the printed writer directory. The indexes `articles` and `secondary` each have `body` and `title` fields. The former places two partitions on different shards. The fixture binds to loopback. The certificates expire after a day. **Ctrl+C deletes the fixture, including its data.**

To run the tests instead, omit `--serve`. With no arguments `scripts/check-hitch.sh` exercises both routes in separate fixtures. Each run checks index initialization, executes the public SDK against both Servers, restarts the Servers and verifies retained state. It queries a local Prometheus instance and checks a fenced rebuild twice into a dedicated Keyspace. It also stops all Stores and checks for HTTP 503 on `/readyz` and 204 on `/livez`. Set `SEARCHLIGHT_TEST_IMAGE` to an existing tagged or digest-pinned Searchlight image to skip the build. If Docker's default pools are full, set `SEARCHLIGHT_TEST_SUBNET` and `SEARCHLIGHT_TEST_STORE_SUBNET` to two distinct unused private IPv4 CIDRs.

Open the printed Prometheus URL during `--serve` to check the [scrape and latency queries](../docs/metrics.md).

## Kubernetes

See the [chart guide](helm/searchlight-hitch/README.md) for installation, required Secrets, external Hitch and upgrades. From a clean checkout with Helm, kind, kubectl and the Compose test prerequisites installed, run the following.

```sh
deploy/helm/check.sh
deploy/helm/kind-smoke.sh
```

The first command lints, packages and renders the chart, including invalid and external connection cases. The second creates its own kind cluster and temporary kubeconfig. It installs in Hitch Direct mode, upgrades to two Servers using Gateway, then uninstalls and reinstalls against the same PVCs. SDK assertions run after each stage. The check removes this cluster on exit. It verifies the NetworkPolicy resources. Enforcing them in a deployment requires an appropriate CNI.

## Distribution

The `server/vX.Y.Z` module release publishes the `vX.Y.Z` service image. The `pb` and `sdks/go` modules have independent tags. The [chart release workflow](../.github/workflows/release-helm.yml) uses a separate `chart/vX.Y.Z` tag. It checks the image's two platform entries and verifies the amd64 revision against the service tag, writes the digest into the packaged values and runs the upgrade test using that package. The publication job compares the pulled OCI archive byte-for-byte with the tested artifact.

The Store, Gateway, Helm and kind checks adapt [Flashlight](https://github.com/anaregdesign/flashlight/tree/ed94002f3acbd85a9c5c5f902ac59a52d48cbe28). See [its license](LICENSE.flashlight).
