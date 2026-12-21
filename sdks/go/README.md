# Searchlight Go SDK

Use this client with Searchlight Server v0.1.0. It supports DescribeIndex, Write, Get, Analyze and Search over ConnectRPC with binary Protobuf.

## Install

```sh
go get github.com/anaregdesign/searchlight/sdks/go@v0.2.0
```

To upgrade, replace the final `/sdk` in imports with `/sdks/go`. The package name stays `sdk`. Run `go mod tidy` and test your application. Releases use GitHub tags such as `sdks/go/v0.2.0`.

## Search an index

Pass the HTTPS origin and paths to the CA bundle, client certificate and private key. The certificate must identify a reader or writer of the index. Set a deadline on the context.

```go
package example

import (
    "context"

    "github.com/anaregdesign/searchlight/sdks/go"
)

func search(ctx context.Context, origin, ca, cert, key string) (*sdk.SearchResponse, error) {
    client, err := sdk.Open(origin, ca, cert, key)
    if err != nil {
        return nil, err
    }
    defer client.CloseIdleConnections()
    info, err := client.DescribeIndex(ctx, "articles")
    if err != nil {
        return nil, err
    }
    return client.Search(ctx, &sdk.SearchRequest{
        Index: "articles", Epoch: info.Epoch, Text: "東京駅 go",
        Mode: sdk.Phrase, ReturnFields: []string{"body"},
    })
}
```

Reuse a client for concurrent requests. Keep the query, requested fields and epoch fixed while following a cursor. A failed Write may have committed. Preserve the exact batch and reconcile with Get before advancing versions. The [runnable example](../../README.md#try-a-query) includes a local deployment and Write.

## Develop from a checkout

Run `go test -race ./...` here to use local bindings. Use `GOWORK=off go test -race ./...` to test the pinned dependency. Run `scripts/check-hitch.sh` from the repository root for the [integration suite](integration_test.go).
