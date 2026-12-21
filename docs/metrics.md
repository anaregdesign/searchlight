# Finding bottlenecks with Prometheus

See [authentication](authentication.md) for the exact URI SAN and scrape grant rules. A request without an identity receives 401 if it reaches HTTP. A client with a different grant receives 403. A maintenance listener can reject a missing certificate during TLS.

[Operations](operations.md) · [Runbook](runbook.md) · [Server metrics](../sdks/go/direct/internal/api/metrics.go) · [Storage metrics](../sdks/go/direct/internal/store/metrics.go)

## Collect each process separately

For a local test, run `scripts/check-hitch.sh direct --serve` and open the printed Prometheus URL on loopback. The [Compose job](../deploy/compose/prometheus.yaml) scrapes both Servers and the maintenance worker every two seconds. Run the [SDK example](../README.md#try-a-query) repeatedly while inspecting the graphs. Stop the fixture with Ctrl+C. Its temporary data and credentials are removed.

For your deployment, list each process as a separate scrape target. Mount the application CA, client certificate and key at the configured paths. Restrict TCP 8080 to authorized networks and verify the Server certificate name. Use a separate URI SAN granted through `SEARCHLIGHT_TLS_METRICS_CLIENT_URIS`. Each Server uses its existing HTTPS listener. Set `SEARCHLIGHT_METRICS_LISTEN_ADDR` and the three incoming TLS files to enable the worker endpoint. See the [configuration reference](configuration.md). Prometheus itself runs separately.

Check `up{job="searchlight"}` first. Expect one series equal to 1 per process, including the worker. A load balanced Service can mix counters from different processes. Use distinct targets for each replica. Require at least two samples before interpreting a rate. Separate deployments by namespace and job when sharing a collector. The examples assume a single deployment.

The `index` label contains the Namespace and local index name separated by a dot, for example `main.articles`. Neither component permits a dot.

## Upgrade from v0.3.0

[Issue #12](https://github.com/anaregdesign/searchlight/issues/12) adopts the [shared Prometheus contract](prometheus.md) in the Direct SDK and Server v0.4.0. Keep `job` and `instance` on the scrape target. Collect a fresh window after updating dashboards. During a rolling deployment, select `method!=""` in the handler histogram to exclude the old series.

All product metric names below use the `searchlight_` prefix. Standard `go_` and `process_` collectors keep their names.

| Earlier suffix | Replacement suffix and interpretation |
| --- | --- |
| `rpc_duration_seconds{operation,outcome}` | `http_request_duration_seconds{operation,outcome}` measures the same outer HTTP request, including early rejection and response writes |
| `calls_total`, `failures_total` | `http_admitted_requests_total{operation,outcome}` counts admitted HTTP requests. Sum both outcomes for calls or select `outcome="error"` for failures |
| `duration_nanoseconds_total`, `failure_duration_nanoseconds_total` | `http_admitted_duration_seconds_total{operation,outcome}` accumulates admitted HTTP time in seconds. Update units and remove any conversion from nanoseconds |
| `active_requests`, `request_limit` | `rpc_admission_in_flight` and `rpc_admission_capacity` report shared slots per pool |
| `admission_rejected_total` | `rpc_admission_rejections_total{pool,reason}` separates `overloaded`, `working_bytes` and `draining`. The old count omitted drain rejections |

An admitted HTTP request includes decoding and response serialization. An error here can include a response write failure after a successful handler. The outer HTTP histogram also covers known RPC paths rejected before admission. For successful HTTP latency use `searchlight_http_request_duration_seconds_bucket{outcome="success"}`.

The Connect interceptor observes only handler execution. `searchlight_rpc_requests_total` records the generated method and `ok` or a Connect code. `searchlight_rpc_in_flight` counts running handlers. Direct calls share the admission pools with Remote calls. Only Remote calls produce handler and HTTP observations. The `search` and `write` pools have separate slots. DescribeIndex, Get and Analyze share `other`. The maintenance worker has its own registry and no RPC listener.

## Locate expensive work

Start with the p95 of all completed Connect handlers in seconds. Inspect failures and rejections separately. An empty series can mean that the operation has never run.

```promql
histogram_quantile(0.95,
  sum by (le, method) (
    rate(searchlight_rpc_duration_seconds_bucket{job="searchlight",method!=""}[5m])
  )
)
```

For a slow Search, compare `searchlight_analysis_duration_seconds` for `operation="search"` with the search phases. For a slow Write, inspect `write_analysis`, `write_build` and `publish`. Use the same time window throughout.

```promql
histogram_quantile(0.95,
  sum by (le, index, phase) (
    rate(searchlight_phase_duration_seconds_bucket{job="searchlight",outcome="success"}[5m])
  )
)
```

Each open index retains an independent cache of verified immutable blocks between requests. `searchlight_cache_bytes` estimates retained bytes including metadata, capped at 8 MiB and 4,096 entries. It excludes working memory. Hits and misses count prefetch and demand lookups. A cold prefetch followed by a demand hit increments both. These counters changed in v0.1.0. Use `searchlight_blocks_read_total` and `searchlight_block_bytes_read_total` for comparisons across versions. Neither counter measures physical disk reads.

Compare those graphs with Hitch SDK time. Split by component to separate background maintenance from serving traffic.

```promql
histogram_quantile(0.95,
  sum by (le, component, index, operation) (
    rate(searchlight_hitch_request_duration_seconds_bucket{job="searchlight",outcome="success"}[5m])
  )
)
```

| Observation | Scope and follow-up |
| --- | --- |
| `search_heads` | Per Search attempt, including time waiting for a fresh read of the current heads. Compare this phase with ranking when the cache is warm |
| `search_head_batch` | One actual read of all heads. Divide the `search_heads` count by this count to estimate searches per read. Account for canceled calls and retries |
| `search_lexicon` | Term lookup and global statistics per attempt. Compare `block_bytes_read_total` and `cache_misses_total` rates |
| `search_rank` | Traversal, scoring and page selection. Check the rate of `search_candidates_total` before positional and cursor filtering. Retries can revisit a candidate |
| `search_project` | Read original text for the returned hits at the ranking read point. Only nonempty pages with requested fields enter this phase |
| `write_analysis`, `write_build`, `publish` | Batch validation and initial indexing, then building and sealing each changed partition, then publication. Inspect `write_conflicts_total` and `unknown_writes_total` |
| `batch_get`, `batch_get_keys`, `apply`, `scan` | One SDK call including internal retries. Readiness also performs control reads. Check Hitch and Tarp separately for replication or disk delays |
| `merge`, `sweep` | One merge or one partition cleanup with retries. Compare `searchlight_maintenance_duration_seconds` per index pass, `merge_backlog`, `runs` and worker liveness. The backlog counts partitions with at least eight visible runs at the last head read |
| `stage_idle_seconds` | Longest unchanged progress observed by the worker in the current or most recent pass. Absent if no positive whole second was observed. Restart resets observations |

Names in the table without `searchlight_` are label values or metric suffixes. A phase includes time in its nested SDK calls. RPCs may have several attempts, and phases can be skipped for empty indexes. Never add phase and SDK times, subtract percentiles, or treat SDK time as disk time. Histograms estimate percentiles at bucket resolution. Check the observation count and the highest finite bucket before interpreting the tail.

## Check saturation and errors

Inspect busy slots per process, then compare reserved bytes to the working budget. The latter measures admission reservations. Inspect `process_resident_memory_bytes` separately for actual process memory.

```promql
searchlight_rpc_admission_in_flight / searchlight_rpc_admission_capacity
```

```promql
searchlight_reserved_bytes / searchlight_working_limit_bytes
```

```promql
sum by (method, code) (
  rate(searchlight_rpc_requests_total{job="searchlight",code!="ok"}[5m])
)
```

```promql
sum by (pool, reason) (
  rate(searchlight_rpc_admission_rejections_total{job="searchlight"}[5m])
)
```

`searchlight_rpc_admission_rejections_total` catches short saturation events between scrapes. Also inspect `searchlight_hitch_calls_in_flight`, `searchlight_cache_bytes`, `searchlight_rejected_generations_total`, CPU and Go garbage collection. Treat an integrity error or unknown publication as a reason to investigate immediately. Compare sustained changes under the same query mix and document sizes before changing concurrency. Labels contain only configured index names and bounded method, code, operation, phase, pool, reason and outcome values. Query strings, field contents, document IDs and cursor data stay out of labels.
