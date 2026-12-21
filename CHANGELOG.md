# Changes

## v0.0.0

Initial Searchlight distribution for server applications. This release implements [the service contract](docs/specification.md) with five ConnectRPC methods, a Go SDK and four commands.

- Install [independently tagged modules](README.md#subprojects) for the wire contract, client and Server. The Server image is `ghcr.io/anaregdesign/searchlight:v0.0.0` and the chart is `oci://ghcr.io/anaregdesign/charts/searchlight-hitch` version `0.0.0`.
- Measure request, analysis, ranking, Hitch and maintenance time with [Prometheus](docs/metrics.md). The local example runs a collector with mTLS.
- Index UTF-8 fields using Unicode 17.0.0 and the mixed-1 analyzer. Search by complete atoms or phrases and page in deterministic BM25 order.
- Publish versioned batches with Hitch SDK v0.15.1 and Store v0.19.0 (Tarp v0.26.1). Use fresh dedicated Keyspaces, manifest format 1 and explicit per-index grants.
- Run stateless replicas with Direct or Gateway, a separate maintenance worker and an offline rebuild command. See the [runbook](docs/runbook.md) before initialization or recovery.

There is no earlier data format to upgrade. During v0, review compatibility before every update. The [verification record](docs/verification.md) describes proof boundaries and outstanding production qualification.
