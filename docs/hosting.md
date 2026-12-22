# Host Searchlight on a shared listener

[Issue #16](https://github.com/anaregdesign/searchlight/issues/16) extends [SL-19](operations.md) and [GO-03 and GO-04](../sdks/go/contract.md#go-03-mount-the-service). The standalone Server and a trusted host use the same [hosting package](../server/hosting). Existing clients keep the five service paths. See the [glossary](glossary.md) for G129 through G131 and the [application identity rules](authentication.md).

## Requirements

| ID | Contract | Boundary example |
| --- | --- | --- |
| SL-HOST-01 | Load a snapshot with the typed [settings](configuration.md). Open checks the shared cursor key and existing manifests. | Accept exactly 32 bytes. Reject a key of 31 bytes or mixed Hitch routes. |
| SL-HOST-02 | Read product trust roots and metrics grants even without listener settings. | A missing client CA file setting fails. Omitted grants deny all scrapes. |
| SL-HOST-03 | Each readiness check needs a probe slot and checks every index under one deadline of at most two seconds. Retry only capacity errors. | An earlier caller deadline wins. Reject the third concurrent check. Fail on any error left after retries, cancellation or drain, including during the last index read. |
| SL-HOST-04 | Use TLS 1.3 or later. Check the verified client leaf against product trust roots on each RPC and scrape. Preserve exact reader, writer and independent metrics grants. | The same URI SAN under another CA alone grants no access. A reader can search but cannot write. A metrics grant alone cannot search. |
| SL-HOST-05 | Keep Direct and Remote in the same admission pools and byte budget per Runtime. Reserve before decode. | Full slots or insufficient bytes reject the call. Completion, cancellation and timeout release reservations. |
| SL-HOST-06 | The host owns the listener and signals. Open starts no listener, initialization or maintenance. Drain stops new work and fails readiness. Close joins existing calls before releasing the Hitch client. | Repeated close is safe. Reopening the same history with the same key preserves a valid cursor for its caller. |

## Verification

See the [verification record](verification.md) for the assumptions and limits of the model. The standalone Server keeps its HTTPS probes restricted to the deployment network. The host chooses its own probe access policy. Run `searchlight-maintain` separately or open a [maintenance worker](maintenance.md#hosting) through the hosting package.

## Example

Install `github.com/anaregdesign/searchlight/server/hosting@v0.9.0` with `go get`. Supply a fresh multiplexer. Configure the HTTPS listener with `tls.RequireAndVerifyClientCert`, TLS 1.3 or later and the client CA certificates from `cfg.ClientCAFile()` alongside other products' roots. Keep the listener's timeouts bounded.

```go
package example

import (
    "context"
    "net/http"
    "os"

    "github.com/anaregdesign/searchlight/server/hosting"
)

func mount(ctx context.Context, mux *http.ServeMux) (*hosting.Runtime, error) {
    cfg, err := hosting.Load(os.LookupEnv)
    if err != nil {
        return nil, err
    }
    rt, err := hosting.Open(ctx, cfg)
    if err != nil {
        return nil, err
    }
    mux.Handle(rt.Handler())
    mux.Handle("/searchlight/metrics", http.StripPrefix("/searchlight", rt.Metrics()))
    return rt, nil
}
```

Before opening several products, compare `cfg.Keyspaces()` with other reservations. Combine `rt.Ready(ctx)` with the host's other readiness checks. During shutdown call `rt.Drain()`, stop the HTTP server, finish or cancel active requests and call `rt.Close()`. The hosting package owns the Hitch client borrowed by the Direct SDK. A host opening the Direct SDK itself must close its own Hitch client after all calls return.

## Shared maintenance

Use `hosting.LoadMaintenance` with the same registrations. Both configurations report sorted, unique reservations through `Keyspaces()`. Open with `hosting.OpenMaintenance` and call `worker.RegisterWorkers(pool)` before running the host’s Camp pool. Each process uses one pool. A failed registration may leave some tasks registered. On any startup failure or shutdown, call `pool.Drain()`, wait for `pool.Done()` to close, call `worker.ReleaseAssignments(ctx)` with the remaining shutdown budget, then call `worker.Close()`. A premature close returns an error and leaves the pool and its clients intact. See [maintenance](maintenance.md).
