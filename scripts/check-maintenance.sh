#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
(
    cd formal
    lake env leanchecker Maintenance
    lake env lean -DwarningAsError=true --run ../scripts/verify-receiver.lean > "$out/recv" || { cat "$out/recv" >&2; exit 1; }
    lake env lean -DwarningAsError=true --run ../scripts/verify-maintenance.lean > "$out/traces" || { cat "$out/traces" >&2; exit 1; }
)
SEARCHLIGHT_RECEIVER_TRACES="$out/recv" SEARCHLIGHT_MAINTENANCE_TRACES="$out/traces" go test -tags leandiff -race -count=1 -v \
    -run '^TestLean(Maintenance|StageDeadline|Receiver)$' ./sdks/go/direct ./sdks/go/direct/internal/store | tee "$out/tests"
grep -q '^--- PASS: TestLeanMaintenance ' "$out/tests"
grep -q '^--- PASS: TestLeanStageDeadline ' "$out/tests"
grep -q '^--- PASS: TestLeanReceiver ' "$out/tests"
go test -race -count=1 -v -run '^Test(ReceiverIdle|StandaloneReceiverIdle|ReleaseFencing|ReleaseRecovery|BlockedPass|ExpiryAndReplacement|ReceiverShutdown|NotifyIsolatedReconciliation|DeliveryCoalescesAndConfirmsOnlySuccess|MaintenanceQueuedACKBudget|MaintenanceRetryFloorAndLostNotification|MaintenanceRegistrationBudget|MaintenanceOffsetExpiryScope|MaintenanceReceiverBackoff)$' ./sdks/go/direct | tee "$out/tasks"
for check in ReceiverIdle StandaloneReceiverIdle ReleaseFencing ReleaseRecovery BlockedPass ExpiryAndReplacement ReceiverShutdown NotifyIsolatedReconciliation DeliveryCoalescesAndConfirmsOnlySuccess MaintenanceQueuedACKBudget MaintenanceRetryFloorAndLostNotification MaintenanceRegistrationBudget MaintenanceOffsetExpiryScope MaintenanceReceiverBackoff; do
    grep -q "^--- PASS: Test$check " "$out/tasks"
done
