# Searchlight verification record

## Scope

Read the [service contract](specification.md) and [application identity rules](authentication.md)
with the evidence at the same revision.

## Requirements and evidence

| Requirements | Lean or structural check | Executable evidence |
| --- | --- | --- |
| GO-01 to GO-06 | [ClientParity](../formal/ClientParity.lean) models selected traces. | [Client checks](../scripts/check-client-parity.sh) and live calls |
| CFG-01 to CFG-07 | [Configuration](../formal/Configuration.lean) classifies settings and routes. | [Loader checks](../scripts/check-environment.sh) |
| AUTH-01 | [Authentication](../formal/Authentication.lean) proves `exact`, `unauthenticated`, `ambiguous` and `header_independent`. | [TestAuthenticationVectors](../sdks/go/direct/internal/identity/identity_contract_test.go) |
| AUTH-02 | `allowed_iff` and `closed` characterize membership and empty grants. | [Live TLS checks](../scripts/check-hitch.sh) |
| AUTH-03 | `direct_parity` compares decisions given the same identity and grant. | [Direct and Remote calls](../sdks/go/direct) |
| MET-01 to MET-04 and OPS-01 to OPS-02 | [ServiceOperations](../formal/ServiceOperations.lean) models the vocabulary and probe outcomes. | [Scrape and probe checks](../scripts/check-operations.sh) |
| DOC-01 | Check the service and verification sections in order. | [Document checks](../scripts/check-specification.py) |
| DOC-02 | Check requirement links, IDs and missing sections. | [CI](../.github/workflows/ci.yml) |
| DOC-03 | Check README sections and links to the shared contracts. | [README](../README.md) |

## Verification commands

Run from the repository root with the pinned Lean and Go toolchains.
The live fixture also needs Docker.

```sh
(cd formal && lake build && lake env lean -DwarningAsError=true Verify.lean)
scripts/check-client-parity.sh sdks/go/direct
scripts/check-environment.sh
scripts/check-operations.sh
scripts/check-authentication.sh
scripts/check-hosting.sh
scripts/check-maintenance.sh
scripts/check-modules.sh
scripts/check-hitch.sh
```

## Verification boundary

- **Proven** — The listed decision rules hold for the modeled inputs. The [authentication audit](../scripts/verify-authentication.lean) checks theorem types and assumptions.
- **Tested** — Go evaluates 21 identity vectors from Lean and additional malformed URI cases. Live calls exercise the TLS listener, grants and metrics.
- **Assumed** — The TLS stack verifies the chain, Go parses certificate fields, the operator provisions the intended trust roots and the Direct host authenticates the caller.
- **Unverified** — The Lean model does not prove TLS, URI parsing, the complete Go implementation, application policy or deployment correctness.

### Hosting evidence

