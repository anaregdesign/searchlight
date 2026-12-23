# Changes

## Server v0.10.2

- Use Direct SDK v0.9.1 for bounded maintenance assignment release recovery after shared pool shutdown. Keep existing indexes and registrations; no API, storage format, analyzer, Unicode data or ranking changes.

## Direct SDK v0.9.1

- Recover an unavailable maintenance assignment release with one individual retry, only after a check of the original owner, generation, epoch, cluster incarnation and routing revision. Keep failures visible when release remains unconfirmed.
- Shared hosts still drain and join their Camp pool before releasing assignments and closing Hitch. Public APIs, dependency versions, index format, analyzer, Unicode data and ranking are unchanged. Existing indexes need no rebuild.

## Server v0.10.1

- The release test now resolves the Direct SDK version required by the published Server. Use v0.10.1 for the private probe upgrade. The v0.10.0 workflow required Direct v0.10.0 in error after publishing its image. Both Server versions use Direct v0.9.0 and have identical runtime code.

## Server v0.10.0

- Move probes to a dedicated private HTTP port. Set `SEARCHLIGHT_HEALTH_ADDR` on the Server and continuous worker. RPC and metrics listeners require mTLS. No SDK or storage changes.

## Server and Direct SDK v0.9.0

- Use Camp v0.4.0 and Hitch SDK v0.18.0 with Store and Gateway v0.23.1.
- Maintenance uses one assigned Receiver across enabled Namespaces. Provision a single replay partition per participating Keyspace. Set a distinct `SEARCHLIGHT_MAINTENANCE_CONSUMER` on each managed replica.
- Pass the Consumer to `direct.OpenMaintenance`. An empty string selects a random identity. Shared hosts join the pool, call `ReleaseAssignments(ctx)` and close maintenance. Remote API, manifest and application client versions are unchanged.

## Server and Direct SDK v0.8.0, Go client v0.4.0, Protobuf and Node.js SDK v0.2.0

- Start with empty storage. Every registration and request needs a [Namespace](docs/specification.md#namespace). The `main` Namespace derives the Hitch Keyspace `searchlight.main`. Identify each index by its Namespace and local name. Use these client, wire and server versions together.
- Store each index history under its own four-byte prefix. Rebuild one index in its Namespace with a fresh epoch. Metrics identify indexes as `namespace.name`.
- Register [maintenance](docs/maintenance.md) with a shared Camp pool. The worker checks each marker in a delivery and acknowledges only after all affected indexes succeed.

## Direct SDK and Server v0.7.0

- [Enable maintenance notifications](docs/maintenance.md) per index after provisioning Hitch. Existing registrations keep polling. Update all loaders before enabling notifications.
- Open maintenance through the hosting package. Run the worker separately from the foreground service. Both the worker and the standalone command reconcile missed events.

## Direct SDK and Server v0.6.0

- [Share an HTTPS listener](docs/hosting.md) through `server/hosting`. Configure Searchlight independently of the host address and serving key. The package verifies Searchlight client trust on every RPC and scrape.
- Expose readiness, probes and metrics separately in the Direct SDK. Keep the existing standalone commands, service paths, client APIs, cursor and index formats.

## Direct SDK and Server v0.5.0

- Use one verified client certificate URI for RPCs and metrics. Replace grants with wildcards, credentials, queries or fragments before upgrading. See [authentication](docs/authentication.md).
- Scrapes with no usable identity now receive 401 when the request reaches HTTP. A valid identity without a scrape grant receives 403. Health probes retain their existing access rules.
- No changes to the wire schema, storage format, Remote Go client or Node.js package.

## Direct SDK and Server v0.4.0

- Update all four commands and their [environment settings](docs/configuration.md) together. Hitch Direct now requires three explicit Store IDs with HTTPS origins and ports. Keep the ID for each previous array position. Remove empty values, including the variable for the other route.
- Update [Prometheus queries](docs/metrics.md#upgrade-from-v030) to separate Connect handlers, HTTP requests and shared admission pools. The foreground Server now answers GET and HEAD probes with an empty body and `Cache-Control: no-store`.
- Use the Server image or install the Server commands directly. See the [Compose fixture](deploy/README.md) for a private test deployment. No change to the index format, analyzer, Unicode data, ranking, Hitch version, client API or Protobuf schema is required.

## Go SDK, Direct SDK and Server v0.3.0

- Select [Direct](sdks/go/direct) to run Searchlight inside a trusted Go application. The [Remote client](sdks/go) keeps its existing constructors. Both use the same Client API.
- The Server mounts the Direct handler. The four commands keep their environment settings. No change to the Protobuf schema, cursor format, index format or Node.js package is required.

## Go SDK v0.2.0 and Node.js SDK 0.1.0

- Update Go imports to `github.com/anaregdesign/searchlight/sdks/go`. Existing `sdk` calls are unchanged.
- Use [searchlight-sdk](sdks/node) for Node.js and Bun. The package includes TypeScript declarations.
- Both clients target Server v0.1.0. No changes to bindings, storage, ranking or deployment are required.

## v0.1.0

- Use `SearchRequest.ReturnFields` to retrieve original text in rank order without extra Get calls. Keep the requested names in order across pages. The maximum is 64 hits with fields or 100 without.
- Restart pagination after upgrading. Servers accept only cursor format 2. Drain older Servers before switching traffic and use matching SDK and bindings. Manifest format 1, `mixed-1`, Unicode data, BM25 and Hitch pins are unchanged. Retain the same registration and epoch for an existing index. No rebuild is needed for this change.
- Reuse verified immutable blocks across requests, group reads across partitions and analyze each incoming document once. Only concurrent searches already waiting before a new head read can share its result. [Cache metrics](docs/metrics.md) now include prefetch lookups.
- Reproduce the [workloads](docs/benchmarks.md) on three Hitch Stores. See [Issue #4](https://github.com/anaregdesign/searchlight/issues/4) for the comparison and release evidence.

## v0.0.0

Initial Searchlight distribution for server applications. This release implements [the service contract](docs/specification.md) with five ConnectRPC methods, a Go SDK and four commands.

- Install [independently tagged modules](README.md#subprojects) for the wire contract, client and Server. The Server image is `ghcr.io/anaregdesign/searchlight:v0.0.0`.
- Measure request, analysis, ranking, Hitch and maintenance time with [Prometheus](docs/metrics.md). The local example runs a collector with mTLS.
- Index UTF-8 fields using Unicode 17.0.0 and the mixed-1 analyzer. Search by complete atoms or phrases and page in deterministic BM25 order.
- Publish versioned batches with Hitch SDK v0.15.1 and Store v0.19.0 (Tarp v0.26.1). Use fresh dedicated Keyspaces, manifest format 1 and explicit per-index grants.
- Run stateless replicas with Direct or Gateway, a separate maintenance worker and an offline rebuild command. See the [runbook](docs/runbook.md) before initialization or recovery.

There is no earlier data format to upgrade. During v0, review compatibility before every update. The [verification record](docs/verification.md) describes proof boundaries and outstanding production qualification.
