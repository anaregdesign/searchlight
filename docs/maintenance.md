# Maintenance with Hitch notifications

[Issue #18](https://github.com/anaregdesign/searchlight/issues/18) extends [SL-15 and SL-17](storage.md) at dd7cad3. See the [glossary](glossary.md) and [verification](verification.md).

| ID | Contract |
| --- | --- |
| SL-EVT-01 | When an index registration enables `maintenance_events`, attach one maintenance notification to the first changed head in the final Write Apply. The notification and all changed heads share one decision. No notification for an unchanged batch, a rejected publication, staging, merge or cleanup. |
| SL-EVT-02 | Run every index on startup. A delivery wakes only its index. Coalesce the entire delivery into one pass. Acknowledge only after a successful pass. Preserve guarded compaction, stage cleanup and bounded retry during conflict, expiry, restart and worker replacement. |
| SL-EVT-03 | The hosting package and `searchlight-maintain` open the same explicit registrations. No listener or discovery in the worker. Stop and join all subscriptions before closing Hitch. |

## Configuration and migration

Each application needs distinct names and dedicated Keyspaces. On **all** Hitch Stores provision a replay Topic for each participating Keyspace before bootstrap. Use the coordinator IDs authorized to write and maintain that Keyspace. The following entry assumes one coordinator for both roles.

```json
{"keyspace":"articles","id":"searchlight-maintenance","partitions":1,
 "publishers":["searchlight"],"groups":{"searchlight-maintain":["searchlight"]},
 "retention_bytes":1048576,"retention_millis":3600000}
```

Include all other products in the same cluster policy. See the [Hitch messaging contract](https://github.com/anaregdesign/hitch/blob/v0.19.0/docs/design/messaging.md) for Topic limits, retention and restore. Keep one Topic partition even when the index has several partitions. Avoid protected retention for these hints. An offline worker could otherwise stall Write. Budget space for one Topic per enabled Keyspace. Existing clusters without this policy should continue polling until a planned migration.

Upgrade every binary first. Older loaders reject unknown fields. Then add `"maintenance_events":true` to each selected registration in `SEARCHLIGHT_INDEXES` on writers and workers. Omit the field on other indexes. There is no manifest, epoch, RPC or cursor change. For rollback remove the field everywhere before restoring earlier binaries. Reconcile uncertain writes using the existing version rules. A missing publisher grant, exhausted messaging budget or unavailable Hitch may reject a Write or leave its outcome unknown. Never retry by stripping the notification. At most 16 observed and 16 changed partitions need 64 checks and mutations plus one publication. The encoded request, including the notification, must fit the existing size check.

## Scheduling and recovery

A maintenance pass visits every partition of one index. Keep one execution slot across indexes. Start each subscription independently and bound each delivery to 128 events and 128 KiB with one outstanding range. An empty frame does no work. Each event carries a constant marker. The trusted Keyspace binding determines the target. Duplicate or late deliveries only schedule a fresh read of current state.

After success, set the reconciliation deadline to 30 seconds for enabled indexes or one second for ordinary polling. A maintenance notification can shorten the delay to 250 milliseconds after the previous pass. After transient storage failure retry after one second even under load. A delivery cannot postpone a deadline. Check all due indexes before sleeping. These are scheduling delays after completion. They exclude execution time and assume fair service and a responsive Hitch cluster. Corruption stops the worker.

On subscription failure or an expired offset, request reconciliation, report the error and reconnect with a bounded delay. Start at one second and double the delay up to eight seconds. Receiving a delivery restores the initial delay. Continue periodic checks even if the stream is silent. The worker never resets a Group or infers completion from a missing event. If the Group remains expired, an operator must repair the Group before notifications resume. Missed work remains visible in the heads and stages. Abandoned stages need ten minutes of unchanged revision observed in the same process. Restart loses that evidence and begins a new observation. A further pass reclaims retired data. Repeated one-shot processes cannot establish this interval.

## Hosting

Pass the same lookup to `hosting.LoadMaintenance` as to `hosting.Load`. Check the returned `Keyspaces()` against the foreground reservations. Call `hosting.OpenMaintenance(ctx, cfg)` once. It opens existing manifests using its own Hitch client. Run `RunWorkers(ctx)` explicitly, cancel the context and wait for the result before calling `Close()`. Cancellation returns the context error. Close also cancels and joins an active worker. Use `Once(ctx)` for a single pass. Do not overlap executions. The standalone command retains its optional metrics listener and one-shot mode.
