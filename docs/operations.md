# Operations and delivery

[Issue #1](https://github.com/anaregdesign/searchlight/issues/1) · [Service](specification.md) · [Storage](storage.md) · [Glossary](glossary.md) · [Verification](verification.md)

See the [runbook](runbook.md), [CI checks](../.github/workflows/ci.yml) and [service release](../.github/workflows/release.yml) for executable procedures.

## SL-19 · Service and dependencies

Follow [Flashlight's Go workspace](https://github.com/anaregdesign/flashlight/blob/ed94002f3acbd85a9c5c5f902ac59a52d48cbe28/go.work). Each Go module lives under `github.com/anaregdesign/searchlight/`. The `pb` subproject owns the wire schema and generated bindings. The common `sdks/go` module provides a Remote client and has no Hitch or Server dependency. The optional `sdks/go/direct` module owns the analyzer, index, storage adapter, admission limits and RPC handler. The Server opens the Direct runtime and mounts its handler. Each module pins its dependencies without local replacements in its module file. Keep the four commands together because they share a physical format and must agree on recovery. See the [distribution](../README.md#subprojects).

| Component | Responsibility |
| --- | --- |
| Go SDK and ConnectRPC adapter | Typed calls, status conversion, admission and transport. The SDK preserves uncertain Write outcomes |
| Search core | Analysis, validation, version decisions, matching and ranking with no network dependency |
| Storage adapter | Logical key encoding, guarded publication, directory traversal, streaming merge and reclamation through the public Hitch SDK |
| Server | Serve RPCs. Keep disposable caches only. No persistent local volume |
| Initializer and maintenance worker | Initialize a registered Namespace, run merges, reclaim abandoned stages and perform operator-directed rebuilds. Do not require Whistle to schedule work |

Start from Go 1.26.11, Connect v1.21.1, Protobuf Go v1.36.12 and Hitch SDK v0.18.0. Compare [Flashlight Server](https://github.com/anaregdesign/flashlight/blob/ed94002f3acbd85a9c5c5f902ac59a52d48cbe28/server/go.mod) and [Whistle](https://github.com/anaregdesign/whistle/blob/64196fcb68df8bd37a732da5efbbc48d1e48c8e7/go.mod). Pin Unicode data independently of the compiler's default version. Update pins as a reviewed set with release evidence.

[Issue #8](https://github.com/anaregdesign/searchlight/issues/8) extends SL-19 with [GO-01 through GO-06](../sdks/go/contract.md). Both routes expose the same five operations. In Direct use, the host must authenticate the caller before binding a URI. The URI is checked against the same reader and writer grants as a verified certificate. A reader can search but cannot write. A cursor can cross routes with the same key, caller, request and unchanged history. Changing the caller invalidates it. A rejected write must not change a version. After an unknown Write outcome, reconcile with Get and retain the original version and content.

[Issue #16](https://github.com/anaregdesign/searchlight/issues/16) extends SL-19 with the [hosting package](hosting.md). The host verifies client certificates at its listener and Searchlight checks product trust roots for each RPC and scrape.

[Direct setup](../sdks/go/direct/README.md) uses a borrowed Hitch client. Keep maintenance running separately. Closing the runtime stops admission. Drain in-flight calls before closing the Hitch connection. Startup, grants and cursor keys are controlled by the host. The product route and the storage route are independent.

Read typed `SEARCHLIGHT_*` [environment settings](configuration.md) and mounted files. Apply [CFG-01 through CFG-07](environment.md) from [Issue #10](https://github.com/anaregdesign/searchlight/issues/10) before connecting to Hitch. Each Server binary has one purpose and rejects command-line arguments. Validate names, unique index names within each Namespace, field order, epoch, role grants and budgets before serving. Use mTLS with separate identities for callers and storage. Require explicit grants, verify peer names and reject unknown principals. Load keys and certificates from files. Never forward caller credentials to Hitch.

Follow [Hitch's two access paths](https://github.com/anaregdesign/hitch/blob/v0.23.1/docs/adopting.md#choose-who-coordinates-transactions) and [Flashlight's integration matrix](https://github.com/anaregdesign/flashlight/blob/ed94002f3acbd85a9c5c5f902ac59a52d48cbe28/.github/workflows/ci.yml#L85-L107). Select Hitch Direct for trusted deployments with coordinator credentials and access to all advertised Store origins. Select Gateway for a client identity with access only to Gateway. Choose explicitly with `SEARCHLIGHT_HITCH_MODE=direct` or `gateway`. Authorization, errors and search results must agree. Do not fall back between modes. Whistle uses Hitch Direct.

## SL-20 · Resource bounds and observability

Set separate finite admission limits for Search, Write, other RPCs and maintenance. Require bounded deadlines, a shared byte budget for caches, a separate working-memory budget, and explicit caps on concurrent Hitch calls and in-flight bytes. Reserve capacity before decoding, including input expansion, buffers, heaps, merge streams and results. Release it on success, rejection, cancellation and drain. A saturated pool or unserviceable allocation returns `RESOURCE_EXHAUSTED`. Never silently drop terms, partitions or hits. A cache miss must preserve results. A maintenance worker must have independent resources to make progress when a partition is full.

Start with 32 KiB target blocks, 64 KiB maximum, and no more than 48 blocks per group as in SL-11. These are layout choices. Calibrate process budgets and deadlines on the intended workload before deployment. No production throughput, memory or latency guarantee follows from the chosen sizes.

Restrict the HTTP health listener to the deployment network. Check the local run state for continuous maintenance. See [probe semantics](prometheus.md#health-probes). The foreground Server responds to GET and HEAD probes without a response body and sets `Cache-Control: no-store` even on HTTP 503. `/livez` reports HTTP 204 while the process can answer. `/readyz` requires a reachable Hitch deployment, compatible registered indexes and no drain. Return 204 when ready and 503 otherwise. Readiness is a bounded check of control records and connectivity, never a full scan of postings. Stop admission before shutdown, finish or cancel work by deadline and preserve unknown outcomes.

Protect `/metrics` separately on each Server and maintenance worker. Apply the [shared Prometheus contract](prometheus.md) from [Issue #12](https://github.com/anaregdesign/searchlight/issues/12). Follow the [Prometheus guide](metrics.md) to scrape each process with mTLS. Record each latency as a histogram in seconds and distinguish waiting on Hitch from the inclusive time of its caller. Expose handler counts by method and code, latency by method, HTTP counts and latency by operation and outcome, admission failures, in-flight bytes, cache usage, blocks and bytes read, run counts, stage age, merge backlog, rejected generations, write conflicts and uncertain outcomes. Alert on sustained backlog, storage exhaustion and any integrity failure. Exclude query text, fields, document IDs, credentials and cursors from labels and logs. Monitor Store disk, replication and physical reclamation through Hitch.

## SL-21 · Pull requests and CI

Track changes in GitHub Issues. Check parallel work, branch from updated `main`, link the Issue in the pull request and review changes to requirements, glossary, Lean claims and acceptance cases together. Do not reuse retired requirement IDs.

Use [Whistle CI](https://github.com/anaregdesign/whistle/blob/64196fcb68df8bd37a732da5efbbc48d1e48c8e7/.github/workflows/ci.yml) and [Flashlight's audit checks](https://github.com/anaregdesign/flashlight/blob/ed94002f3acbd85a9c5c5f902ac59a52d48cbe28/.github/workflows/ci.yml#L178-L199) as templates. Require the following before a service release. On pull requests to main, pushes to main and reusable release checks, pin Actions by full commit, verify downloaded tools and use read-only repository permissions by default.

1. Run Buf 1.72.0 lint, format and isolated generation diff. In every module with `GOWORK=off` and `GOTOOLCHAIN=local`, check `go mod tidy -diff`, `go mod verify`, `go vet ./...`, `go test -race ./...` and `go build ./...`. Repeat vet, race tests and builds with the workspace. Before each new pb tag, CI checks an isolated copy of its module against both committed consumer checksums. After tagging, resolve the published version.
2. Pin Lean 4.36.0 as in [Whistle](https://github.com/anaregdesign/whistle/blob/64196fcb68df8bd37a732da5efbbc48d1e48c8e7/formal/lean-toolchain). Run Lake build, kernel replay, declaration and axiom audits with warnings as errors, glossary checks and deliberate negative tests. Compare independent Lean traces and production Go paths. Fail on missing or duplicate cases.
3. Run a short [benchmark](benchmarks.md) to check result and RPC accounting in Hitch Direct mode. Build the image and run `scripts/check-hitch.sh` against three disposable Stores in both modes. Use isolated networks, grants, volumes and credentials. In Gateway mode deny direct Store access to Searchlight. Exercise fresh setup, multi-Server visibility, Prometheus collection, restart, a fenced rebuild and the cases in [Verification](verification.md). Always clean up owned fixtures. Functional workload checks run in CI. Time and capacity comparisons need controlled hosts.
4. Check the generated environment reference and compare the configuration model with the Go implementation.

## SL-22 · Delivery and compatibility

Use a multi-stage [Whistle-style Dockerfile](https://github.com/anaregdesign/whistle/blob/64196fcb68df8bd37a732da5efbbc48d1e48c8e7/Dockerfile) with a digest-pinned builder, `CGO_ENABLED=0`, scratch runtime, CA roots, dependency notices and non-root `65532:65532`. Serve privately on port 8080. Provide Compose for local use. Keep Searchlight replicas stateless, run explicit initialization and place the three persistent Stores on distinct nodes. Support connecting to an existing authorized Hitch deployment with isolated Keyspaces.

Use [Flashlight's module tags](https://github.com/anaregdesign/flashlight/blob/ed94002f3acbd85a9c5c5f902ac59a52d48cbe28/.github/workflows/release-go.yml). Start with `pb/vX.Y.Z`. Verify each changed dependency before releasing the next module in order, `sdks/go/vX.Y.Z`, `sdks/go/direct/vX.Y.Z`, then `server/vX.Y.Z`. Each tag must identify a commit reachable from main. Rerun CI and verify the exact tag and origin from a fresh consumer with the workspace disabled. Only the Server tag publishes `ghcr.io/anaregdesign/searchlight:vX.Y.Z` for `linux/amd64` and `linux/arm64`. Verify both platform entries, run the integration suite against the image digest and publish the GitHub Release. Grant write permissions only to publication jobs. A distribution tag such as `v0.1.0` records the set after verification. It has no root Go module.

Release the [Node.js SDK](../sdks/node) through the [TypeScript SDK workflow](../.github/workflows/sdk-js.yml) on main. Set `version` to the exact version in `package.json`. Start with `publish` disabled to check the npm registry. With `publish` enabled, publish only the tested archive for an absent version. Verify the downloaded bytes, then install by name and version in a fresh project and run the TypeScript and mTLS checks on Node.js and Bun.

During v0, including patch releases, no backward compatibility is guaranteed. Evolve `searchlight.v1` in place. Record the format, analyzer, Unicode data, ranking rules, dependency pins, upgrade and recovery procedure in release notes. Reject unknown formats and incompatible deployments. Use SL-18 for breaking changes. A successful tag build alone does not qualify a deployment.
