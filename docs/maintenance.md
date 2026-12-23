# Maintenance with Hitch notifications

[Issue #18](https://github.com/anaregdesign/searchlight/issues/18) extends [SL-15 and SL-17](storage.md) at dd7cad3. See the [glossary](glossary.md) and [verification](verification.md).

| ID | Contract |
| --- | --- |
| SL-EVT-01 | When an index registration enables `maintenance_events`, attach one maintenance notification to the first changed head in the final Write Apply. The notification and all changed heads share one decision. No notification for an unchanged batch, a rejected publication, staging, merge or cleanup. |
| SL-EVT-02 | Run every index on startup. Validate the full delivery, group duplicate markers and run one pass for each distinct affected index. Acknowledge only after every pass succeeds. Preserve guarded compaction, stage cleanup and bounded retry during conflict, expiry, restart and worker replacement. |
| SL-EVT-03 | The hosting package and `searchlight-maintain` open the same explicit registrations. No listener or discovery in the worker. Stop and join all subscriptions before closing Hitch. |

## Assigned maintenance

[Issue #23](https://github.com/anaregdesign/searchlight/issues/23) extends SL-NS-04.

| ID | Contract |
| --- | --- |
| SL-RECV-01 | Use zero Receivers with no enabled indexes. Otherwise one Receiver handles the entire assignment snapshot, including more than eight destination Stores. Wait for assignments when empty. No idle rotation, repeated subscription or scan for notification discovery. |
| SL-RECV-02 | Check the routing revision before activation. Validate the whole range and coalesce only identical targets within their history. A delivery during an active pass requires another pass. A blocked index leaves other eligible work free to use available Workers. Acknowledge only after all targeted passes succeed while assigned. |
| SL-RECV-03 | Recover every enabled index of the affected Namespace on replay expiry. Never advance the expired cursor. Keep startup, retry and cleanup deadlines independent of assignment changes. Stop and join readers before releasing ownership or closing Hitch. |

**Accept** · Two Namespaces can both register `books`. Two valid markers for the same current handle require one new pass. A notification in the other Namespace requires its own pass.

**Reject** · A single stale or invalid marker invalidates the whole delivery. A missing pass, cancellation, a changed owner or a changed routing revision prevents confirmation. A failed ACK leaves progress unconfirmed.

## Configuration

Use one Keyspace per Namespace. On **all** Hitch Stores provision a replay Topic for each participating Keyspace before bootstrap. Use the coordinator IDs authorized to write and maintain that Keyspace. The following entry assumes one coordinator for both roles.

```json
{"keyspace":"searchlight.main","id":"searchlight-maintenance","partitions":1,
 "publishers":["searchlight"],"groups":{"searchlight-maintain":["searchlight"]},
 "retention_bytes":1048576,"retention_millis":3600000}
```

Include all other products in the same cluster policy. See the [Hitch messaging contract](https://github.com/anaregdesign/hitch/blob/v0.23.1/docs/design/messaging.md) for Topic limits, retention and restore. Keep one Topic partition even when the index has several partitions. Avoid protected retention for these hints. An offline worker could otherwise stall Write. Budget space for one Topic per enabled Keyspace.

Add `"maintenance_events":true` to each selected registration in `SEARCHLIGHT_INDEXES` on writers and workers. Omit the field on other indexes. Reconcile uncertain writes using the existing version rules. A missing publisher grant, exhausted messaging budget or unavailable Hitch may reject a Write or leave its outcome unknown. Never retry by stripping the notification. At most 16 observed and 16 changed partitions need 64 checks and mutations plus one publication. The encoded request, including the notification, must fit the existing size check.

## Scheduling and recovery

A maintenance pass visits every partition of one index. Use one Camp pool per worker process. Each index task charges a Worker and 16 MiB while running. The Receiver reserves 8 MiB for at most 64 deliveries and holds no ordinary Worker while waiting. These limits do not measure heap size or transport metadata. Keep one task per registered index and one shared Receiver when enabled. A destination adds no dedicated timer, worker, subscription reader or connection.

Set `SEARCHLIGHT_MAINTENANCE_CONSUMER` to a stable distinct Hitch Consumer name on each managed replica. An omitted value creates a random identity for unmanaged groups. Verify the scoped replay policy and routing revision at open. On an assignment snapshot, stop the prior reader, inspect the assigned positions and open SubscribeMany. Wait for changes if none are assigned. No polling on idle. On an event schedule the relevant index tasks. An earlier pass already in progress cannot confirm newly scheduled work.

Request at most eight events and 128 KiB in one outstanding delivery. Give processing and worker admission up to 24 seconds. The Hitch assignment lease can expire earlier. Only Hitch can confirm the original token. A marker contains byte 2, the four-byte index ID and the full epoch. Match these against the handle and partition in the changed head key. An invalid or stale marker stops processing of the delivery and produces a retry report. Never acknowledge an empty or incomplete range. Duplicate or late deliveries require a fresh read of current state.

After success, retain the 30 second reconciliation deadline for recovery and cleanup for enabled indexes and one second for ordinary polling on indexes without notifications. This deadline does not inspect subscriptions. A maintenance notification can shorten the delay to 250 milliseconds after the previous pass. After transient storage failure retry after one second even under load. A delivery cannot postpone a deadline. The pool schedules due tasks fairly. These are scheduling delays after completion. They exclude execution time and assume fair service and a responsive Hitch cluster. Corruption stops the worker.

On subscription failure, report the error and reconnect with a bounded delay. On an expired offset, request reconciliation only for the enabled indexes of that Namespace. Start at one second and double the delay up to eight seconds. A successful check restores the initial delay. Continue periodic checks even if the stream is silent. The worker never resets a Group or infers completion from a missing event. If the Group remains expired, an operator must repair the Group before notifications resume. Missed work remains visible in the heads and stages. Abandoned stages need ten minutes of unchanged revision observed in the same process. Restart loses that evidence and begins a new observation. A further pass reclaims retired data. Repeated one-shot processes cannot establish this interval.

## Hosting

Pass the same lookup to `hosting.LoadMaintenance` as to `hosting.Load`. Check the returned `Keyspaces()` against the foreground reservations. Call `hosting.OpenMaintenance(ctx, cfg)` once. It opens existing manifests using its own Hitch client. In a [shared host](hosting.md#shared-maintenance) call `RegisterWorkers(pool)`, then quiesce and join the pool. Call `ReleaseAssignments(ctx)` under the remaining shutdown deadline before closing maintenance. Release only after checking ownership and epoch. On an unavailable batch result, check the original assignment again before a single retry on its own. Replaced assignments are not released, and unconfirmed release of an assignment still owned by the worker is an error. In a standalone process run `RunWorkers(ctx)` explicitly, cancel the context and wait for the result before calling `Close()`. Cancellation returns the context error. Close also cancels and joins an active worker. Use `Once(ctx)` for a single pass. Do not overlap executions. The standalone command retains its optional metrics listener and one-shot mode.
