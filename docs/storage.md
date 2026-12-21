# Ordered storage and publication

[Service contract](specification.md) · [Glossary](glossary.md) · [Verification](verification.md)

Searchlight writes immutable blocks, then publishes a short list of references. Each Search attempt captures the current heads, looks up the requested terms and ranks the matches. Search reads original text only for returned hits when the caller requests fields. Changing a document with thousands of terms costs several storage calls, with one atomic visibility decision.

## SL-11 · Physical cost and transport limits

The baseline is [Hitch Store v0.19.0](https://github.com/anaregdesign/hitch/blob/v0.19.0/store/go.mod) with SDK v0.15.1, Protobuf module v0.14.0 and Tarp v0.26.1. The [public SDK](https://github.com/anaregdesign/hitch/blob/v0.19.0/sdk/README.md) is the only data path. The physical details below motivate the design. They confer no permission to encode private records.

For Keyspace bytes `K`, logical key `L` and value `V`, [Hitch routes](https://github.com/anaregdesign/hitch/blob/v0.19.0/store/internal/mvcc/keys.go#L91-L142) by `K || 00 || L`. A committed put [writes two records](https://github.com/anaregdesign/hitch/blob/v0.19.0/store/internal/mvcc/records.go#L230-L249). Here `||` means byte concatenation and `esc` replaces each zero byte with `00 ff`.

```text
i || K || 00 || L                                  → 01
v || K || 00 || esc(L) || 00 00 || BE64(timestamp) → 00 || V
```

[Tarp DATA records](https://github.com/anaregdesign/tarp/blob/v0.26.1/docs/format.md#data-record-48-byte-header-then-key-and-value) each have a 48-byte header. The two records account for `112 + 2*len(K) + 2*len(L) + zeros(L) + len(V)` bytes before transaction metadata, replication, Raft, parity, B+tree and retained history. With the 16-byte Keyspace `searchlight.main`, a 19-byte key containing nine zeros and a 32-byte payload this is 223 bytes. A thousand such values would take 223,000 bytes in these rows. One 32,000-byte value with the same key shape takes 32,191 bytes before packing metadata. These figures illustrate the row overhead. Actual savings require measurement.

Tarp's [8 KiB B+tree pages](https://github.com/anaregdesign/tarp/blob/v0.26.1/docs/format.md) share key prefixes and point into DATA. [Hitch Scan](https://github.com/anaregdesign/hitch/blob/v0.19.0/store/internal/mvcc/read.go#L615-L672) enumerates candidates and [resolves versions](https://github.com/anaregdesign/hitch/blob/v0.19.0/store/internal/mvcc/read.go#L763-L801). Pack rare terms together and split frequent lists. Keep term text, document IDs and per-occurrence positions out of Hitch keys. Nearby keys can benefit from [ordered compaction](https://github.com/anaregdesign/tarp/blob/v0.26.1/docs/key-ordered-compaction.md) through its cutoff. Neither adjacent DATA addresses nor page-aligned values are guaranteed.

| [Hitch RPC limit](https://github.com/anaregdesign/hitch/blob/v0.19.0/docs/rpc-contract.md#keyspaces-keys-and-ranges) | Searchlight rule |
| --- | --- |
| Nonempty logical key through 16 KiB, value through 512 KiB | History keys through 19 bytes. Management keys through 68 bytes. Blocks through 64 KiB. Control values through 8 KiB |
| 4 MiB per encoded logical request or response | Account for Protobuf overhead, Keyspace, guards and any prepared operation ID. Bound responses before sending reads. Split independent work if needed |
| BatchGet through 128 keys | At startup read the manifest and up to 16 heads together, then up to 16 allocators. Write reads up to 32 control keys together. Group up to 48 immutable blocks for at most 3 MiB of values |
| Apply through 128 checks plus mutations | Stage at most 48 blocks with one stage guard and one absence check per block and one progress update (98 operations at most). Never split publication |
| Scan through 128 rows, default 64 | Use half-open prefix bounds. Continue with unchanged bounds through empty pages until the token is empty. Restart an invalidated walk with revalidation |

## SL-12 · Key layout and partitioning

Choose the partition count `P` at initialization from 1, 2, 4, 8 or 16. Default to 1 to minimize small-index reads. For larger indexes choose after measuring concurrent writes and search fan-out. Set `p = 1 + (FNV-1a-64(document ID bytes) mod P)` with the standard unsigned Go `hash/fnv.New64a` result. The first byte after the history prefix groups a partition's records. An operator can split Hitch ranges at those boundaries or inside them. Never assume co-location. One partition serializes its own head changes. Unrelated partitions need no shared mutable counter.

All literal tags below are hexadecimal bytes. `p` and `kind` each occupy one byte. BE32 and BE64 encode unsigned integers in fixed-width big-endian order. Block ordinals start at zero within each kind. The run number is unique within a partition and starts at one. It conveys **no** publication order.

Reserve `BE32(0)` for management. [Registration](../sdks/go/direct/internal/store/namespace.go) stores a layout header under suffix `48` (value `53 4c 02` and the last allocated handle as BE32), an active record under `49 || name` and an immutable record under `45 || epoch`. Both records contain the BE32 index ID, BE32 handle, 16-byte epoch, one byte for the length of the source epoch (zero or 16), that source epoch and the local index name. The first handle becomes the index ID. A rebuild keeps that ID. Never reuse a handle or epoch. Stop allocation at 4,294,967,294.

Prefix every key below with `BE32(handle)`, including checks, mutations, publication keys and scan bounds. Use its exclusive successor for an unbounded local end. The [adapter](../sdks/go/direct/internal/store/scope.go) checks returned keys and preserves these bounds across pages. Ordinary reads and writes use the registration already verified at startup.

| Local key bytes | Value and access pattern |
| --- | --- |
| `00 01` | Immutable manifest with format 1, index ID, index name, epoch, field order, analyzer, ranking rules and P |
| `p 10` | Head with generation, live count, sum of lengths, retained ID count and at most 32 ordered run descriptors, oldest first |
| `p 11` | Highest allocated run number, initially zero. Advance by guarded increment when reserving a stage |
| `p 12 BE64(run)` | Stage state, progress counter and completed root references when available |
| `p 20 BE64(run) kind BE32(ordinal)` | Immutable block. Kind `01` directory, `02` lexicon, `03` postings, `04` original field bytes and tombstones |

The local block key is 15 bytes. Its logical Hitch key is 19 bytes. For example partition 2, run 9, posting block 10 is `02 20 00 00 00 00 00 00 00 09 03 00 00 00 0a`. After adding the same four-byte prefix to both bounds, scan the run under `[02 20 BE64(9), 02 20 BE64(10))` during cleanup. In general increment the rightmost non-ff byte of a prefix and drop trailing ff bytes to form its exclusive upper bound.

Provision the Namespace on empty storage. Only Searchlight writes to this Keyspace. Check the entire range before installing the header. For each new history check that its prefix is empty. In one Apply create the manifest, heads, allocators and epoch record, set the active record on first registration and advance the header (at most 72 checks and mutations). Require absence for each new key and the current revision for existing control records. On a race or uncertain outcome reread the registration and verify the complete configuration. Never clear foreign records. Start with zero generations and counts. Keep at most 2³²−1 distinct retained IDs per partition including tombstones. Generations, counts, allocation and progress counters fit unsigned 64-bit integers. Never wrap a counter or ordinal. Reject exhaustion with `RESOURCE_EXHAUSTED` before exposing a change.

## SL-13 · Sorted runs and bounded reads

A descriptor contains the run number, covered generation interval and two root references, one by term and one by document ID. A reference includes kind, ordinal and SHA-256 digest of the entire encoded block. Keep descriptors at most 192 bytes. Even 32 consume at most 6 KiB. Empty trees have an explicit empty root. Verify format, expected identity, digest, bounds and byte lengths before decoding. Reject invalid ordering, duplicate entries, impossible references, truncated values and unknown encodings. A format mismatch prevents serving the index.

- **Block encoding.** Include format, partition, run number, kind, ordinal, entry count and payload length. Use fixed-width big-endian identity fields as in the key. Use shortest unsigned base-128 varints for counts, lengths and gaps, ZigZag for signed deltas and length-delimited byte strings. Restart prefix compression at each block. Store the common byte count with the previous key and the remaining suffix. Compare reconstructed keys as unsigned bytes. Target 32 KiB including headers. Split at entry boundaries before exceeding 64 KiB. Isolate an oversized target entry in its own block. No entry may exceed the hard cap.
- **Directory.** Build immutable levels bottom up. Each entry carries a child's inclusive first and last key and reference. Ranges are disjoint, sorted and cover every stored child key. Search only the intersecting paths. Keep only root references in heads. Never grow a single value with the term vocabulary.
- **Lexicon.** Order by kind byte (ASCII `B < U < W`) then normalized term bytes. Store the signed change in document frequency and an inline list for encoded postings through 256 bytes. Larger lists use a directory by document ID leading to consecutive posting blocks for that term. Avoid one Hitch record per rare term.
- **Postings.** Sort by document ID and compress common prefixes. Encode either a removal or the version, document length, frequency and occurrences grouped by field number. Fields use zero-based schema order. Store the first absolute position and then strictly positive position gaps within each field. A posting with 8,192 occurrences fits even at two bytes per position. Keep the full posting together. A block boundary never truncates a list.
- **Documents.** Sort by document ID in a separate tree. Encode the version and either a tombstone or the original text keyed by field number. A 48 KiB put fits in one block with metadata. Get, replacement and projection seek this tree from the newest run back to the first occurrence. Ranking does not read this tree. A change of field bytes can be recovered exactly without reversing normalization.

For a small write the two roots can point straight to a lexicon and a document block. A large list has multiple blocks. Reading a rare term must not require downloading the frequent list, scanning unrelated text or enumerating the entire Keyspace.

## SL-14 · Exact changes

Validate the entire batch and analyze each incoming document once before comparing versions. Reuse these postings and document lengths across attempts within the same Write. Resolve the preceding state again at each new read point. For each changed ID, analyze the preceding live text with the same analyzer as the replacement. Absent states and tombstones contribute no terms or units.

Emit the new document state once. For **every** term in the union of old and new sets, emit the complete new posting if present, otherwise a removal. Refresh retained terms even if only the document length or version changed.

| Before → after | Posting entry | Change in document frequency |
| --- | --- | ---: |
| Absent → present | Full | +1 |
| Present → present | Replacement | 0 |
| Present → absent | Removal | −1 |
| Absent → absent | None | 0 |

Sum these signed changes per term per run. Update the head counts by new minus old live membership and length, and increment the retained ID count only for unseen IDs. For a term and ID the **newest covering entry wins**. A removal yields no posting. A zero frequency change can still contain essential postings. Across the current runs the sum of frequency changes must equal the number of distinct live IDs with this term. Count all occurrences for `tf`, once per document for `df`. Use sufficiently wide signed arithmetic before validating bounds. Require each combined document frequency to be between zero and the live count. Each resolved posting must have positive term frequency at most its document length.

For example, replacing `go` with `go home` leaves the frequency change for `go` at zero but changes the stored length from 1 to 2. Deleting it later makes both terms disappear. Keeping either old posting would change the result of SL-09.

## SL-15 · Atomic publication

1. Use the immutable manifest validated at startup for this epoch. Read the affected heads together in one Hitch BatchGet. For one partition also include its allocator. For multiple partitions use a separate BatchGetKeys for allocator revisions before reserving runs. The individual Apply checks make these observations independent. This avoids including allocator keys in the cross-shard validation transaction immediately before updating them. For a batch spanning multiple partitions, group reads of the newest document roots across those partitions. Consult older runs only for IDs still unresolved. Check versions and content in input order, including members that are already identical. Prepare one new run for each changed partition. A new write run covers exactly the next generation. Append it to the existing list. Unchanged partitions keep their current generation and list.
2. Reject an allocator below any visible run number on open and before each reservation. Reserve a fresh run number by checking the observed allocator revision, advancing the allocator and creating an absent stage in `building` in the same Apply. A confirmed reservation conflict permits one fresh read and retry of that allocator within the attempt. Keep every original head guard. Never recycle a number. Only a confirmed successful reservation grants authority to build. If the reply is lost, leave the stage to the maintenance worker. Another writer may own it.

   Each block batch checks the building stage revision and absence of each destination. Put the blocks and advance stage progress together. With 48 blocks that is **98** checks and mutations including the progress update. Resolve uncertain progress by checking the stored stage and expected block identities and digests. Abandon an inconclusive build. Never publish unconfirmed bytes.
3. After all children and roots are confirmed, guard the last progress revision and seal the stage with its complete descriptor. No block writes are allowed after sealing. A failed or abandoned build is invisible.
4. Submit **one** Hitch Apply checking every observed head revision and each sealed stage revision. Replace changed heads with the new descriptors and statistics, advance each affected logical generation once and mark those stages `published`. For `observed` partitions read and `changed` partitions modified the count is `observed + 3*changed` (one head check per observation, one head mutation plus one stage check and mutation per change). With `changed ≤ observed ≤ 16` this is at most 64 operations. A published run cannot change. Either all partitions move or none move. Both 1PC and 2PC use the same contract. Do not use BulkApply or independent shard writes for this decision.
5. A confirmed publication conflict leaves the old view or a competing publication. Abandon losing stages and recompute from a fresh read point. Cap publication submissions at three per Write. On uncertainty follow [SL-05](specification.md#sl-05--failures-and-retries). A published stage proves publication while retained. A sealed stage or missing reply cannot prove rejection. A concurrent cleanup must win an exclusive guarded state transition before deleting any block.

The publication decision is the visibility point. The manifest never changes within this prefix. Guarding it on every publication would introduce a shared reservation in [cross-shard writes](https://github.com/anaregdesign/hitch/blob/v0.19.0/docs/rpc-contract.md#percolator-two-phase-commit). The immutable configuration, exclusive ownership and fencing in SL-18 are prerequisites for omitting that guard. A successful response requires a confirmed outcome. A rejection may leave unreachable stages and allocation gaps. Neither changes search results. Do not derive order from timestamps or compare Hitch revisions numerically.

## SL-16 · One read point

1. For Search obtain **all** heads in one ordinary [BatchGet](https://github.com/anaregdesign/hitch/blob/v0.19.0/docs/adopting.md#read-and-write-at-the-right-scope) using the configured partition count. Check configuration, epoch, cursor generations and bounds. Get needs only its partition head after validating the immutable manifest at startup. The SDK can validate a cross-shard batch using a transaction. Several independent Get calls cannot substitute for this observation. Sum live counts and document lengths over the heads. After the cursor checks, a zero total length permits an empty page without block reads.
2. Group lexicon roots across partitions, up to 48 references at a time. Read each group before opening the next. Fetch only uncached immutable blocks with [BatchGetKeys](https://github.com/anaregdesign/hitch/blob/v0.19.0/sdk/README.md#client-operations). Separate read times are safe because keys are never reused and references are verified.
3. Sum signed changes from the relevant lexicons for global document frequencies **before** scoring. After validating the global statistics, skip the posting reads for a partition in `ALL` or `PHRASE` if any required term has no list in any run there. A zero frequency change or zero net frequency alone does not establish that absence. In `ANY`, other atoms can still match.
4. Merge posting streams by document ID, resolving older entries within each partition. Check positions and evaluate the predicate. Stream one partition at a time into the same bounded heap using the global weights and ordering of [SL-10](specification.md#sl-10--ordering-and-pagination).
5. For a nonempty page with `return_fields`, project only the returned hits. Group the newest document roots for the partitions represented on that page. Seek each hit through the **same captured heads** used for scoring. A separate Get could observe a later write. Require a live document with exactly the hit's version. A missing document, tombstone or version mismatch gives `DATA_LOSS`. Return original text in request order, preserving empty strings and omitting absent fields. Without projection, skip all document reads.
6. A missing referenced block can mean a concurrent merge retired it. Discard the partial result and reread the relevant head. If the run is still required, return `DATA_LOSS`. Otherwise restart the **entire** operation at most twice, validating any cursor again. This includes a missing block during projection. Repeated contention gives `ABORTED`. On digest mismatch return `DATA_LOSS`. A failed dependency never becomes an empty list. Apply the same restart discipline to writers and maintenance reads.

### Grouping simultaneous readers

An open index can group waiting Search calls before issuing a fresh BatchGet. Close the group **before** starting the read. A later caller must wait for a new group, even if the current reply is still in flight. An intervening Write might already have completed. Each member checks its cursor independently. A canceled waiter may leave immediately. If the caller issuing the batch is canceled, remaining callers can fetch fresh heads under their own deadlines. Never reuse a completed observation for a newly arriving query.

### Sharing verified blocks

Each open index has one disposable cache shared across requests within that process. The binding fixes the Keyspace, index and epoch. A lookup must also match the partition, run number, kind, ordinal and digest. Admit only verified immutable blocks and retain an independent copy of their bytes. Never cache heads, allocators or stages. Every Search still reads all current heads even when every required block is cached.

A new head selects its own references. Entries for retired runs may remain until eviction. A Search that already captured those references can finish from verified bytes even after reclamation. A later Search can use only the references reachable from its own read point.

Evict least recently used blocks to stay within 8 MiB of charged bytes and 4,096 entries per open index. Charge the retained buffer capacity, the first and last keys and a 256-byte metadata allowance per block. Count cache lookups for both prefetch and subsequent use. A cold prefetch followed by a read from the cache records one miss and one hit. Each active attempt may also hold its most recently used block as working memory.

Limit concurrent Hitch calls to eight per open index, including control reads and writes. Keep a fixed byte budget for live streams. One 64 KiB block for every combination of 16 partitions, 32 runs and 64 terms could consume 2 GiB per search. Keep small resume positions and re-seek evicted blocks under the same descriptor. Enforce [SL-20](operations.md#sl-20--resource-bounds-and-observability) even during decoding and retries.

A concurrent write may complete while the caller reads immutable data. A successful result still describes exactly the original read point of its final attempt. There is no cluster-wide Snapshot lease per query. A long scan for maintenance has only per-page consistency and never decides publication on its own.

## SL-17 · Merge and reclamation

See [maintenance notifications](maintenance.md) for optional scheduling and recovery. Keep at most 32 runs per partition. Start maintenance at eight. Prefer merging four consecutive runs of similar size. Under pressure merge the oldest prefix of at least two. If the next publication would exceed 32, complete a merge first or reject with `RESOURCE_EXHAUSTED`. A separate maintenance budget prevents search from consuming every worker slot.

Merge in bounded sorted streams. Use the newest document state and posting entry for each key, sum signed frequency changes and preserve the exact generation interval. Keep removals if any earlier run remains. Only an oldest prefix may drop removals. Retain document tombstones even there. Publish the sealed replacement by checking the current head, the exact consecutive input descriptors and their published stages. Replace only that interval, mark inputs `retired` and output `published` in one guarded Apply. Leave generation and counts unchanged. With 32 inputs this takes at most 68 operations (32 pairs of input checks and mutations plus two pairs for the head and output stage). A conflict requires revalidation against the current head.

A maintenance worker may revoke an abandoned building or sealed stage by checking its exact revision and the partition head with no reference to the run, then marking it retired. Only revoke on explicit abandonment or unchanged progress observed for 10 minutes. Age merely selects a candidate. A concurrent seal, publication or progress update defeats a stale guard. Never retire a published stage separately from removing it from the head.

For a retired stage, delete its block prefix in guarded batches with the retired revision. Restart sweeps safely after interruption. Confirm the prefix is empty before deleting the retired stage with a revision check. The allocator remains advanced. A delayed builder can no longer meet its guard. A reader racing cleanup must still satisfy SL-16. Logical removal does not promise physical erasure of MVCC history or backups. Hitch and Tarp own those lifecycles.

## SL-18 · Rebuild and recovery

A process restart reads the existing manifest and heads. It never publishes leftover stages by inference. Preserve the allocator, published runs and tombstones. Let guarded cleanup handle interrupted work. Fail readiness on an unsupported format, missing head or incompatible analyzer.

For a rebuild, stop serving the affected index, fence writes and drain outstanding work including notifications before stopping maintenance. Reconcile uncertain submissions. Keep this fence until all old processes have stopped. Open instances cache their history. Changing the active pointer alone does not stop a running writer. Keep an inventory of current versions **including delete versions**. Walk the frozen document trees and retain the newest state of every ID.

When restoring a Hitch backup, use an isolated cluster. Its cut captures Searchlight state only. Replay all subsequent changes from a source checkpoint proven to be reflected in that backup, up to a fenced source boundary. If there is no such checkpoint or the feed has a gap, compare against the complete authoritative inventory including delete versions. If neither is available, refuse cutover. For example, a delete committed in Flashlight before the backup may still be waiting for delivery when the backup starts. Replaying only changes after the backup time would leave a stale hit.

Reserve a fresh epoch and handle in the same Namespace. Record the source epoch to bind retries to this rebuild. Bulk load frozen states, compare the two inventories in both directions and activate the new registration with a revision check. An interrupted copy leaves the source active. A retry verifies the same pair even after an uncertain activation. Reopen instances against the new epoch, verify counts and sample queries, then restore traffic. Require clients to refresh DescribeIndex. Reject old cursors and old epoch writes. Retain the inactive prefix and its reservation. No sibling registration changes.
