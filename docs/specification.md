# Searchlight service contract

## Scope

Searchlight indexes versioned copies of text. The application owns the source documents, selects visible fields and checks user access.

[Issue #14](https://github.com/anaregdesign/searchlight/issues/14) tracks the authentication change and documentation checks. The [Namespace target](#namespace-target) describes a future change to SL-02 and storage. Use the existing contract for deployed releases.

## Common glossary

The [Go SDK glossary](../sdks/go/contract.md#glossary) defines Client,
Direct, Remote and trusted host. The [environment](environment.md) defines
the product prefix and setting scope. [Authentication](authentication.md#glossary)
defines the application identity and grant. [Prometheus](prometheus.md)
defines handler and admission measurements. The [index and query glossary](glossary.md) covers product terms.

## Requirements

| IDs | Contract | Responsibility |
| --- | --- | --- |
| GO-01 to GO-06 | [Go SDK](../sdks/go/contract.md) | Bind the caller and execution route. Share behavior across Direct and Remote. |
| CFG-01 to CFG-07 | [Environment](environment.md) | Load and validate the command settings before startup. |
| AUTH-01 to AUTH-03 | [Authentication](authentication.md) | Bind one verified URI SAN to exact grants. Leave user authorization to the application. |
| MET-01 to MET-04 | [Prometheus](prometheus.md) | Prefix product metrics and separate RPC observations from admission. |
| OPS-01 to OPS-02 | [Health probes](prometheus.md#health-probes) | Check liveness and readiness independently after access checks. |
| DOC-01 to DOC-03 | [Verification](verification.md) | Keep the contract, checks and README navigable in the same order across products. |

[SL-HOST-01 through SL-HOST-06](hosting.md) extend SL-19 for trusted hosts sharing one listener. Both hosting paths keep the same index operations and grants.

## Accepted and rejected examples

- **Accepted** — A writer updates an index covered by its grant. A reader queries that index.
- **Rejected** — A reader cannot write. A metrics grant alone cannot query an index.

See the [identity examples](authentication.md#accepted-and-rejected-examples)
for missing credentials and ambiguous names.

## Verification

The [verification record](verification.md) maps the requirements to Lean
claims, executable tests, assumptions and remaining limits.

## Migration

Direct SDK and Server v0.5.0 apply the same URI checks to index and
metrics grants. Replace invalid grants and reissue ambiguous certificates.
A missing scrape identity can produce 401. Probes on the Server still
accept HTTPS without a client certificate. The maintenance listener requires
a verified client certificate. Existing Remote SDKs keep their APIs.
See the [runbook](runbook.md) and [scrape setup](metrics.md).

See [configuration](configuration.md) for the generated settings reference
and [Prometheus](prometheus.md) for dashboard changes.

## Product contract

An authorized application writes a versioned copy of text. Once that write succeeds, a fresh search through any Server sees the change or a later one. A result contains ranked document IDs, versions and any requested fields. The application can check them against the source before displaying content.

[Issue #10](https://github.com/anaregdesign/searchlight/issues/10) defines the [environment contract](environment.md) and [command settings](configuration.md).

[Issue #1](https://github.com/anaregdesign/searchlight/issues/1) defines the initial scope. [Issue #4](https://github.com/anaregdesign/searchlight/issues/4) adds projection and changes the read and write paths from `v0.0.0`. [Storage](storage.md) and [Operations](operations.md) continue the requirements. [Glossary](glossary.md) defines the shared vocabulary. [Verification](verification.md) separates planned checks from evidence.

## SL-01 · Who owns each decision

| Owner | Responsible for | Boundary |
| --- | --- | --- |
| Application or its connector | Select visible fields, supply document IDs and versions, propagate deletes, reconcile gaps and authorize users | Owns freshness between systems and the final access check |
| [Flashlight](https://github.com/anaregdesign/flashlight/blob/ed94002f3acbd85a9c5c5f902ac59a52d48cbe28/docs/database-design.md) | Optional authoritative documents, transactions, structured queries and change feed | No dependency on Searchlight to commit. No sharing of Keyspaces, internal indexes or transaction state |
| Searchlight | Searchable copies, analyzer, inverted index, ranking, access to an entire index, publication, merge and rebuild | No authoritative business records, identity service, general message delivery or cross-service transaction |
| [Whistle](https://github.com/anaregdesign/whistle/blob/64196fcb68df8bd37a732da5efbbc48d1e48c8e7/README.md) | Optional delivery, retries and dead letters for integration work | A delivery acknowledgement alone says nothing about search visibility |
| [Flint](https://github.com/anaregdesign/flint/blob/123c7659a7c0d1a9cf0218d53d7315f406e97bd9/README.md) | Optional OpenID Connect sign-in for the application | An end-user identity confers no Searchlight access by itself |
| [Hitch](https://github.com/anaregdesign/hitch/blob/v0.19.0/docs/adopting.md) | Keyspaces, ordered reads, guarded atomic writes, replication, shard placement and cluster backup | Has no knowledge of terms, statistics or document versions |
| [Tarp](https://github.com/anaregdesign/tarp/blob/v0.26.1/docs/format.md) | Local DATA records, B+tree, physical compaction and file recovery inside each Store | Searchlight never opens these files, imports Tarp or schedules a physical sort |

The direct path is application → Searchlight → Hitch SDK → Stores. No other service participates. In an optional integration, a source transaction can record pending work alongside a change. A connector reads committed work, calls Write and acknowledges the work only after confirmed success or verified supersession. It reconciles ambiguous results under SL-05. It must repair gaps from the source. A delivery attempt number or a timestamp that can repeat after recreation is unsafe as a version.

**Example.** Flashlight deletes article `a` at application version 9 while Searchlight still returns version 8. The application withholds the hit when the source is missing, newer or inaccessible. After Write accepts the delete, Searchlight excludes `a` and its statistics. A delayed version 8 cannot restore it. Keep audiences with different visibility in separate indexes if even IDs, ranks or counts are sensitive. Filtering hits after ranking cannot provide isolated statistics or a complete authorized top page.

## SL-02 · Routing and isolation

An operator registers each index name against a distinct, exclusively owned Keyspace. Issue a fresh, never-reused epoch for each initialization. Names match `^[a-z][a-z0-9_-]{0,62}$`. No implicit index, wildcard grant or cross-index query exists. An authorized **reader** can read all text and hits in the index. A **writer** can write and inspect versions through the same Get operation and therefore needs permission to read the text too. An **operator** initializes and maintains data through separate tooling. Grants are explicit per index and role.

The public interface uses unary ConnectRPC with binary Protobuf in `searchlight.v1`. Every request contains `index`. DescribeIndex returns the 16-byte epoch, sorted field names, analyzer identifier and limits. All other requests must include that epoch. The Server checks identity and grants before revealing index existence. Reject an ungranted request with `PERMISSION_DENIED`, a granted but unregistered name with `NOT_FOUND` and a different epoch with `FAILED_PRECONDITION`. Never redirect an old request to a new history.

| RPC | Input beyond routing | Successful result |
| --- | --- | --- |
| `DescribeIndex` | None | Current contract for that index |
| `Write` | Ordered list of changes | Empty acknowledgement for the whole batch |
| `Get` | Document ID | Latest version and either original named text or a tombstone. An unseen ID returns `NOT_FOUND` |
| `Analyze` | Query text | Ordered atoms with unit widths and ordered query terms including repeats, before scoring |
| `Search` | Query text, mode, optional page size, cursor and `return_fields` | Ordered hits `(document ID, version, score_nanos)`, requested fields and an optional next cursor. No total count |

A reader can call all operations except Write. A writer also has reader access. Operator status alone grants no public RPCs. A failed authentication ends the connection or returns `UNAUTHENTICATED`. Access to Hitch is restricted separately.

## SL-03 · Input and bounds

Ranges include both endpoints. KiB and MiB are powers of 1024. Measure text in UTF-8 bytes before analysis unless stated otherwise. Treat invalid UTF-8, missing required values, unknown fields in the application schema, repeated names or IDs, invalid variants and out-of-range scalar controls as `INVALID_ARGUMENT`. Enforce uniqueness before constructing maps. Oversize byte strings, lists, analyzed output or encoded messages return `RESOURCE_EXHAUSTED`. Never truncate.

| Object | Contract |
| --- | --- |
| Index schema | 1–16 distinct field names matching the index name grammar, in unsigned byte order |
| Document ID | 1–128 ASCII bytes matching `^[A-Za-z0-9._~-]+$`. No folding or rewriting |
| Change | Document ID, version in 1…2⁶⁴−1, and exactly one of put or delete |
| Put | 1–16 distinct declared fields, at most 48 KiB of original text in total and 8,192 units in total. Omitted fields disappear. Empty strings and zero-unit documents are valid |
| Delete | No fields. Retains the version even for an unseen ID |
| Write | 1–32 changes to distinct IDs. Each request and response for every RPC fits 4 MiB encoded before framing |
| Analyze and Search | At most 4 KiB of query text and 64 units before deduplication. Zero units give `INVALID_ARGUMENT` |
| Term | At most 256 UTF-8 bytes after normalization, excluding the kind. Check all emitted terms, including adjacent pairs |
| Page | Omitted size means 20. Explicit sizes are 1–100, or 1–64 with projection. Cursor at most 4 KiB |

A projection requests up to 16 distinct registered names in caller order. Reject an unknown or repeated name or an invalid page size with `INVALID_ARGUMENT`. More than 16 names gives `RESOURCE_EXHAUSTED`. An empty list returns metadata only. DescribeIndex advertises both page limits. At most 64 projected hits, each with 48 KiB text, 16 names of up to 63 bytes, ID, version, score and Protobuf overhead, plus a cursor fit in 4 MiB.

## SL-04 · Replacement and deletion

Start with no versions. Compare each incoming version with the highest retained version for its document ID at the same read point. Compare the sorted sequences of (field name, original UTF-8 bytes) element by element, including field presence and boundaries. A change in case can be a different put even when analysis agrees.

| Input | Decision |
| --- | --- |
| Unseen ID or greater version | Install the entire new state, removing prior contributions |
| Equal version and identical operation and content | Accept without changing state |
| Equal version with different content or operation | Reject with `ALREADY_EXISTS` |
| Lower version, including a put before a newer tombstone | Reject with `FAILED_PRECONDITION` |

Validate syntax and size before state comparisons. For several version failures report the first in input order. Reject the **whole** batch on any failure. Validate all affected heads, including unchanged members, at publication. A wholly identical batch succeeds at its read point. Competing writers re-evaluate after a confirmed conflict or return `ABORTED`. No change is visible while building. An accepted update never requires an asynchronous refresh.

## SL-05 · Failures and retries

An unavailable dependency gives `UNAVAILABLE`. An expired deadline gives `DEADLINE_EXCEEDED`. Cancellation gives `CANCELLED`. A lost reply or interruption after submission can leave an unknown outcome even if no error detail arrives. Attach `CommitOutcomeUnknown` when the Server knows publication is uncertain. Never turn uncertainty into a definite rejection.

Keep the exact batch and epoch. Get can confirm that an intended state is present or superseded. A miss or an older version proves no failure while a publication can still settle. Retry the **same logical Write** through fresh validation with the same versions. Never replay a raw Hitch Apply blindly. An identical retry has no additional effect. A newer version can cause a retry to fail even if the original succeeded. Inspect every member before acknowledging upstream work. Repair any remaining gap using an authoritative source change. This API reports desired state and does not certify historical execution of a particular request.

## SL-06 · Multilingual analysis

The fixed analyzer `mixed-1` handles mixed text without a language hint. Indexing, Analyze, Search, merge validation and rebuild use identical tables and rules.

1. Use Unicode 17.0.0. Apply [NFKC](https://www.unicode.org/reports/tr15/tr15-57.html), full default [case folding](https://www.unicode.org/Public/17.0.0/ucd/CaseFolding.txt) (C and F mappings, no Turkic override), then NFKC again to each whole field or query. No stream-safe insertion of U+034F. Preserve the original field bytes for Get. No accent stripping, stemming, dictionary, stop list, transliteration or language detection.
2. Form [default extended grapheme clusters](https://www.unicode.org/reports/tr29/tr29-47.html). For each cluster find its first code point in Unicode General_Category Letter or Number. The segmentation set contains Han, Hiragana, Katakana, Hangul, Thai, Lao, Khmer and Myanmar. Mark the cluster if that code point exists and either its Script belongs to the set or its nonempty [Script_Extensions](https://www.unicode.org/Public/17.0.0/ucd/ScriptExtensions.txt) lies wholly within the set. Use the Unicode default of Script for unlisted code points.
3. Within a maximal consecutive marked sequence, retain one unit per cluster. Within each maximal unmarked span apply the same [UAX #29 default word boundaries](https://www.unicode.org/reports/tr29/tr29-47.html) independently, without locale tailoring. Retain each resulting span containing a Letter or Number as one word unit. Discard other spans. This preserves marks within a word. Punctuation can end a marked sequence and never creates a unit on its own.
4. Assign consecutive positions separately per field, starting at zero. No position gap for discarded spans. Never concatenate fields. The length of a document is its number of units across fields.

Implement both boundary detectors in Searchlight from the [Unicode 17.0.0 data files](https://www.unicode.org/Public/17.0.0/ucd/). Use the [pinned input digests](../sdks/go/direct/internal/index/generate_unicode.py). Neither client libraries nor host character tables decide the boundaries. Scan left to right, returning contiguous original byte ranges of the normalized span. At an internal boundary the first applicable UAX #29 rule wins. Track Indic consonants and linkers, pictographs before a joiner and regional indicator parity for graphemes. For words, apply newline, joiner and space rules before ignoring marks. Examine the next significant class across intervening marks only for punctuation. Reset all context between spans. See [verification](verification.md) for the abstract classes covered by Lean.

## SL-07 · Terms and positions

Each retained word yields one word term (`W`). A marked sequence yields one unigram (`U`) at each position and one bigram (`B`) at the start of each adjacent pair. Store the concatenated UTF-8 bytes of the pair. Keep the kind in the key. Do not form a pair across a sequence boundary. Store a single posting per distinct term and document ID, with all its field numbers and positions.

A query atom is one retained word or one maximal marked sequence. A word needs its word term. A one-unit marked atom needs its unigram. A longer marked atom needs **only its ordered bigrams**, at successive positions in one field. This both supports a one-character search inside a longer string and prevents double counting its unigrams. The two units of a bigram overlap the next pair by one unit.

| Input | Query terms in order | Consequence |
| --- | --- | --- |
| `Ｇｏ東京駅` | `W/go`, then `B/東京 B/京駅` | Two atoms. The second has width 3 |
| `京` | `U/京` | Matches inside `東京駅` |
| `中文`, `서울역`, `ไทย` | `B/中文` · `B/서울 B/울역` · `B/ไท B/ทย` | Adjacent clusters, independent examples |
| `コーヒー` | `B/コー B/ーヒ B/ヒー` | Prolonged sound mark stays in the sequence |
| `пʼять` | `W/пʼять` | U+02BC also appears in other scripts. It does not split the Ukrainian word |
| `Straße`, `Cafe` + U+0301 | `W/strasse` · `W/café` | Matches `STRASSE` and `Café` respectively. Plain `cafe` differs |
| `Привет العربية नमस्ते` | `W/привет W/العربية W/नमस्ते` | No translation or linguistic expansion |
| `İ I ı` | `W/i̇ W/i W/ı` | Default folding preserves the combining dot on the first result |
| `👩‍🚀 !!!` | Empty | Valid field, rejected query |

## SL-08 · Matching

Treat text literally. Quotes and minus signs do not introduce operators. Omitted mode means `ALL`. Reject other unrecognized modes. A missing term makes its atom fail.

- `ALL` requires every atom somewhere in the document, possibly in different fields. Duplicate atoms may reuse an occurrence.
- `ANY` requires at least one **complete** atom.
- `PHRASE` requires all atoms in order in one field. The next start equals the previous start plus its width in units, including for repeated atoms.

For example, `東京 京駅` contains both pairs but fails the single atom `東京駅`. A title `東京駅` and body `go` satisfy `ALL` for `東京駅 go` but fail `PHRASE`. The same query in `東京駅, GO` succeeds under `PHRASE`. A single `go` matches `go go` under `ALL` and fails under `PHRASE`.

## SL-09 · Exact BM25 ranking

Use one read point across the entire index. Fields have equal weight. Pool occurrences across them for scoring. Let `N` be the live document count including zero-unit documents, `dl` a document's length and `S` the sum of live lengths. For term `t`, `df` counts live documents containing it and `tf` counts occurrences in the candidate. Both precede query filtering. Missing terms contribute zero. When `N = 0` or `S = 0`, return no hits without dividing.

For each match take the union of the distinct query terms of its **satisfied atoms**. Repeated query terms contribute once. Count all document occurrences of each such term. In `ANY`, a partial match of another atom adds no new terms. The parameters and positive logarithmic weight follow the [BM25Similarity convention](https://lucene.apache.org/core/9_12_1/core/org/apache/lucene/search/similarities/BM25Similarity.html). Searchlight fixes its own length, rounding and score scale.

```text
k1 = 1.2     b = 0.75     avgdl = S / N
idf = ln(1 + (N - df + 0.5) / (df + 0.5))
weight = tf * (k1 + 1) / (tf + k1 * (1 - b + b * dl / avgdl))

I = roundEven(1_000_000_000 * ln((2*N + 2) / (2*df + 1)))
contribution = roundEven(I * 22 * tf * S / (10 * tf * S + 3 * S + 9 * dl * N))
score_nanos = sum(contribution)
```

The last three lines define the wire result. Round to nearest integer, ties to even, at exactly the two indicated points. Resolve the natural logarithm to unambiguous rounding, increasing precision when necessary. Use exact integer intermediates after rounding `I`. Given `N < 2^36`, `S < 2^49`, `tf ≤ 8192` and `I < 2^35`, unsigned 128-bit arithmetic suffices. A 64-bit product can overflow. No floating tolerance in ordering. The score is unsigned 64-bit. With fewer than 2³⁶ live IDs, at most 64 query terms and weight below 2.2, the sum fits. Even if every contribution rounds to zero, return the match. Reject impossible statistics as `DATA_LOSS`. Use no partition-local ranking weights.

### Worked search for `GO`

Put `a = 猫 go go`, `b = go 赤`, `c = 犬` at version 1. Then replace `a` with `猫` at version 2 and delete `c` at version 2. The first row has `avgdl = 2` and `I = 470003629`. The shorter document's score changes even when its own text stays fixed.

| After | N | S | df for `W/go` | Hits in order, with score_nanos |
| --- | ---: | ---: | ---: | --- |
| Initial puts | 3 | 6 | 2 | `a 566579717`, `b 470003629` |
| Replacement | 3 | 4 | 1 | `b 814273342` |
| Delete | 2 | 3 | 1 | `b 609969519` |

## SL-10 · Ordering and pagination

Sort by descending score, then ascending document ID in unsigned byte order. Return up to the page size and issue a cursor only if another match exists. A cursor resumes strictly after the last returned pair. Use a bounded heap of page size plus one, applying the cursor predicate before admission. No approximate or partial page is allowed.

Project only the returned hits after ranking at the same read point. Return the original values in request order. Preserve explicitly empty strings and omit absent fields. The projection cannot affect matching, ordering or scores. A missing, deleted or differently versioned document for a hit in the chosen immutable snapshot is an integrity error. If reclamation leaves a referenced block unavailable and its run has retired, restart the entire search under SL-16. Never join separately fetched latest versions to earlier rankings.

Authenticate the opaque cursor using a shared Server key. Resend query text on each call. Include its bytes and the authenticated principal as length-prefixed external inputs to authentication so a 4 KiB query still fits the cursor contract. Bind format, epoch, index, principal, exact query bytes, effective mode, page size and ordered projection, all partition generations, last score and last document ID. Recheck access on each call. Reject a malformed, tampered or mismatched cursor with `INVALID_ARGUMENT`. A stale request epoch or an authentic cursor for the same request with an older epoch or generation gives `FAILED_PRECONDITION` and requires a fresh search. A merge or identical replay alone preserves the cursor. A retired signing key invalidates its cursors. Do not expose Hitch continuation tokens.

The initial scope excludes field boosts, structured filters, snippets, wildcard or fuzzy expansion, semantic vectors, automatic ingestion and cross-index ranking. Changes to analysis or ranking require a new epoch.

## Namespace target

[Issue #20](https://github.com/anaregdesign/searchlight/issues/20) · [Camp #1](https://github.com/anaregdesign/camp/issues/1) · [Glossary G143–G150](glossary.md#namespace-target)

An operator registers `articles` and `reviews` in Namespace `flint`. A caller can store document ID `a` in both indexes and search either one independently. Searchlight reserves one Hitch Keyspace, `searchlight.flint`.

**Planned breaking release.** Start with empty storage and one contract for clients, servers and workers. Delete compatibility-only SDK methods, API routes, wire decoders, settings, adapters, aliases, fallbacks and dual reads or writes.

**Background.** [Released baseline fb15602](https://github.com/anaregdesign/searchlight/tree/fb15602659ee5ab0393c873bdc907a0f0e35b3aa) implements SL-02, [SL-11 through SL-18](storage.md) and [SL-EVT-01 through SL-EVT-03](maintenance.md).

| Input | Released behavior | Target |
| --- | --- | --- |
| Register two indexes in one Keyspace | [ValidateIndexes](../sdks/go/direct/index.go) rejects the second | One Namespace declaration with two distinct index names succeeds |
| Register `articles` in `flint` and `preview` | One registry keyed by index name rejects duplicates | Two separate histories |
| DescribeIndex with only `articles` | The registered name selects the index after access checks | Reject the missing Namespace even with a single registration |

### SL-NS-01 · Names and reservations

Searchlight owns the resolver in standalone commands, Direct and the [hosting package](hosting.md). The Binding is exactly `(searchlight, Namespace)`. Build `searchlight.<namespace>` from a Namespace matching ASCII `^[a-z][a-z0-9-]*$`. The entire Keyspace may contain at most 64 bytes. The literal prefix uses 12 bytes. As a boundary test, accept 52 copies of `a` and reject 53. Reject empty input, `Flint`, `a.b`, `item_v2`, whitespace and raw Keyspace names as Namespace inputs. Never trim, truncate or default a name.

Within a Hitch cluster, two authorized callers selecting `flint` reach the same destination. Never add an Environment or Application component or infer one from the host, headers or certificate. For example, reject `local.app.searchlight.flint` as a target Keyspace. Use different Namespace names or separate Hitch clusters for independent data.

Reject other product prefixes, duplicate declarations and conflicting ownership before opening storage. Declare each Keyspace once per Binding in each hosting configuration. Serving, maintenance and replicas may reference the same declaration. Carabiner checks reservations across products. Camp receives opaque scheduling keys.

### SL-NS-02 · Calls and access

Require both Namespace and index on DescribeIndex, Write, Get, Analyze and Search through Direct and Remote. Keep the SL-02 index grammar, including `item_v2`, and the 16-byte epoch on all calls except DescribeIndex. Reject unknown Namespaces without storage access or fallback. Search one index per query.

The application authorizes end users. Keep existing caller verification and exact index grants. Introduce no Namespace roles, grants or certificates for callers. Retain exact Hitch grants for the service on each selected Keyspace. A principal with direct storage access can reach every index in that Keyspace. Keep metrics grants separate and distinguish indexes with the same name in different Namespaces.

Scope routing and reads to the selected index. Bind the SL-10 cursor to the Binding, index ID and epoch in addition to its existing inputs. Accept a valid cursor for `flint` on a second replica. Reject it in `preview` even when both registrations use the same caller and query.

### SL-NS-03 · Isolate each history

Every released index uses manifest key `00 01` and first head key `01 10`. [Initialization](../sdks/go/direct/internal/store/store.go) checks the entire Keyspace for existing records. Removing the duplicate check would leave these collisions.

Reserve a separate management range for the layout and index registrations. Validate the mapping from name to index ID and current epoch on open. Cache it for that history. Use a distinct prefix for each history. No index prefix may begin with another or overlap the management range.

Include that prefix in all index keys, checks, mutations and publication keys. For a prefix `pfx`, restrict every index Scan, including empty checks and recovery, to `[pfx, nextPrefix(pfx))` using the exclusive upper bound in SL-12. Keep the bounds through pagination. Reject out-of-range responses. Scope cache entries and maintenance observations to that history. Check encoded size before submission and preserve one atomic publication.

One option is a four-byte index handle mapped immutably to the index ID and full epoch. Reserve a finite upper bound, allocate a new handle on rebuild and reject exhaustion. This option keeps the compact block identity inside each new value. A normal Write can advance a head generation without changing the epoch. Initialize `ab` alongside `a`, reclaim `a` and confirm `ab` is unchanged. Ordinary reads and writes must require no extra storage lookup to resolve the prefix.

### SL-NS-04 · Shared maintenance

The current [subscription](../sdks/go/direct/notifications.go) treats a whole delivery as work for one index. In a shared Keyspace, that would let a pass for `a` acknowledge work for `ab`. Use one subscription per enabled Binding. Keep opt-in notifications per index. Use one replay Topic `searchlight-maintenance` with a single partition numbered zero and Group `searchlight-maintain` per such Keyspace. Configure bounded retention before Hitch bootstrap. Leave `retain_until_ack` off.

Only a Write that changes visible state attaches one versioned marker with index ID and epoch to the first changed head in the final Apply. Never remove the marker on retry.

- Verify every marker against its key and registered history. For `a, ab, a` run two maintenance passes. Acknowledge the entire delivery only after both succeed under a valid assignment lease. Never acknowledge an empty delivery, a failed pass or a stale epoch. Stop and report an invalid delivery. Never reset a Group automatically.
- Use one outstanding delivery per subscription. Size it for the 30-second Hitch deadline including transport. Closing a stream does not release the assignment lease. Reopening cannot extend the delivery deadline. Use a distinct Hitch Consumer per replica and subscription. Keep it stable across worker changes. Resume from durable progress after takeover.
- Use one SharedWorkerPool per process running maintenance. Adding a Namespace must add no dedicated worker, subscription reader, timer or connection. Rotate bounded receive opportunities fairly. Use rate-limited `Inspect` as a hint for disconnected targets. Preserve [startup, retry and reconciliation](maintenance.md#scheduling-and-recovery). Recheck every affected index after a gap. Retain observations across worker changes in one process. For age-based cleanup require an unchanged stage revision for at least ten minutes and keep the SL-17 guards. Restart begins a new observation.

### SL-NS-05 · Initialize empty storage

An operator provisions an empty Keyspace once for each Namespace. Reject a nonempty Keyspace on first initialization. Create the management records and register each index in an empty range under the declared format. Check absence in the same Apply that creates each record. If two operators race, only one can create the same registration. Recheck the complete declaration after an unknown outcome.

Serving and maintenance open initialized indexes only. On restart, verify the registered histories, manifests, heads and allocators. A missing manifest fails readiness. Never create replacement data during open.

For a rebuild within this format, fence writes, reconcile pending notifications and stop maintenance for the affected history. Preserve the latest state and version of each document ID, including tombstones. Verify the rebuilt index before activating a fresh epoch. Reject stale writes and cursors. A rebuild of `articles` leaves the epoch, data and results of `reviews` unchanged.

### SL-NS-06 · Verification plan

No implementation or proof of this target is claimed. Existing [evidence](verification.md) concerns the released contracts. Use the [Camp integration examples](https://github.com/anaregdesign/camp/blob/937d008a51b0f63c72fc5014b4fa1bbfb50dc9b0/docs/specification.md) for NS-01 through NS-04, NS-06 through NS-08, NS-10 and NS-12 through NS-14 with the two-component names above.

Assume the application protects its service credentials and Hitch enforces its grants, atomic Apply and assignment leases.

Model naming, disjoint ranges, delivery completion and recovery in Lean. Compare the same traces with Go, including the rejection cases above. Exercise standalone and hosted paths on Hitch Direct and Gateway. Verify that compatibility-only code is absent. Test fresh initialization, a concurrent registration and reopening the same histories. Test a disconnected target, partial failure, restart and replacement with fixed worker and connection limits. Measure storage calls, allocations, throughput and p95 and p99 latency with cold and warm reads, skewed writes and concurrent maintenance. The wire format, prefix encoding and performance thresholds remain open. Agree on limits before measuring.
