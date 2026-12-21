# Running Searchlight

[Service](specification.md) · [Storage](storage.md) · [Operations](operations.md) · [Verification](verification.md) · [Glossary](glossary.md)

## Use a disposable installation

Run `scripts/check-hitch.sh direct --serve` from a checkout with Go 1.26.11 or later, Bash, OpenSSL 3, Docker Compose, jq and curl. It builds the image, provisions three private Hitch Stores and two Servers, and prints the HTTPS origin and a temporary writer directory. Use the example in the [README](../README.md). Stop with Ctrl+C to remove these containers, volumes and test credentials. Substitute `gateway` to isolate Stores behind Gateway. Omit `--serve` for the automated tests. Never deploy test certificates.

## Configure a deployment

Use a fresh dedicated Keyspace for each index. Assign a Hitch grant for every Keyspace to the configured identity. Use the [Hitch v0.19.0 deployment instructions](https://github.com/anaregdesign/hitch/blob/v0.19.0/docs/adopting.md) to provision storage. Prefer release image digests.

See the [configuration reference](configuration.md) for all settings and the Server v0.4.0 migration. All commands take no arguments. Grant each process read access only to its own mounted files. In Hitch Direct mode, allow access to every advertised Store origin.

Example registration for two partitions with a writer and a reader.

```json
[{
  "name": "articles",
  "keyspace": "articles",
  "fields": ["body", "title"],
  "partitions": 2,
  "writers": ["spiffe://example.org/ingest"],
  "readers": ["spiffe://example.org/backend"]
}]
```

Run `searchlight-init` once before starting the `searchlight` Servers and `searchlight-maintain`. An omitted epoch is generated during initialization and read from the manifest on subsequent starts. To assert a specific history, supply its `epoch` explicitly on every replica. A successful initialization can be repeated. Never respond to a mismatch by deleting the manifest.

Keep the public RPC port on a private network. Restrict `/livez` and `/readyz` to internal probes because they accept TLS without a client certificate. The Server accepts GET and HEAD on both probes. Grant [Prometheus](metrics.md) access separately. The maintenance process must continue to run. See [notification setup and recovery](maintenance.md) before enabling `maintenance_events` on any index. At 32 visible runs in a partition, writes can receive `RESOURCE_EXHAUSTED` until a merge completes.

## Rebuild and recover

Follow [SL-18](storage.md#sl-18--rebuild-and-recovery) before changing deployment routes. Stop writes and maintenance for both histories and reconcile source changes, including deletes. Check a restored Hitch backup against the authoritative inventory or a proven source checkpoint. A connector may be behind even before the cut.

For a fenced copy on the same Hitch deployment, grant the offline command both Keyspaces. Set `SEARCHLIGHT_REBUILD_SOURCE` to the old registration with its known epoch. In `SEARCHLIGHT_INDEXES` put only the destination registration with the same index name, another unused Keyspace and a fresh explicit epoch. Both epochs are mandatory and must differ. Run `searchlight-rebuild`. This streams the latest state including tombstones, recomputes postings and verifies each retained ID against the source. The command never switches traffic or creates an external source checkpoint. Use an authoritative import through Write if the original format or analyzer is no longer readable.

Keep an interrupted destination offline. Retry against the same pair while fenced or choose a new destination if reconciliation fails. Before switching, validate counts and representative queries under the new epoch. Revoke old writer access and update all grants, clients and routes. After admitting new writes, reconcile those changes before any rollback.