[Issue #16](https://github.com/anaregdesign/searchlight/issues/16) covers the [hosting package](hosting.md) from [the previous Server](https://github.com/anaregdesign/searchlight/commit/53dcd421938e7a02235ec7bfd29b6a72bfae6b4f). Use the commit checked out for each CI run and the commands above. The [model](../formal/Hosting.lean), [audit](../scripts/verify-hosting.lean) and [Go comparison](../scripts/check-hosting.sh) share one revision.

| ID | Proven in Hosting | Tested by Go | Assumed | Unverified by the model |
| --- | --- | --- | --- | --- |
| SL-HOST-01 | `scope` and the existing Configuration route rules | `TestSharedListener` rejects mixed routes and a short cursor key | Mounted files represent the deployment | File contents |
| SL-HOST-02 | `scope` preserves grant handling without listener settings | `TestLeanHostingSettings` compares 24 settings cases | Other product settings are valid | The entire environment |
| SL-HOST-03 | `all_indexes` characterizes readiness at the final observation | `TestLeanHostingRuntime` compares 24 probes. `TestProbeRetryAndDrain` checks retry and late drain | Backend health results and cancellation are observed | Real time and progress |
| SL-HOST-04 | `product_only` requires valid transport, product trust and one identity | `TestLeanHostingSettings` compares eight trust cases. `TestProductTrust` uses TLS with two issuers | The TLS stack and parser classify the leaf correctly | Certificate verification |
| SL-HOST-05 | `admitted`, `preserves`, `bounded` and `release` bound slots and bytes for every finite trace | `TestLeanHostingRuntime` compares 162 traces. `TestDirectAndRPCShareAdmission` checks shared access | One pool with constant cost and other usage fixed | Concurrent scheduling and total memory |
| SL-HOST-06 | `stopped` preserves drain and rejects new admissions | `TestProbeRetryAndDrain` checks rejection. `TestHostedServer` covers reopening in the live fixture | The host stops traffic and finishes active calls | Storage recovery and shutdown latency |

The admission comparison enumerates all four step histories of request, finish and drain under two budgets. Each Write reserves 384 MiB. One case has one slot and 768 MiB. The other has nine slots and 384 MiB. Compare occupied slots and reserved bytes at every step. A finish with no active request leaves the state unchanged.

The [external consumer](../scripts/testdata/hosting_test.go) exercises all five RPCs and checks identity, cursor continuity, protected metrics and drain in both Hitch modes. Require the live jobs to pass before treating that evidence as complete. The [module checks](../scripts/check-modules.sh) stage unpublished dependencies locally. The [release workflow](../.github/workflows/release.yml) verifies the Server tag separately in a clean consumer with `GOWORK=off` and no local replacement.

### Maintenance evidence

[Issue #18](https://github.com/anaregdesign/searchlight/issues/18) extends dd7cad3. The [maintenance contract](maintenance.md) applies to the same revision as this record. [CI](../.github/workflows/ci.yml) checks the [Lean model](../formal/Maintenance.lean) and theorem signatures and compares 168 scheduling decisions and ten stage observations against Go. These cases cover both modes, successful and failed passes, repeated and unrelated notifications and exact deadline boundaries.

| ID | Proven | Tested | Assumed | Unverified |
| --- | --- | --- | --- | --- |
| SL-EVT-01 | `budget` bounds checks, mutations and one marker for up to 16 partitions | `TestTransactionalNotification` checks all 16 partitions, an uncertain reply and identical retry. `TestPublicationFailureCannotDowngrade` checks rejection. | Hitch atomically commits accepted obligations | Production retention pressure and throughput |
| SL-EVT-02 | `startup`, `isolated`, `coalesced`, `bounded`, `recovery`, `after_pass` and `guarded` constrain wakeups, deadlines and acknowledgment | `TestLeanMaintenance`, `TestLeanStageDeadline`, `TestExpiryAndReplacement`, `TestNotifyIsolatedReconciliation` and `TestDeliveryCoalescesAndConfirmsOnlySuccess` exercise the worker, including duplicate events and conflicts | Monotonic process time, fair scheduling and eventual storage availability | Unbounded progress and permanent failures |
| SL-EVT-03 | `startup` makes each initial pass due | `TestMaintenanceConfiguration`, `TestCloseJoinsWorker` and `TestHostedServer` cover settings, release order and independent clients on two Keyspaces. Live Direct and Gateway runs read the durable Group position after worker replacement | Operator provisions the same Topic on each Store | Full cluster restore and fleet rollout |

### Assigned maintenance evidence

[Issue #23](https://github.com/anaregdesign/searchlight/issues/23) · [Receiver contract](maintenance.md#assigned-maintenance) · [Model](../formal/Maintenance.lean)

| ID | Proven | Tested | Assumed | Unverified |
| --- | --- | --- | --- | --- |
| SL-RECV-01 | `receiver_count` bounds aggregate slots | `TestReceiverIdle` checks idle operation and disabled notifications | Hitch delivers assignment changes | Transport memory |
| SL-RECV-02 | `coverage` preserves distinct targets and `confirm_exact` requires all passes | `TestLeanReceiver` checks rejection and duplicate targets. `TestBlockedPass` covers active passes. | Hitch fences stale acknowledgments | Unbounded progress |
| SL-RECV-03 | `gap_scope` separates recovery by Namespace and `guarded` bounds stage cleanup | `TestExpiryAndReplacement` and `TestReceiverShutdown` cover recovery and shutdown | The Host joins before release | Crash timing |

The [live Receiver check](../scripts/check-receiver.sh) runs
`TestLiveReceiver` against nine verified Store leaders. It combines one
shared Camp Pool and a standalone replica in the test process. It checks
startup backlog and assignment movement, opens and inspections across
30 idle seconds, a Remote write under mTLS after idle, and eight other
Namespaces settling while one pass is blocked. The reported goroutine
count includes both replicas, the test server, clients and observers.
Resource observations and elapsed time are samples. They imply no
latency bound or limit on transport tasks. The disabled and single
Namespace cases run separately in `TestReceiverIdle` and `TestStandaloneReceiverIdle`.
`TestScopedMarkerPinsRoutingRevision` guards the final Apply against loss
of the revision during index prefixing.

`TestMaintenanceQueuedACKBudget` holds the only Worker after startup and
validates duplicate targets before queue admission. It checks one ACK attempt
at 24 seconds minus one nanosecond and none at equality, after expiry, after
cancellation or on partial failure. `TestMaintenanceRetryFloorAndLostNotification`
checks the hint and retry deadlines. `TestMaintenanceOffsetExpiryScope` checks
that replay expiry schedules only enabled indexes of the affected Namespace.
`TestMaintenanceRegistrationBudget` accepts the exact declared byte budget
and rejects one byte less for one and ten Namespaces.

The same live Receiver script also runs `TestLiveMaintenanceIdleCounts`,
`TestLiveMaintenancePolicy` and `TestLiveMaintenanceMissedEvent` from the
checkout. The idle comparison uses one empty one-partition index per Namespace,
one or ten Namespaces and one or two independent runtime pools. Each pool has
one Worker and 24 MiB. Real Hitch calls finish through a joined test adapter
outside the virtual clock, so passes take zero virtual time. Including startup,
30.001 seconds gives 31 polling passes or two notification-enabled passes per
target. Existing storage histograms count actual maintenance BatchGet and Scan
calls separately from setup, assignment, transport and probes. Assignment
readers are replaced only in this comparison; the separate live Receiver test
checks the real reader. The missed-event case writes eight versions through
another Store, drops every notification and checks compaction at 30 seconds.
The policy case checks missing and wrong-partition Topics, separate grants
and publication rejection through existing APIs. No product API or dependency
version changes are needed. Two runtime pools in one test process do not
establish two-process behavior, real latency, heap bounds or fleet savings.

`TestReleaseRecovery` checks that an unavailable batch result permits a single
individual retry only for the original assignment. It also checks replacement
before and during that retry, permission rejection and persistent failure.
`TestLiveMaintenanceRelease` uses three Stores with one shared shard. After a
subsequent Write reaches durable ACK in each of ten Namespaces, it stops
admission and joins the pool. It releases assignments and checks a new epoch
for every position without changing durable progress.

### Namespace evidence

[Issue #20](https://github.com/anaregdesign/searchlight/issues/20) · [Namespace](specification.md#namespace) · [Lean model](../formal/Namespaces.lean) · [Go comparison](../sdks/go/direct/namespace_differential_test.go)

| ID | Proven | Tested | Assumed | Unverified |
| --- | --- | --- | --- | --- |
| SL-NS-01 | `exact`, `bounded`, `unique` constrain resolved names | `TestLeanNamespaces` checks valid and invalid names, including 52 and 53 bytes | ASCII names and a fixed product prefix | Cross product reservations by the host |
| SL-NS-02 | `unique` separates resolved names only | `TestIntegration`, `TestDirectRemote` and cursor tests cover routing, authentication and stale requests | The application protects its credentials | End user policy |
| SL-NS-03 | `fresh` bounds successful allocation and `isolated` separates distinct four-byte prefixes | `TestNamespaceIsolation`, `TestNamespaceRejectsSiblingScan`, `TestSharedCacheKeepsHeadsAuthoritative` cover sibling histories, range checks and cold and warm reads | Exclusive writes, ordered scans and guarded Apply | Refinement of the complete byte codec |
| SL-NS-04 | `complete` and `retry` model a whole delivery and unchanged offset on failure | `TestLeanNamespaces`, `TestDeliveryCoalescesAndConfirmsOnlySuccess`, `TestExpiryAndReplacement`, `TestHostOwnsPoolShutdown` and the live hosting fixture cover retries and worker replacement. `TestReceiverIdle` exercises 24 Namespaces with one Receiver and one Worker | Hitch enforces the assignment lease and durable Group progress | Liveness with permanent failures |
| SL-NS-05 | `fresh` applies to successful allocations | `TestConcurrentNamespaceInitialization`, `TestNamespaceUnknownCommitAndForeignRecords`, `TestNamespaceIsolation` and live rebuilds check retries, tombstones and restart | Operators fence writers and maintenance during rebuild | Distributed recovery under arbitrary faults |
| SL-NS-06 | The model covers the properties above | After `lake build` in formal, run `scripts/check-namespaces.sh` for 40 traces and `scripts/check-hitch.sh` for Direct and Gateway. Use [benchmarks](benchmarks.md) for latency and throughput | Fixed resource limits and reproducible inputs | A universal latency threshold and a proof of Go implementation correctness |

## Product evidence

[Issue #25](https://github.com/anaregdesign/searchlight/issues/25) covers HP-01 through HP-04. The ServiceOperations proofs check method parity, drain and check admission. `TestPrivateProbes` compares 60 responses with the model. Go tests exercise overlapping checks, deadlines and recovery. The network policy and the accuracy of process observations are deployment assumptions.

[Issue #4](https://github.com/anaregdesign/searchlight/issues/4) · [Implementation #2](https://github.com/anaregdesign/searchlight/issues/2) · [Issue #1](https://github.com/anaregdesign/searchlight/issues/1) · [Service](specification.md) · [Storage](storage.md) · [Operations](operations.md) · [Glossary](glossary.md)

This record starts from [cba435f](https://github.com/anaregdesign/searchlight/commit/cba435f3dc3a12a25a2bfcbcbd43cb2b6283eca2). Run the checks against the model in the same checkout as these documents. Each row below is an acceptance criterion for the service. Entries in the evidence section specify the smaller subset already checked.

## Evidence

See the [environment contract](environment.md) for CFG-01 through CFG-07. Run `scripts/check-environment.sh` after the Lean build to check the ten additional claims and compare the Go loader with the model.

**Proven** in [Lean 4.36.0](../formal/Searchlight.lean) with the [signature and dependency audit](../formal/Verify.lean).

| Requirement | Theorem | Scope and assumptions |
| --- | --- | --- |
| SL-02, SL-10 | `Searchlight.Projection.selectedLookup`, `requestedOrder` | For every field name, projection returns the original value exactly when requested and present. The returned names follow request order, omitting absent fields and keeping empty strings |
| SL-10, SL-16 | `Searchlight.Projection.snapshotResult`, `replacement` | For one hit, projection succeeds exactly when the supplied live document has the hit version. If a requested value changes, an independent Get of the new version would give a different result. The new version fails the old hit's version check |
| SL-16 | `Searchlight.ReadGroup.admission`, `readPoint` | Only calls registered before the group cut share the read. Later calls remain pending for a fresh group. The shared read point is inside each successful call and follows every publication completed before that call starts |
| SL-06 | `Searchlight.Boundary.consonantJoin`, `pictographSpec`, `regionalPairing` | On the model alphabet, GB9c requires a consonant and intervening linker, GB11 recognizes a pictograph with extensions and a joiner, and GB12–13 join precisely after an odd run of regional indicators |
| SL-06 | `Searchlight.Boundary.joinMark`, `ignoreMarks`, `punctuation` | On the word alphabet, ignored marks attach and preserve adjacent decisions. Both sides of the modeled punctuation join exactly when the outer classes agree |
| SL-14 | `Searchlight.frequency` | For one term and document ID, the initial membership bit plus the sum of signed deltas equals the final bit for every finite Boolean history, including an empty history |
| SL-14 | `Searchlight.membership` | Folding the emitted full postings and removals in publication order yields that same final membership |
| SL-11, SL-15 | `Searchlight.stagingBudget` | For at most 48 blocks, two operations per block and two for the stage fit within 98 and hence 128 |
| SL-12, SL-15 | `Searchlight.publicationBudget` | For at most 16 observed partitions with changed partitions a subset, the publication count fits within 64 and hence 128 |

```sh
cd formal
lake build
lake env leanchecker Searchlight
lake env lean -DwarningAsError=true Verify.lean
```

The build, kernel replay and audit passed for 16 named theorems. The audit checked the dependencies of all declarations, including 122 theorem declarations, allowing only `propext`, `Classical.choice` and `Quot.sound`. 14 isolated mutations broke proofs. These include returning unrelated fields, dropping empty strings, accepting a newer document version, accepting a late caller and starting BatchGet before the group cut. The audit also rejected replacing a required theorem with a definition and adding an unused axiom.

**Tested** with Go 1.26.11 and the following independent calculations. Recalculation of the four scores in SL-09 with 80-digit decimal logarithms and rational weights gave the listed integers. For example the first two weights are `88/73` and `1`. The row-size arithmetic in SL-11 follows the linked source layouts. [TestIntegration](../sdks/go/integration_test.go) also checks these exact scores through the SDK.

| Requirements | Implementation checks at this revision |
| --- | --- |
| SL-01–SL-05, SL-10 | [TestIntegration](../sdks/go/integration_test.go) runs against disposable three-Store deployments in Hitch Direct and Gateway modes. Two Servers exercise version conflicts, grants, cursor binding, search visibility and restart. [Cursor tests](../sdks/go/direct/internal/api/cursor_test.go) verify tampering and ambiguous results |
| SL-02, SL-03, SL-10 | The SDK suite checks projection order and invalid field lists. [Cursor tests](../sdks/go/direct/internal/api/cursor_test.go) reject a removed or reordered projection. The [page size test](../sdks/go/direct/internal/api/projection_test.go) checks that 64 hits with 48 KiB of text and 16 names of 63 bytes each, plus a 4 KiB cursor, fit in a 4 MiB Protobuf response |
| SL-06–SL-09 | [Unicode tests](../sdks/go/direct/internal/index/normalize_test.go) check 20,034 normalization vectors, 766 grapheme vectors and 1,944 word vectors. [Matching](../sdks/go/direct/internal/index/match_test.go) and [ranking](../sdks/go/direct/internal/index/rank_test.go) include positional counterexamples, rounding and large intermediates |
| SL-11–SL-18 | [Storage tests](../sdks/go/direct/internal/store/store_test.go) and [fault injection](../sdks/go/direct/internal/store/fault_test.go) exercise packed reads, merge, contention, interrupted writes, reclamation and reopen through a simulated Keyspace. The live suite also writes a 1,000-term document and tests cross-shard publication |
| SL-16 | [Group tests](../sdks/go/direct/internal/store/search_heads_test.go) delay a reply across a publication, force late callers into the next read and cancel both waiting and issuing callers |
| SL-19–SL-22 | [Compose and kind](../deploy/README.md) cover fresh initialization, Store unavailability, Gateway isolation and reinstall with retained volumes. Release jobs verify the actual published artifacts separately |

The [Node.js integration test](../sdks/node/test/integration.mjs) reads the Go client's projected result on a second Server and checks all five methods, including a write above the exact integer range of JavaScript numbers. Run `npm ci && npm run build` in `sdks/node`, then `SEARCHLIGHT_TEST_NODE=1 scripts/check-hitch.sh direct` from the root.

### Searchlight Go SDK

The [shared contract](../sdks/go/contract.md) extends SL-19. Its Lean claims assume a single writer and an unused identifier. They cover status translation and submission count in the model. The following checks exercise the implementation.

| Requirement | Evidence |
| --- | --- |
| GO-01, GO-06 | [Standalone modules](../scripts/check-modules.sh) check dependency isolation and the workspace. The [release workflow](../.github/workflows/release.yml) checks each published tag from a clean consumer. |
| GO-02, GO-03 | [TestDirectRejectionAndUnknownOutcome and TestDirectAndRPCShareAdmission](../sdks/go/direct/internal/api/local_test.go) check grant, epoch and size rejection, cancellation, a lost reply after one submission, shared resource limits and separation of probes. |
| GO-04 | [Command tests](../server/internal/app/run_test.go) and the [live fixture](../scripts/check-hitch.sh) exercise shutdown, maintenance, restart and rebuild. |
| GO-05 | [TestDirectRemote](../sdks/go/direct/integration_test.go) runs the twelve steps from [ClientParity](../formal/ClientParity.lean) with both clients on three Stores, once through Hitch Direct and once through Gateway. It also compares analysis, projection and cursors after restart. |

These finite tests do not prove the Go implementation or arbitrary concurrent recovery. Use `scripts/check-client-parity.sh sdks/go/direct` after building Lean to check the audit and expected results.

Run `go test -race -count=1 ./pb/... ./sdks/go/... ./sdks/go/direct/... ./server/...` and `scripts/check-differential.sh` from the root. The [Lean trace generator](../formal/Differential.lean) enumerates all 625 length-four histories over five possible changes to one ID. [TestLeanHistory](../sdks/go/direct/internal/store/differential_test.go) drives production Write, Get, Search and merge against a simulated Keyspace. It compares 2,500 transitions with Lean membership and document frequencies. Replay and conflicting versions bring the total to 9,375 Write attempts. The 1,250 merges, score and version checks are additional regression assertions. Missing, reordered or duplicated rows fail the comparison.

[Boundary traces](../formal/UnicodeDifferential.lean) enumerate every string of lengths one through four on seven grapheme classes and eight word classes, plus 80 longer cases. [TestLeanBoundaries](../sdks/go/direct/internal/index/boundary_differential_test.go) independently enumerates the inputs and compares every scalar offset with the Go iterators on the raw strings. It checks 2,848 grapheme cases and 4,712 word cases. These are distinct from the official Unicode vectors. The model assumes the class assignments of the chosen representatives. It omits rules outside those alphabets.

[Projection traces](../formal/ProjectionDifferential.lean) cover two matching IDs in separate partitions. Each has one field containing `go`. The other field is absent, explicitly empty or contains original Unicode text. Nine initial states, nine replacement states and all four choices of `body` and `title` give 324 cases. [TestLeanProjection](../sdks/go/direct/internal/store/projection_differential_test.go) replaces both documents after Search reads the heads and before it reads the blocks. That Search must return the old versions and fields. The next Search must return the new versions and fields. The test compares 648 pages and 1,296 hits with Lean and checks scores and order against Search without projection. A separate case uses a valid version 1 posting with a valid version 2 document. Search with projection must reject the page without partial results.

[The cache test](../sdks/go/direct/internal/store/cache_test.go) writes five batches containing the same 32 documents and 32 terms, then searches all terms. Five grouped block calls fetch 165 blocks in the simulated Keyspace. A second Search fetches no blocks. Both searches read the current heads. These are logical call counts. [Recovery tests](../sdks/go/direct/rebuild_test.go) include partial copies and unsafe destinations. The Compose suite also reopens a copy with a changed partition count and queries [Prometheus](metrics.md) over a real scrape.

`formal/check-negative.sh` exercises the 16 deliberate proof and audit defects. `python3 formal/check-contracts.py --test` checks the requirement matrix and shared glossary, including negative examples. Use `--inventory` to review occurrences. The reviewed vocabulary lists general prose, identifier components and fixed literals, including example inputs. Register new contract terms with their own definitions and locations before updating the list.

Two additional finite checks used temporary independent calculations.

- **SL-06–SL-08.** Twenty inputs matched the expected query terms using Unicode 17.0.0 Scripts, ScriptExtensions, CaseFolding, Python `unicodedata2` 17.0.0 and `regex` 2026.12.10 for breaks. Use the 12 individual inputs in the SL-07 table, plus composed `Café`, `STRASSE`, `cafe`, `GO`, `東京 京駅`, `東京駅, GO`, `go go` and the 31-accent sequence below. The pinned vector checks above cover the standard data files. Language-specific relevance still needs evaluation.
- **SL-14, SL-17.** For one term and one ID, enumerate all histories of length 2 through 7 over absent, one occurrence and two occurrences, starting absent. For each contiguous slice of at least two changes, keep its last emitted entry and sum its signed changes. Drop a removal only when the slice begins at the first change. In all 59,868 cases the resolved frequency equaled the final occurrence count and the delta sum equaled its presence bit. This check does not cover positions or competing writes.

**Assumed** for SL-01–SL-05 and SL-11–SL-20 are trusted service identities, one exclusive Keyspace per Namespace, correct source versions, fresh epochs, intact immutable references and the public Hitch v0.19.0 read and commit contracts. Check the selected [SDK implementation](https://github.com/anaregdesign/hitch/blob/v0.19.0/sdk/internal/kv/read.go#L33-L89) when changing pins. Safe progress needs a reachable quorum, fair scheduling, bounded contention and time and disk capacity for a merge. Safety must survive a worker stopping between any two calls.

The projection model assumes validated field names and the correct document ID at a supplied read point. A missing or deleted document is absent. The proof excludes the selection of heads and retirement. The Go comparison checks field maps. The SDK suite checks field order on the wire. Search without projection does not need document reads.

The read group model uses logical event order for one index. A Search starts before or at registration. The group cut is strictly before a fresh Hitch BatchGet. Its read point is between request and reply. Each caller using that reply returns at or after the reply. For example, a read at 4 cannot serve a Search that starts at 6 after a publication at 5, even if the reply is still pending. The proof assumes the Hitch read contract and excludes Go scheduling and cancellation.

**Unverified** are physical power-loss recovery, long-duration operation, source-specific synchronization, multi-host capacity and relevance on customer corpora. The Boolean history model assumes the right old and new states in publication order. It has no text, encoded bytes, concurrency, disk, networking or service implementation. It cannot prove the analyzer, numeric ranking, multi-ID statistics, stage protocol or recovery. No cumulative verification level or production capacity is claimed.

## Acceptance matrix

Read a semantically valid input as having the right identity, grants, epoch and sufficient capacity unless the row changes them. Each observation applies through any Server. Preserve identifiers when moving a case into tests.

| ID | Success or boundary | Rejection or counterexample |
| --- | --- | --- |
| SL-01 | Write and search with just Searchlight and Hitch. With a connector, withhold a hit stale at the source | No direct reads from Flashlight storage. Whistle redelivery of version 8 cannot undo delete 9 |
| SL-02 | Same ID in two indexes, different contents. Search reports each independently | A reader cannot Write. Reject a stale epoch before touching a new history |
| SL-03 | Accept 32 distinct changes and exactly 8,192 units in a valid put | Reject 33 changes, 8,193 units, duplicate IDs, invalid UTF-8 and a 257-byte term without changing any document |
| SL-04 | Put version 3 twice, delete 4 twice, then recreate at 5. Count one live document | Equal version with a different field name conflicts. Batch containing a stale member changes no other member |
| SL-05 | Lose a publication reply, retry identical content through a second Server, observe one effect | An early miss does not prove rollback. After supersession do not certify the first request from current state |
| SL-06 | Run the multilingual examples, Unicode normalization and break test files for 17.0.0. Preserve 31 combining acute accents after `q` | No inserted U+034F. No language-specific folding of `I` to `ı` |
| SL-07 | `京` finds `東京駅`. `京駅` selects only its bigram. Repetition produces one posting with all positions | `東京駅` fails on `東京 京駅`. A zero-unit query fails even in an empty index |
| SL-08 | `go go` as a phrase requires two consecutive occurrences. ANY accepts one satisfied atom | A title and body cannot form a phrase. Matching just one pair of a longer atom does not satisfy ANY |
| SL-09 | Reproduce all three rows of the worked search with one and several partitions. Empty or all-zero lengths return no hits | With `N = df = 1,000,000,000` the rounded weight `I` is zero. Keep matching IDs. A zero denominator must never be evaluated |
| SL-10 | Equal scores for `A` and `a`, size 1, merge between pages. Return `A` then `a` once each. Return requested fields in order, keeping empty values and omitting absent fields | Reject a changed query, principal or projection. A state-changing Write invalidates continuation. An identical replay preserves it. Test 4 KiB of text including trailing spaces |
| SL-11 | Group 48 maximum blocks under the encoded cap. Follow an empty Scan page with a token | Do not put 64 maximum blocks plus framing in a 4 MiB reply. A failed page never means end of range |
| SL-12 | Initialize 16 partitions and repeat with identical configuration. Split a shard inside a partition | Reject duplicate registrations, foreign data and an exhausted counter. No new publication order from allocation order |
| SL-13 | Locate a rare term using directories beside a list spanning three blocks. Round-trip original fields | Reject a repeated range, truncated block, digest mismatch or missing required child. Do not scan unrelated documents |
| SL-14 | Replace `go` by `go home`, then delete. Check length, version, frequency and positions against fresh analysis | A zero frequency change must not discard the replacement. A stale posting must not reappear |
| SL-15 | Stage a 1,000-term document. Pause before publication. Observers see the complete old state, then the complete new state | Two writers observe the same head. Only one guarded transition wins. A lost allocation reply gives no right to write the competing stage |
| SL-16 | Compare global results to an exhaustive scan of the same logical documents during partition changes. Fields and scores must use the same read point | Reject a document version different from its hit. Interleave old and new heads or lose an immutable block. Restart safely or fail the request without partial hits |
| SL-17 | Merge non-prefix runs containing a delete. Revoke an abandoned stage. Interrupt and resume reclamation | Dropping a removal over an older run must fail comparison. Late block insertion after retirement must fail its guard |
| SL-18 | Restore in isolation and reconcile source changes, including a deleted ID. Reopen under a fresh epoch | A source delete pending before the backup cut must be reconciled. Refuse incomplete recovery, stale clients and incompatible analyzers |
| SL-19 | Hitch Direct and Gateway return identical results with separate grants and no local persistent volume | Unknown identities, invalid startup configuration and a Gateway deployment requiring Store access fail checks |
| SL-20 | During a Hitch outage liveness stays 204 and readiness becomes 503. After drain all reservations are released | Saturate Search and verify bounded rejection, continued maintenance and no sensitive log fields |
| SL-21 | Run a clean build, bindings comparison, proof audit, differential and integration checks at one commit | An obsolete binding, a hidden assumption or a missing trace fails the relevant job |
| SL-22 | Install each exact module tag and test the published image by digest on a fresh fixture | Stop on wrong commit, missing architecture, incompatible format or failed integration test |

## Planned verification by risk

1. **Level 0** covers the complete matrix with ordinary Go tests, SDK examples and deployment smoke tests.
2. **Level 1** adds exact byte, count, position, arithmetic, comparator and status boundaries. Check integer rounding against a high-precision oracle with tie cases and worst-case products. Compare the analyzer against pinned [normalization](https://www.unicode.org/Public/17.0.0/ucd/NormalizationTest.txt), [grapheme](https://www.unicode.org/Public/17.0.0/ucd/auxiliary/GraphemeBreakTest.txt) and [word](https://www.unicode.org/Public/17.0.0/ucd/auxiliary/WordBreakTest.txt) data before testing the mixed-script rules.
3. **Level 2** adds a reachable initial state and transitions for writes, retries, stage progress, publication, merge and retirement. Prove that visible roots are sealed, versions never regress, a rejection preserves the logical map, and a merge preserves hits, positions and global statistics. Exhibit transitions that succeed as well as ones that fail.
4. **Level 3** adds differential traces for SL-02–SL-18. Use an independent map of latest states, enumerate live documents and score them directly. Compare exact ordered hits, versions, errors, cursors and statistics against the Go implementation. Mutate tie order, drop removals and use local frequency deliberately. Require every mutation to be detected.
5. **Level 4** adds real concurrency, partitions and recovery for SL-04–SL-05 and SL-11–SL-20. Run both SDK modes on three Stores. Interrupt before and after each Apply, race retirement and publication, split a shard, lose a reply, restart a Server and restore a backup. Check for the same complete read point or an explicit error. Finite traces do not prove eventual progress.

For storage qualification, compare packed blocks with one-record-per-posting fixtures using identical documents, term frequencies, query mix, write batch sizes and Store settings. Include cold and warm reads, high-frequency single characters, rare terms, long text, replacement and deletion churn. Vary partition count and block target separately. Report documents, distinct terms, postings, logical and encoded bytes, SDK calls, 1PC and 2PC counts, latency percentiles, peak memory, disk amplification and merge backlog. Recheck results against the oracle before accepting performance numbers. Set production limits from measurements on the intended topology.
