# Searchlight

Searchlight is a multilingual full-text search service for server applications. It finds documents with an inverted index and ranks them with BM25. A search for `東京駅 Go` can require both the exact sequence `東京駅` and the word `go` in the same document.

[Release notes](CHANGELOG.md) · [Server setup](docs/runbook.md) · [Helm](deploy/helm/searchlight-hitch/README.md) · [Go SDK](sdks/go) · [Node.js SDK](sdks/node)

**During v0, even patch releases can change the API or storage format.** Use fresh dedicated Keyspaces with Hitch v0.19.0 for this release.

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

Each service uses Hitch independently. **Only Searchlight and Hitch are needed for search.** The application decides what to index and who may see it. It can use [Flint](https://github.com/anaregdesign/flint) for sign-in, [Flashlight](https://github.com/anaregdesign/flashlight) as a source and [Whistle](https://github.com/anaregdesign/whistle) to deliver work. Searchlight never opens their data. [Hitch](https://github.com/anaregdesign/hitch) owns distributed storage and [Tarp](https://github.com/anaregdesign/tarp) owns local persistence.

## Subprojects

| Subproject | Tag or package | Contents |
| --- | --- | --- |
| [pb](pb) | `pb/v0.1.0` | Protobuf schema and generated Go bindings for ConnectRPC |
| [sdks/go](sdks/go) | `sdks/go/v0.3.0` | Go client for applications and [workload runner](docs/benchmarks.md). Depends on pb and transport libraries only |
| [sdks/go/direct](sdks/go/direct) | `sdks/go/direct/v0.3.0` | Run the search engine in a trusted Go application or mount its ConnectRPC handler |
| [sdks/node](sdks/node) | `searchlight-sdk@0.1.0` | TypeScript client for Node.js and Bun, built from the same Protobuf schema |
| [server](server) | `server/v0.3.0` | Four commands for serving, initialization, maintenance and rebuild in the Linux image |
| [Helm chart](deploy/helm/searchlight-hitch) | `chart/v0.1.0` | Deployment for Kubernetes, packaged with the verified Server image digest |

The [Go workspace](go.work) builds all four modules together. Each has its own `go.mod` and can be installed separately. Use `go install github.com/anaregdesign/searchlight/server/cmd/...@v0.3.0` for all commands. The [Lean project](formal) verifies model properties and supplies differential tests.

## Install a client

| Runtime | Install |
| --- | --- |
| [Go](sdks/go) | `go get github.com/anaregdesign/searchlight/sdks/go@v0.3.0` |
| [Node.js 22+](sdks/node) | `npm install --save-exact searchlight-sdk@0.1.0` |

For Go, change the import path from `/sdk` to `/sdks/go` and run `go mod tidy`. The package name remains `sdk`. The Remote Go client and the Node.js client use mTLS and support all five methods on Server v0.3.0. The [Direct Go client](sdks/go/direct) runs the same operations in process. See the [shared contract](sdks/go/contract.md).

## Try a query

With Go 1.26.11 or later, Docker Compose, OpenSSL 3, Bash, jq and curl, run `scripts/check-hitch.sh direct --serve` from this checkout. It starts a private test deployment for the [Node.js example](sdks/node#write-and-search) and the Go example below. In another terminal, save the following as `main.go` in a new directory.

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
    info, err := client.DescribeIndex(ctx, name)
    if err != nil { log.Fatal(err) }
    _, err = client.Write(ctx, &sdk.WriteRequest{
        Index: name, Epoch: info.Epoch,
        Changes: []*sdk.Change{
            sdk.Put("station", 1, &sdk.Field{Name: "body", Text: "東京駅, Go"}),
        },
    })
    if err != nil { log.Fatal(err) }
    results, err := client.Search(ctx, &sdk.SearchRequest{
        Index: name, Epoch: info.Epoch, Text: "東京駅 GO", Mode: sdk.Phrase,
        ReturnFields: []string{"body"},
    })
    if err != nil { log.Fatal(err) }
    for _, hit := range results.Hits {
        fmt.Println(hit.Id, hit.Version, hit.ScoreNanos, hit.Fields[0].Text)
    }
}
```

Run `go mod init example.com/search`, `go get github.com/anaregdesign/searchlight/sdks/go@v0.3.0` and `go run . HTTPS_URL WRITER_DIRECTORY` with the two printed values. The single hit is `station 1 863046216 東京駅, Go`. Open the printed Prometheus URL to inspect [latency, saturation and storage work](docs/metrics.md). Stop the fixture with Ctrl+C to remove the test data.

Use `ReturnFields` for a page of up to 64 hits with original text from the same read point. Omit it for up to 100 hits with only document IDs, versions and scores. Keep field names and order unchanged when following a cursor.

A Write replaces all fields. Increment the version even when recreating a deleted ID. After a lost response, keep the same version and payload and reconcile with Get. On a changed generation, restart pagination from the first page. See [the SDK integration test](sdks/go/integration_test.go) for deletes, retries, authorization and cursor handling.

## Development

[Issue #1](https://github.com/anaregdesign/searchlight/issues/1) defines the contract. [Issue #2](https://github.com/anaregdesign/searchlight/issues/2) tracks the first implementation. [Issue #4](https://github.com/anaregdesign/searchlight/issues/4) covers the [multilingual benchmarks](docs/benchmarks.md) and projection. Run `go test -race ./pb/... ./sdks/go/... ./sdks/go/direct/... ./server/...`, `scripts/check-differential.sh` and `scripts/check-hitch.sh` from the repository root. Follow the [CI workflow](.github/workflows/ci.yml) for generation, proof checks and deployment tests.

| Start here | What it defines |
| --- | --- |
| [Service contract](docs/specification.md) | Ownership, writes, multilingual matching, ranking and a worked example |
| [Storage design](docs/storage.md) | Ordered keys, physical cost, packed postings, atomic visibility and recovery |
| [Operations and delivery](docs/operations.md) | Service boundaries, deployment, CI and release policy |
| [Verification record](docs/verification.md) | Acceptance cases, Lean obligations and evidence still needed |
| [Glossary](docs/glossary.md) | Shared terms and their defining requirements |
