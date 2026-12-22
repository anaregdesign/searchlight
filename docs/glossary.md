# Searchlight glossary

[Issue #1](https://github.com/anaregdesign/searchlight/issues/1) · [Service](specification.md) · [Storage](storage.md) · [Operations](operations.md) · [Verification](verification.md)

The use column identifies the defining requirements. These terms apply across the specifications, guides, change log and README. Ordinary English plurals and sentence capitalization are allowed. General verbs, grammar, mathematical operators, tool names and conventional units follow their ordinary meanings unless a requirement narrows them. Exact names in code, examples, external sources and formulas retain their spelling. The identifiers in the tables are contract names. The [Lean model](../formal/Searchlight.lean) covers parts of G19, G20, G25, G43, G56 and G67. Its exact names are listed below. See the [wire schema](../pb/proto/searchlight/v1/searchlight.proto), [Go types](../sdks/go/direct/internal/index/types.go) and [Go SDK](../sdks/go/client.go) for the implementation names.

## Ownership and identity

| ID | Term | Meaning | Use |
| --- | --- | --- | --- |
| G01 | Searchlight | Service that indexes searchable copies of text and ranks matches. | SL-01 |
| G02 | Flashlight | Document database that can supply authoritative records through its own API. | SL-01 |
| G03 | Whistle | Optional Pub/Sub service for delivering work to consumers. | SL-01 |
| G04 | Flint | OpenID Connect provider for application sign-in. | SL-01 |
| G05 | Hitch | Distributed ordered key-value service accessed via its public Go SDK. | SL-01 |
| G06 | Tarp | Local key-value engine embedded in a Hitch Store. | SL-01 |
| G07 | application | Owner of source selection, access decisions and synchronization with Searchlight. | SL-01 |
| G08 | index | Named isolation, analysis and ranking scope. A Namespace may contain multiple indexes. | SL-02 |
| G09 | epoch | Unique identity of one initialized index history. Changes at cutover or restore. | SL-02 |
| G10 | document | Searchable copy addressed by a document ID within an index. | SL-03 |
| G11 | document ID | Case-sensitive caller key, ordered by unsigned bytes. | SL-03 |
| G12 | field | Named text within one document. Positions restart here. | SL-03 |
| G13 | version | Caller-supplied positive number that orders changes to one document ID, including deletes. | SL-04 |
| G14 | tombstone | Highest accepted delete version for a document ID. Prevents resurrection by stale input. | SL-04 |
| G15 | live | Latest accepted state is a put. A tombstone is excluded. | SL-04 |
| G16 | batch | Changes submitted in one Write with one atomic result. | SL-04 |
| G17 | unknown outcome | The caller cannot determine whether publication happened. | SL-05 |

## Analysis and ranking

| ID | Term | Meaning | Use |
| --- | --- | --- | --- |
| G18 | analyzer | Versioned procedure shared by indexing and queries. | SL-06 |
| G19 | cluster | One extended grapheme cluster after normalization. A Hitch cluster instead denotes a deployment of Stores. | SL-06 |
| G20 | unit | One retained word or one retained cluster of a segmented script. | SL-06 |
| G21 | position | Zero-based offset in units within one field. | SL-06 |
| G22 | term | A kind and normalized byte string compared together. | SL-07 |
| G23 | atom | One word or one maximal marked sequence searched as a whole. | SL-07 |
| G24 | inverted index | Mapping from terms to ordered postings. | SL-07 |
| G25 | posting | One term's occurrences in one document with the data needed to score it. | SL-07 |
| G26 | query | User text and match mode for one index. | SL-08 |
| G27 | match | Document satisfying the complete query predicate. | SL-08 |
| G28 | BM25 | Length-normalized ranking function defined in SL-09. | SL-09 |
| G29 | score | Sum of integer contributions in billionths, returned as `score_nanos`. | SL-09 |
| G30 | hit | A match returned with its document ID, version, score and any requested fields. | SL-10 |
| G31 | cursor | Opaque continuation bound to one query, ordered projection and logical read point. | SL-10 |

## Storage and lifecycle

| ID | Term | Meaning | Use |
| --- | --- | --- | --- |
| G32 | Keyspace | An exact Hitch name selecting a separate set of records. Each Searchlight Namespace owns one. | SL-11 |
| G33 | Store | Hitch process that persists replicated state using Tarp. | SL-11 |
| G34 | shard | Hitch-owned ordered range under one replication group. Boundaries can move. | SL-11 |
| G35 | partition | Fixed subset of document IDs assigned by Searchlight within an epoch. | SL-12 |
| G36 | manifest | Initialization record fixing epoch, schema and partitioning. | SL-12 |
| G37 | head | Mutable record listing one partition's visible runs and aggregate statistics. | SL-12 |
| G38 | generation | Per-partition logical change counter independent of physical rewrites. | SL-12 |
| G39 | run | Immutable sorted output for a partition covering a contiguous interval of changes. | SL-13 |
| G40 | block | One encoded value in a run, including its header. | SL-13 |
| G41 | directory | Ordered block references with bounds for targeted reads. | SL-13 |
| G42 | lexicon | Ordered term entries carrying frequency changes and posting locations. | SL-13 |
| G43 | removal | Entry that suppresses a preceding posting for a term and document ID. | SL-14 |
| G44 | stage | Mutable control record for building, publishing and retiring a run. | SL-15 |
| G45 | revision | Opaque equality guard supplied by Hitch for one stored record. | SL-15 |
| G46 | publication | Atomic change that makes new heads visible through Hitch Apply. | SL-15 |
| G47 | read point | One consistent observation of all required heads under a fixed manifest. | SL-16 |
| G48 | merge | Searchlight rewrite of consecutive runs preserving the same logical view. | SL-17 |
| G49 | reclamation | Deleting unreachable run blocks after preventing publication and late writes. | SL-17 |
| G50 | rebuild | Constructing an isolated index from source state for a new epoch. | SL-18 |
| G51 | cutover | Fenced replacement of the index served under a name. | SL-18 |

## Analysis, arithmetic and ordering

| ID | Term | Meaning | Use |
| --- | --- | --- | --- |
| G52 | normalization | The specified NFKC, full case folding and NFKC sequence on Unicode 17.0.0 text. Length in bytes uses UTF-8. | SL-06 |
| G53 | marked sequence | Consecutive clusters selected by the script rule. A retained word comes from the complementary span. | SL-06 |
| G54 | unigram | Term for one marked cluster, written `U` in examples. | SL-07 |
| G55 | bigram | Term for two adjacent clusters in a marked sequence, written `B`. A word term uses `W`. | SL-07 |
| G56 | document frequency | `df`, the number of live IDs containing a term. Each ID contributes one Boolean membership bit, regardless of multiplicity. | SL-09, SL-14 |
| G57 | term frequency | `tf`, total occurrences of one term in a single document, pooled across fields. | SL-09 |
| G58 | document length | `dl`, retained units in one document. `S` sums them, `N` counts live documents and `avgdl` is their mean length when defined. | SL-09 |
| G59 | contribution | One term's rounded BM25 value. `idf` is inverse document frequency, `I` its scaled integer, `weight` the factor using `k1` and `b`. | SL-09 |
| G60 | roundEven | Nearest integer with an exact half rounded to the even neighbor. `ln` denotes the natural logarithm. | SL-09 |
| G61 | mode | Query predicate `ALL`, `ANY` or `PHRASE`. The separately qualified Hitch mode selects a connection path. | SL-08 |
| G62 | page | One Search result slice. A Hitch Scan page has an independent storage continuation. | SL-10 |
| G63 | unsigned byte order | Lexicographic comparison of octets, shorter prefix first if all shared bytes agree. | SL-10, SL-12 |

## Service and storage operations

| ID | Term | Meaning | Use |
| --- | --- | --- | --- |
| G64 | schema | Fixed ordered field names valid in one epoch. The Protobuf schema separately describes transport messages. | SL-03 |
| G65 | put | Complete replacement of a document, including its original fields and version. | SL-04 |
| G66 | delete | Removal of a document from search while retaining its tombstone. Hitch key deletion is a lower-level mutation. | SL-04 |
| G67 | Apply | Hitch atomic operation containing checks and mutations in one Keyspace. A guard is a required check. | SL-11, SL-15 |
| G68 | BatchGet | Hitch multi-key read at one linearizable point. Independent `BatchGetKeys` groups do not provide that joint point. | SL-16 |
| G69 | Scan | Ascending Hitch range operation with a per-page read point and optional continuation token. | SL-11 |
| G70 | 1PC | One-phase commit when the Hitch operation fits one shard. | SL-15 |
| G71 | 2PC | Two-phase commit coordinated across Hitch shards. | SL-15 |
| G72 | MVCC | Multiple storage versions retained under Hitch control. Their timestamps carry no application ordering semantics. | SL-11 |
| G73 | DATA | Tarp files containing records addressed through the local B+tree. | SL-11 |
| G74 | descriptor | Bounded record identifying a run, its generation interval and both root references. | SL-13 |
| G75 | reference | Identity and digest required to read an immutable block. A root reference identifies the entry point of a tree. | SL-13 |
| G76 | prefix | Leading bytes common to ordered keys. A run prefix in a merge instead means a consecutive interval starting with the oldest run. | SL-12, SL-17 |
| G77 | reservation | Exclusive acquisition of a fresh run number and building stage. Memory reservations are separately counted bytes. | SL-15 |
| G78 | conflict | A confirmed losing guard or concurrent transaction with no publication by that attempt. | SL-15 |
| G79 | success | The complete RPC result is confirmed. For Write the whole batch took effect or was already identical. | SL-04 |
| G80 | rejection | Definite refusal, with no logical effect on documents. Unpublished storage work may remain. | SL-04, SL-15 |
| G81 | deadline | End of the permitted wait. Reaching it does not decide the outcome of an in-flight publication. | SL-05 |
| G82 | reader | Authenticated caller allowed to view all documents and hits of a granted index. | SL-02 |
| G83 | writer | Caller with reader access and permission to submit Write. Internal stage writers use service credentials. | SL-02 |
| G84 | operator | Identity authorized separately for initialization and lifecycle work. | SL-02 |
| G85 | principal | Authenticated identity against which the service checks a grant. | SL-02, SL-10 |
| G86 | Hitch Direct | Hitch SDK connection to Stores as a coordinator. | SL-19 |
| G87 | Gateway | Hitch SDK connection through an authorized proxy with client credentials. | SL-19 |
| G88 | Server | Stateless Searchlight process accepting the public RPCs. A qualified sibling Server belongs to its own service. | SL-19 |
| G89 | admission | Reserving finite capacity to run an operation. A drain stops new admissions before shutdown. | SL-20 |
| G90 | readiness | Ability to serve the configured indexes or run continuous maintenance outside drain. | SL-20 |
| G91 | CI | Automated checks required for proposed changes and releases. | SL-21 |
| G92 | release | Versioned distribution of a Go module, Server image or recorded set of these artifacts. | SL-22 |
| G93 | differential trace | Sequence of inputs and observations compared between an independent model and a production path. | SL-21 |
| G94 | connector | Application process that propagates source changes and reconciles delivery gaps. | SL-01 |
| G95 | grant | Permission for a principal to exercise a specified role on a named index. | SL-02 |
| G96 | immutable | Content cannot change after creation. Its physical key may be reclaimed only when unreachable and never reused. | SL-13, SL-17 |
| G97 | allocator | Guarded, monotone record allocating run numbers within a partition. | SL-12 |
| G98 | ordinal | Zero-based unsigned 32-bit block number within a run and kind. | SL-12 |
| G99 | occurrence | One appearance of a term located by a field number and position. | SL-07 |
| G100 | latest | Most recent accepted version for a document ID at the selected read point. Newest run entries follow publication order. | SL-04, SL-14 |
| G101 | original text | Unnormalized field bytes kept for exact comparison, Get, projection and reconstructing prior terms. | SL-03, SL-13 |
| G102 | maintenance worker | Process handling merge and reclamation with its own bounded capacity. | SL-17 |
| G103 | digest | Content identifier checked when reading a block or pinning a container image. The context determines the input bytes. | SL-13, SL-22 |
| G104 | atomic | All logical changes become visible together at a single point or none become visible. | SL-04, SL-15 |
| G105 | cut | Fixed observation boundary of a Hitch backup. It gives no external source progress guarantee. | SL-18 |
| G106 | source checkpoint | Position through which every relevant source change is known to be reflected in the restored state or superseded there. | SL-18 |
| G107 | subproject | Separately versioned Go module or Node.js package within this repository. | SL-19, SL-22 |
| G108 | histogram | Cumulative observation counts at fixed upper bounds, with a sum and total count. Durations use seconds. | SL-20 |
| G109 | scrape | Collection of one process's metrics by Prometheus over authenticated HTTPS. | SL-20 |
| G110 | candidate | Document ID with a live query posting presented for scoring before positional and cursor checks. | SL-09, SL-20 |
| G111 | boundary | Cut between scalar values determined by the grapheme or word rules of SL-06, including the ends of a span. | SL-06 |
| G112 | phase | Measured step within one attempt. Elapsed time includes any nested calls. | SL-20 |
| G113 | projection | Ordered selection of original fields returned with a hit at the same read point. | SL-03, SL-10, SL-16 |
| G114 | cache | Bounded per-index reuse of verified immutable blocks, scoped to an open instance. | SL-16, SL-20 |
| G115 | prefetch | Grouped read of blocks expected to be needed during traversal. | SL-16 |
| G116 | benchmark | Repeatable workload with specified inputs, measured operations and correctness checks. | SL-21 |
| G117 | nDCG@10 | Discounted gain of the first ten ranks divided by the best gain for the labeled query. Undefined without relevant documents. | SL-21 |
| G118 | precision@10 | Fraction of the ten result slots occupied by relevant documents. Unfilled slots count as zero. | SL-21 |
| G119 | read group | Calls registered before the same cut that can share one fresh read of all partition heads. | SL-16 |
| G120 | scenario | Named use case with a defined corpus, ordered stages and independent result checks. | SL-21 |
| G121 | workload | Operations generated for a scenario using a fixed version and explicit parameters. | SL-21 |
| G122 | active throughput | Successful operations or documents per second excluding deliberate pauses. | SL-21 |
| G123 | wall throughput | Successful operations or documents per second including deliberate pauses within a stage. | SL-21 |
| G124 | Direct | Run Searchlight in the application process with an identity supplied by a trusted host. The storage route is independent. See GT02 in the [Go SDK contract](../sdks/go/contract.md). | SL-19 |
| G125 | Remote | Use the Searchlight ConnectRPC service with a client certificate. See GT03 in the [Go SDK contract](../sdks/go/contract.md). | SL-19 |
| G126 | URI SAN | One client certificate URI entry. See [AT03](authentication.md#glossary). | SL-02, SL-19 |
| G127 | mTLS | Mutual verification of client and Server certificates. See [AT01](authentication.md#glossary). | SL-19 |
| G128 | Application identity | A verified caller URI on Remote, or a URI bound by a trusted host on Direct. | SL-02, SL-19 |

| G129 | Hosting package | The public Go package that prepares Searchlight for a listener owned by a trusted host. See SL-HOST-01 through SL-HOST-06 in the [hosting contract](hosting.md). | SL-19 |
| G130 | Product trust roots | The client CA certificates selected for Searchlight even when another application shares the same listener. | SL-02, SL-19 |
| G131 | Probe slot | One of two concurrent checks of all index manifests, held until the check returns. | SL-19 |

| G132 | Maintenance notification | A Hitch event committed with the changed heads of one Write and used to schedule work. | SL-15, SL-17 |
| G133 | Maintenance pass | One attempt to compact and sweep all partitions of one index. | SL-17 |
| G134 | Reconciliation | A maintenance pass requested independently of a successful delivery. | SL-17 |
| G135 | Topic | A Hitch event log scoped to a Keyspace. Searchlight uses one partition for maintenance. | SL-17 |
| G136 | Group | A durable Hitch subscription position on a Topic partition. | SL-17 |
| G137 | Delivery | A range of events offered to a worker for acknowledgment. | SL-17 |

| G138 | Reconciliation deadline | The latest scheduled start of another check after successful work, subject to completing other due passes. | SL-17 |
| G139 | Retention | Time and byte limits on the replay history of a Topic partition. | SL-17 |
| G140 | Subscription | A live request for the next delivery from a Group. | SL-17 |
| G141 | Acknowledgment | Confirmation of a delivered range after a maintenance pass succeeds. | SL-17 |
| G142 | Polling | Running a pass every second after completion without a subscription. | SL-17 |

## Namespace

See the [Namespace contract](specification.md#namespace). The use column identifies the existing requirements affected by the change.

| ID | Term | Meaning | Use |
| --- | --- | --- | --- |
| G143 | Namespace | Explicit logical name grouping Searchlight indexes in one Keyspace. SL-NS-01. Lowercase `namespace` in Lean documentation refers to a Lean declaration. | SL-02, SL-11 |
| G144 | Binding | Pair of the literal `searchlight` and a Namespace. SL-NS-01. Existing references to SDK bindings and open storage instances keep their original meanings. | SL-02, SL-19 |
| G145 | index ID | Immutable identity of a registered index. Removing the index retires its ID even if the name returns. An epoch identifies one history of that index. SL-NS-02 and SL-NS-03. | SL-02, SL-12 |
| G146 | index handle | Four-byte identifier for one index ID and epoch, never reused within its Keyspace. SL-NS-03. | SL-12, SL-18 |
| G147 | SharedWorkerPool | One process-wide budget and scheduler for background work in Camp. Searchlight owns storage and delivery decisions. SL-NS-04. | SL-17, SL-19 |
| G148 | Hitch Consumer | Identity used by a replica for a particular subscription across changes of the executing worker. SL-NS-04. | SL-17 |
| G149 | assignment lease | Time during which Hitch allows the current owner of a Group partition to acknowledge its delivery. SL-NS-04. | SL-17 |
| G150 | breaking release | Release introducing a single new contract for clients, wire formats, settings and storage on a fresh deployment. SL-NS-05. | SL-18, SL-22 |
| G151 | Receiver | A Camp slot for the reader shared by all enabled maintenance positions in one runtime. | SL-17 |
| G152 | Assignment snapshot | The complete set of positions assigned to this Hitch Consumer at one observed revision. | SL-17 |
| G153 | Routing revision | Revision of the specific Topic in one Keyspace and cluster incarnation. | SL-17 |
| G155 | Liveness | A responding process can continue running independently of storage. | SL-20 |
| G156 | Health listener | A private HTTP port for the two probes without credentials. | SL-20 |
| G154 | SubscribeMany | Hitch operation returning deliveries from several assigned positions on one logical stream. | SL-17 |

### Exact spellings and scopes

- The RPC identifiers `DescribeIndex`, `Write`, `Get`, `Analyze` and `Search` have the exact input and output meanings in SL-02. Qualified Hitch Get reads a logical key. Status codes and `CommitOutcomeUnknown` are literal outcomes defined at their rejection or uncertainty conditions. Stage labels `building`, `sealed`, `published` and `retired` name the transitions of SL-15 and SL-17.
- The Lean type `Entry` uses `full` and `removal` for G25 and G43. `emit`, `postings` and `resolve` model the publication-ordered list and its interpretation. `delta` and `net` track G56. [Verification](verification.md) lists the storage and boundary theorems with their scopes. Lean local variables retain their source spelling.
- `K`, `L`, `V`, `esc`, `len`, `zeros` and `BE32`/`BE64` are storage formula names in SL-11–SL-12. `P` counts partitions. Lowercase `p` is the partition byte in keys. `observed` and `changed` count partitions in SL-15. Ranges include equality except for explicit strict inequalities and half-open key intervals. KiB means 1,024 bytes and MiB means 1,048,576 bytes.
- Requirement IDs, test inputs, original multilingual strings, Unicode property names, file paths, commands, configuration, versions, protocol identifiers and external product names retain their exact spellings. Use **document ID** for the public key and **version** for caller ordering. Avoid “document key” and “revision” for that ordering. Use **partition** for Searchlight placement and **shard** for Hitch placement.

### Reading the requirements

“Must”, “require” and imperatives are binding. “May” grants permission and “prefer” indicates a choice that can change without changing the observable contract. “At most” and “through” include the limit. “Exceeds” means strictly greater. “Before” and “after” refer to the event order in the named history. “Fresh” reads begin after the acknowledged write in question. A repeated request with an identical effect need not re-execute it.

Protocol and implementation names such as ConnectRPC, Protobuf, mTLS, Raft, Buf and Lean identify the named external technologies. An unqualified RPC name denotes Searchlight. An identifier qualified by another product retains that product's contract. Operations, status constants and transition labels use the spelling at their definition. Ordinary related verbs in prose describe actions.
