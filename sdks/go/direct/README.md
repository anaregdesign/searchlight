# Searchlight Direct

Run Searchlight in a trusted Go process with access to the Hitch Keyspace for each Namespace. The [Remote client](..) and Direct client both return `*sdk.Client`. Both use the same grants, index implementation, errors and cursor format. The Hitch connection can independently use Hitch Direct or Gateway.

```sh
go get github.com/anaregdesign/searchlight/sdks/go/direct@v0.9.0
```

## Open a client

Provision the index with `searchlight-init` or call `direct.Initialize(ctx, hc, indexes)` once using the same index definitions. Supply a connected Hitch client and the 32 random bytes shared by your Searchlight replicas. The application authenticates the caller. Never bind an identity taken from an untrusted request.

```go
package example

import (
    "context"

    hitch "github.com/anaregdesign/hitch/sdk"
    "github.com/anaregdesign/searchlight/sdks/go"
    "github.com/anaregdesign/searchlight/sdks/go/direct"
)

func search(ctx context.Context, hc *hitch.Client, key []byte) (*sdk.SearchResponse, error) {
    const reader = "spiffe://example/app"
    rt, err := direct.Open(ctx, direct.Config{
        Hitch: hc, CursorKey: key,
        Indexes: []direct.Index{{
            Name: "articles", Namespace: "main",
            Fields: []string{"body", "title"}, Partitions: 2,
            Readers: []string{reader},
        }},
    })
    if err != nil {
        return nil, err
    }
    defer rt.Close()
    c, err := rt.NewClient(reader)
    if err != nil {
        return nil, err
    }
    info, err := c.DescribeIndex(ctx, "main", "articles")
    if err != nil {
        return nil, err
    }
    return c.Search(ctx, &sdk.SearchRequest{
        Namespace: "main", Index: "articles", Epoch: info.Epoch, Text: "東京駅 go", Mode: sdk.Phrase,
    })
}
```

Reuse one runtime across calls. A valid URI without a grant receives permission denied on the operation. Keep the original version and content after an uncertain Write and reconcile with Get. See the [shared contract](../contract.md).

## Host a service

Register `mux.Handle(rt.Handler())` on an HTTPS listener that verifies client certificates. The handler binds callers to the verified URI SAN and rejects anonymous requests. Use `rt.Ready(ctx)` to check all indexes and mount `rt.Metrics()` for authorized scrapes. The standalone paths remain available through `rt.Operations()`. When sharing a listener with other services, use the [hosting package](../../../docs/hosting.md) to enforce Searchlight trust roots on each RPC and scrape. Direct invocations and RPCs share admission limits. The [admission metrics](../../../docs/metrics.md) include both routes. Connect handler metrics cover Remote calls only. The Server owns credentials, listeners and shutdown. `rt.Close()` is idempotent. It rejects new work and lets admitted calls finish under their deadlines. Wait for callers and HTTP shutdown before closing the borrowed Hitch client.

Set `Index.MaintenanceEvents` only after provisioning the [Hitch Topic and Group](../../../docs/maintenance.md) for that Keyspace. An enabled Write publishes one marker with the changed heads. A missing grant or insufficient messaging budget can reject the Write. The shared pool schedules reconciliation even when no event arrives.

Keep `searchlight-maintain` running or use `direct.OpenMaintenance(ctx, hc, indexes, metricsReaders, consumer)` and start `worker.RunWorkers(ctx, onRetry)` explicitly. Cancel its context and wait for the result on shutdown. In a shared host use `worker.RegisterWorkers(pool, onRetry)`, then drain and join that pool and call `worker.ReleaseAssignments(ctx)` before closing the caller’s Hitch client. Use `worker.Once(ctx)` for one pass. Initialization and maintenance need no cursor key. Fence source and destination during `direct.Rebuild`. See the [runbook](../../../docs/runbook.md).
