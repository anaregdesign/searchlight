# Measure a search workload

[Issue #4](https://github.com/anaregdesign/searchlight/issues/4) compares the released Server with a new build using the same [Go client workload](../sdks/go/cmd/searchlight-bench). Use the [Compose prerequisites](../README.md#try-a-query), Python 3.10 or later and `shasum`. Run from a clean checkout. Each invocation gets a new two-partition index, three Hitch Stores, two Servers, a maintenance worker and Prometheus. One Server receives all measured calls. Gateway adds one proxy between Searchlight and the Stores. The script removes only its own fixture.

## Reproduce a comparison

Use image digests for published comparisons. Build the benchmark once per fixture from the **same checkout** for both images. The example compares the initial release with the current source. Each pair runs sequentially. A second round reverses the execution order. Open `summary.md` in the new output directory to find the comparison for each pair.

```bash
set -eu
out=$(mktemp -d)/results
base=ghcr.io/anaregdesign/searchlight@sha256:715ebfe461d0aad22a420074d4492d10d5f3b0a0eb7dfbc0d82398e15387482f
docker build --label org.opencontainers.image.revision="$(git rev-parse HEAD)" -t searchlight:measure .
python3 benchmarks/run.py --baseline "$base" --candidate searchlight:measure \
  --baseline-projection false --output "$out" --documents 1024 --samples 40 --rounds 2
python3 benchmarks/run.py --report "$out"
echo "$out"
```

Only v0.0.0 needs `--baseline-projection false`. By default both sides use the same interface with projection enabled. Disable it on both sides to compare serial Get calls. The runner defaults to one round of all four scenarios in both modes with 512 documents and 40 samples. For a shorter run add `--modes direct --scenarios catalog support --documents 128 --samples 4`. Each run writes to a fresh directory outside the repository. No command publishes the results.

The [runner](../benchmarks/run.py) records `plan.json` before starting. Each side of a pair has its own directory under `round-01/direct/catalog` or the corresponding round, mode and scenario. The [comparator](../benchmarks/compare.py) checks the runner and fixture hashes, mode, Docker resources, stage counts, errors, relevance, ordered result hashes and per-operation Prometheus counts. A changed image ID for the same side stops the run. Keep any failed directory and inspect the first error before starting a new comparison. The standalone `--report` operation revalidates the JSON and regenerates Markdown offline. To inspect a single pair, use `python3 benchmarks/compare.py BASELINE_DIR CANDIDATE_DIR`.

Use the same benchmark revision to test both images, including when comparing future releases. Advance `schema_version` when the result format changes and `workload_version` when changing the corpus, labels, operation mix or measurement rules. Both start at 1. Update the independent expectation checks and run `python3 -B -m unittest discover -s benchmarks` and `go test -race ./sdks/go/cmd/searchlight-bench`. CI exercises short workloads without a latency threshold. Keep raw measurements with the release.

## Scenario selection

All scenarios start with batches of up to 32. The runner pauses for 1.25 seconds after every 16 batches and after a final partial group to give the maintenance worker time to merge runs.

| Scenario | Question | Workload |
| --- | --- | --- |
| `transit` | How do common, rare, missing and positional searches compare? | Repeated queries, pagination, title display, mutations and four concurrent readers as detailed below |
| `catalog` | What happens when keys and page sizes change? | Shuffled unique SKU lookups, category traffic in a 4:2:1:1 mix, graded ANY queries over categories and attributes, and a 20-title page using 21 or one RPC |
| `manuals` | What happens when the working set exceeds the cache? | Multilingual pump service guides of roughly 9–15 KiB each. Read every original in a fixed permutation and then in reverse. Search shuffled fault codes and numbered phrases with one, three, seven or eleven relevant guides |
| `support` | Do readers see correct results while the index changes? | Each round starts three distinct ticket searches and one atomic Write together. Replace an incident, retire an escalation and open the alternate escalation. Two Get calls and three searches check the new version, tombstone, new code and absence of stale and retired codes |

Use at least 1,024 manuals for a corpus larger than the 8 MiB cache. The first sweep includes any blocks warmed during ingest. The reverse sweep tests reuse after eviction. Both sweeps validate original bytes. Neither forces a cold operating system cache. The manuals limit is 8,192 documents.

Support keeps the live count and relevant statistics stable so simultaneous readers can observe either valid state with the same expected score. The `live_updates` latency distribution includes both reads and writes. Each `verify_updates` sample times all five verification calls together. The stages use separate clocks. Verification follows each successful Write. The runner pauses after every eight rounds and at the end of a partial group. See [verification](verification.md) for controlled interleaving within a single query.

## Transit at the default size

1. Write 512 generated transit bulletins in 16 batches of 32. The eight templates mix English with Japanese, Korean, Spanish, Arabic, German, French and Chinese text. Vary the title, route ID, district and body length.
2. Insert 40 additional documents one at a time, replace each at version 2 and delete each at version 3. Follow each stage with 40 independent Get calls to check versions, original values and tombstones. This leaves 512 live documents. Allow 1.25 seconds for maintenance after each group of 16 batches or eight single writes, including each final partial group.
3. Run each of the six queries 40 times. Request ten hits. Repeat the second page of the common query 40 times with the same cursor. Check strict ordering, version, relevance, lack of duplicates and whether another page exists.
4. Display the first ten titles 40 times. The baseline uses one Search and ten serial Get calls. Projection requests `title` in one Search. Compare the exact ranked document IDs, versions, scores and titles. A client making concurrent Get calls would have different latency and still lack a joint read point.
5. Run four workers with 40 requests each, cycling through the six queries in request order. The index stays logically fixed during searches. This measures simultaneous readers. See [verification](verification.md) for interleaved writes and retirement.

| Query | Predicate | Relevant documents |
| --- | --- | ---: |
| `route00000000` | Unique route | 1 |
| `service` | Common term | 512 |
| `night rail` | ALL | 128 |
| `ferry metro` | ANY, favor a connecting service | 192 |
| `東京駅 快速` | PHRASE, exclude intervening terms and split station names | 64 |
| `service noSuchRoute` | ALL with a missing term | 0 |

Template labels determine relevance before querying. For transit ANY a transfer gets grade 2 and a single mode gets 1. In the catalog, matching both category and attribute gets grade 2, either alone gets 1. Title display favors the requested category. Other matching topics get 1. For nDCG@10, sum `(2^grade - 1) / log2(rank + 1)` from rank 1 and divide by the ideal sum. Report precision@10 over ten slots, so the unique route scores 0.1. Exclude second pages and queries without relevant documents from these means. These checks cover a fixed synthetic collection. They cannot establish general language quality or recall beyond the checked pages.

## Read the output

- `environment.json` identifies the runner, checkout, fixture, image and Docker host. For transit at the default size, `workload.json` contains 16 stages and 1,137 or 737 RPCs including the initial DescribeIndex. The only RPC count change is rendering. Timing starts at the client call and includes transport. Percentiles use the observation at the rounded-up rank. With 40 samples p99 is the maximum.
- Active throughput includes client checks and excludes deliberate pauses. Wall throughput includes pauses. For bulk ingest use documents per second, multiplying batches per second by 32 only for full batches. Neither rate establishes sustained capacity during unpaced writes.
- `metrics.json` captures the last [Prometheus](metrics.md) scrape of the serving process including initialization, readiness and internal retries. The comparator checks handler counters, histogram counts and admitted HTTP requests against the expected calls per method. It rejects HTTP errors and admission rejections. Collect fresh runs for both sides after a metrics change. One slow head read can delay the next group. Inspect `search_heads` and `search_project` to separate current head reads and field reads from ranking. Hitch request and block counts describe calls and logical reads. They do not measure physical Tarp I/O. Check worker and Store metrics separately when diagnosing delays.

For a network-free comparison run `go test -run '^$' -bench '^BenchmarkStoreWorkload$' -benchmem -benchtime=100x -count=5 -cpu=1 ./sdks/go/direct/internal/store`. Copy [the same test file](../sdks/go/direct/internal/store/workload_test.go) into a clean v0.0.0 checkout for the baseline. It uses an in-memory adapter, 192 documents in six batches, one or eight partitions and a warm search before timing. Single and batch writes use one partition. Report the median of the five runs separately from the Compose results.
