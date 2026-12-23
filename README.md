# Searchlight

## Overview

Searchlight is a multilingual full-text search service for server applications. It finds documents with an inverted index and ranks them with BM25. A search for `東京駅 Go` can require both the exact sequence `東京駅` and the word `go` in the same document.

[Hitch](https://github.com/anaregdesign/hitch) Stores own the indexes. The application chooses what to index and who can search it. Choose Hitch Direct or Gateway independently of the application SDK.

## Quick start

From the repository root, run the disposable integration test with Go 1.26.11 or later, Docker Compose, OpenSSL 3, Bash, jq and curl.

```sh
scripts/check-hitch.sh
```

The script starts three Hitch Stores and two Searchlight Servers, exercises both Direct and Gateway connections and removes the test deployment on exit. To keep a private deployment running and search your first document, follow [Try a query](#try-a-query).

If Docker has exhausted its address pools, [select unused private subnets](deploy/README.md#disposable-compose-installation).

<a id="install-a-client"></a>

## SDKs

Use Remote to call a Searchlight Server over ConnectRPC. Use Direct to run the same logic inside a trusted Go process. Both Go clients follow the [Go SDK contract](sdks/go/contract.md).

| Client | Install |
| --- | --- |
| [Go Remote](sdks/go) | `go get github.com/anaregdesign/searchlight/sdks/go@v0.4.0` |
| [Go Direct](sdks/go/direct) | `go get github.com/anaregdesign/searchlight/sdks/go/direct@v0.9.1` |
| [Node.js and Bun](sdks/node) | `npm install --save-exact searchlight-sdk@0.2.0` |

The Remote Go and Node.js 22+ clients support all five methods on Server v0.10.2. The Node.js package includes TypeScript declarations. See [Subprojects](#subprojects) for the wire contract, command installation and independent release tags.

To share an HTTPS listener with another product, mount the five RPCs through the [hosting package](docs/hosting.md). The host can check readiness and expose protected metrics without mounting the standalone probe routes.

## Configuration

Choose `SEARCHLIGHT_HITCH_MODE`, set `namespace` and `name` on each entry of `SEARCHLIGHT_INDEXES` and run `searchlight-init` before starting the Server. Keep the same cursor key on all replicas. Follow the [deployment runbook](docs/runbook.md#configure-a-deployment) for a complete registration.

See the [configuration reference](docs/configuration.md) for settings and examples. The [environment contract](docs/environment.md) defines how the Server handles missing, empty and conflicting values.

## Authentication

RPCs and metrics require mutual TLS 1.3. Give each client a certificate with exactly one URI SAN. Use an absolute URI with a host and match it exactly to the grants for its role. See the [authentication contract](docs/authentication.md).

Grant application URIs access through each index's `readers` and `writers` lists. Grant the scraper access with `SEARCHLIGHT_TLS_METRICS_CLIENT_URIS`. Set `SEARCHLIGHT_HEALTH_ADDR=:8081` for private HTTP probes on a separate port. Keep the port internal.

## Operations

Keep a maintenance worker running. Configure [Hitch notifications](docs/maintenance.md) per index to reduce idle work. Ordinary registrations keep polling. A host can open a separate worker through `hosting.OpenMaintenance`.

Use `/livez` for process health and `/readyz` to route traffic. Keep `searchlight-maintain` running to merge index runs. Scrape the [Server and worker metrics](docs/metrics.md) separately to diagnose search costs and write saturation.

Use the [Prometheus contract](docs/prometheus.md) to compare RPC latency, traffic and admission across services.

## Specification

The [service specification](docs/specification.md) covers multilingual matching, ranking, writes and index ownership. The [verification record](docs/verification.md) maps these requirements to Lean proofs and executable tests.

## Migration

For the Server upgrade from v0.9.0 to v0.10.2 keep existing indexes. Set
`SEARCHLIGHT_HEALTH_ADDR` on each process that needs probes and use a
different port for maintenance metrics. Change the probe target and the
Server image together. Server v0.10.2 uses Direct SDK v0.9.1 for maintenance
assignment release recovery. The storage format and Remote clients are unchanged.

**During v0, even patch releases can change the API or storage format.** Check the [release notes](CHANGELOG.md) and use fresh dedicated Keyspaces with Hitch v0.23.1 for a new deployment.

For a new deployment start with one empty Keyspace per Namespace. The examples use `main`, which selects `searchlight.main`. Calls require an explicit Namespace and index. Use the versions listed below together.

## Product guide

### Service boundaries

```text
                          Application
                       /       |        \
             Flashlight    Searchlight    Whistle
             documents     full-text      messaging
                       \       |        /
                          Hitch SDK
                              |
                       Hitch Stores
                     Tarp in each Store
```

Each service uses Hitch independently. **Only Searchlight and Hitch are needed for search.** The application can use [Flint](https://github.com/anaregdesign/flint) for sign-in, [Flashlight](https://github.com/anaregdesign/flashlight) as a source and [Whistle](https://github.com/anaregdesign/whistle) to deliver work. Searchlight never opens their data. [Hitch](https://github.com/anaregdesign/hitch) owns distributed storage and [Tarp](https://github.com/anaregdesign/tarp) owns local persistence.

### Subprojects

| Subproject | Tag or package | Contents |
| --- | --- | --- |
| [pb](pb) | `pb/v0.2.0` | Protobuf schema and generated Go bindings for ConnectRPC |
| [sdks/go](sdks/go) | `sdks/go/v0.4.0` | Go client for applications and [workload runner](docs/benchmarks.md). Depends on pb and transport libraries only |
| [sdks/go/direct](sdks/go/direct) | `sdks/go/direct/v0.9.1` | Run the search engine in a trusted Go application or mount its ConnectRPC handler |
| [sdks/node](sdks/node) | `searchlight-sdk@0.2.0` | TypeScript client for Node.js and Bun, built from the same Protobuf schema |
| [server](server) | `server/v0.10.2` | Public hosting package and four commands for serving, initialization, maintenance and rebuild |

The [Go workspace](go.work) builds all four modules together. Each has its own `go.mod` and can be installed separately. Use `go install github.com/anaregdesign/searchlight/server/cmd/...@v0.10.2` for all commands. The [Lean project](formal) verifies model properties and supplies differential tests.

### Try a query

Start a private deployment for the Go example below or the [Node.js example](sdks/node#write-and-search).

```sh
scripts/check-hitch.sh direct --serve
```

Keep this terminal open. In another terminal, save the following as `main.go` in a new directory.

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"
    "path/filepath"
    "time"

    "github.com/anaregdesign/searchlight/sdks/go"
)

func main() {
    if len(os.Args) != 3 {
        log.Fatal("pass the HTTPS URL and writer directory printed by the fixture")
    }
    pem := func(name string) string { return filepath.Join(os.Args[2], name+".pem") }
    client, err := sdk.Open(os.Args[1], pem("ca"), pem("cert"), pem("key"))
    if err != nil { log.Fatal(err) }
    defer client.CloseIdleConnections()
    ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
    defer cancel()
    const name = "articles"
    info, err := client.DescribeIndex(ctx, "main", name)
    if err != nil { log.Fatal(err) }
    _, err = client.Write(ctx, &sdk.WriteRequest{
        Namespace: "main", Index: name, Epoch: info.Epoch,
        Changes: []*sdk.Change{
            sdk.Put("station", 1, &sdk.Field{Name: "body", Text: "東京駅, Go"}),
        },
    })
    if err != nil { log.Fatal(err) }
    results, err := client.Search(ctx, &sdk.SearchRequest{
        Namespace: "main", Index: name, Epoch: info.Epoch, Text: "東京駅 GO", Mode: sdk.Phrase,
        ReturnFields: []string{"body"},
    })
    if err != nil { log.Fatal(err) }
    for _, hit := range results.Hits {
        fmt.Println(hit.Id, hit.Version, hit.ScoreNanos, hit.Fields[0].Text)
    }
}
```

Replace the last two arguments with the HTTPS URL and writer directory printed by the fixture.

```sh
go mod init example.com/search
go get github.com/anaregdesign/searchlight/sdks/go@v0.4.0
go run . HTTPS_URL WRITER_DIRECTORY
```

The single hit is `station 1 863046216 東京駅, Go`. Open the printed Prometheus URL to inspect [latency, saturation and storage work](docs/metrics.md). Stop the fixture with Ctrl+C to remove the test data.

Use `ReturnFields` for a page of up to 64 hits with original text from the same read point. Omit it for up to 100 hits with only document IDs, versions and scores. Keep field names and order unchanged when following a cursor.

A Write replaces all fields. Increment the version even when recreating a deleted ID. After a lost response, keep the same version and payload and reconcile with Get. On a changed generation, restart pagination from the first page. See [the SDK integration test](sdks/go/integration_test.go) for deletes, retries, authorization and cursor handling.

### Development

[Issue #1](https://github.com/anaregdesign/searchlight/issues/1) defines the contract. [Issue #2](https://github.com/anaregdesign/searchlight/issues/2) tracks the first implementation. [Issue #4](https://github.com/anaregdesign/searchlight/issues/4) covers the [multilingual benchmarks](docs/benchmarks.md) and projection. Run `go test -race ./pb/... ./sdks/go/... ./sdks/go/direct/... ./server/...`, `scripts/check-differential.sh` and `scripts/check-hitch.sh` from the repository root. Follow the [CI workflow](.github/workflows/ci.yml) for generation, proof checks and deployment tests.

| Start here | What it defines |
| --- | --- |
| [Service contract](docs/specification.md) | Ownership, writes, multilingual matching, ranking and a worked example |
| [Namespace](docs/specification.md#namespace) | Group related indexes in one Keyspace on a fresh deployment |
| [Storage design](docs/storage.md) | Ordered keys, physical cost, packed postings, atomic visibility and recovery |
| [Operations and delivery](docs/operations.md) | Service boundaries, deployment, CI and release policy |
| [Verification record](docs/verification.md) | Acceptance cases, Lean obligations and evidence still needed |
| [Glossary](docs/glossary.md) | Shared terms and their defining requirements |
