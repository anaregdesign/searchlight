# Searchlight Go SDK

Use `*sdk.Client` for DescribeIndex, Write, Get, Analyze and Search. Choose a route at construction and keep the calling code unchanged. The [shared contract](contract.md) covers identity, outcomes and resource ownership.

- **Remote** uses `sdk.Open` or `sdk.NewClient` over ConnectRPC with binary Protobuf. This module has no Hitch dependency.
- **Direct** uses [the optional module](direct) to run the same operations inside a trusted Go process with Hitch access. The standalone Server uses this module to serve Remote calls.

## Install

```sh
go get github.com/anaregdesign/searchlight/sdks/go@v0.4.0
```

Use Server v0.8.0. Select the Namespace and index explicitly for all five operations. DescribeIndex returns the epoch for the other four calls.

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
    info, err := client.DescribeIndex(ctx, "main", "articles")
    if err != nil {
        return nil, err
    }
    return client.Search(ctx, &sdk.SearchRequest{
        Namespace: "main", Index: "articles", Epoch: info.Epoch, Text: "東京駅 go",
        Mode: sdk.Phrase, ReturnFields: []string{"body"},
    })
}
```

Reuse a client for concurrent requests. Keep the query, requested fields and epoch fixed while following a cursor. A failed Write may have committed. Preserve the exact batch and reconcile with Get before advancing versions. The [runnable example](../../README.md#try-a-query) includes a local deployment and Write.

## Develop from a checkout

Run `go test -race ./...` here to use local bindings. Use `GOWORK=off go test -race ./...` to test the pinned dependency. Run `scripts/check-hitch.sh` from the repository root for the [integration suite](integration_test.go).
