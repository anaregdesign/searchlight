# Running Searchlight

[Service](specification.md) · [Storage](storage.md) · [Operations](operations.md) · [Verification](verification.md) · [Glossary](glossary.md)

## Use a disposable installation

Run `scripts/check-hitch.sh direct --serve` from a checkout with Go 1.26.11 or later, Bash, OpenSSL 3, Docker Compose, jq and curl. It builds the image, provisions three private Hitch Stores and two Servers, and prints the HTTPS origin and a temporary writer directory. Use the example in the [README](../README.md). Stop with Ctrl+C to remove these containers, volumes and test credentials. Substitute `gateway` to isolate Stores behind Gateway. Omit `--serve` for the automated tests. Never deploy test certificates.

## Configure a deployment

Use a fresh dedicated Keyspace for each index. Assign a Hitch grant for every Keyspace to the configured identity. Use the [Hitch v0.19.0 deployment instructions](https://github.com/anaregdesign/hitch/blob/v0.19.0/docs/adopting.md) to provision storage. The [Helm chart](../deploy/helm/searchlight-hitch) supports private deployment. Prefer release image digests.

All settings below have the `SEARCHLIGHT_` prefix. Values ending in `_FILE` are paths to mounted files. Grant the runtime user read access only to its own files. All commands take no arguments.

| Setting | Value |
| --- | --- |
| `HITCH_MODE` | `direct` or `gateway`, required |
| `HITCH_SEEDS` | Hitch Direct only. JSON array of three HTTPS origins in Store ID order 1, 2, 3. Allow access to all advertised origins |
| `HITCH_ENDPOINT` | Gateway only. One HTTPS origin |
| `HITCH_CA_FILE`, `HITCH_CERT_FILE`, `HITCH_KEY_FILE` | PEM trust roots and coordinator (Hitch Direct) or client (Gateway) certificate and key |
| `INDEXES` | Nonempty JSON array of registrations as shown below. Fields must be sorted and unique. Default partition count is one |
| `LISTEN_ADDR` | Server only. Defaults to `:8080` |
| `METRICS_LISTEN_ADDR` | Optional worker HTTPS address for `/metrics`. Unset disables this listener. Ignored for one-shot commands |
| `TLS_CERT_FILE`, `TLS_KEY_FILE`, `TLS_CLIENT_CA_FILE` | Server and worker with metrics enabled. PEM HTTPS identity and trust roots for incoming clients with a single URI SAN |
| `CURSOR_KEY_FILE` | Server only. Exactly 32 random bytes shared across replicas. Rotation invalidates previous cursors |
| `TLS_METRICS_CLIENT_URIS` | Optional JSON array of exact URI grants for `/metrics`. Defaults to no access |
| `MAX_SEARCH`, `MAX_WRITE`, `MAX_OTHER` | Per-Server slots, defaults 8, 1 and 8. Each must be between 1 and 1,024 |
| `WORKING_BYTES` | Per-Server admission budget, default 1 GiB, minimum 384 MiB. Search reserves 48 MiB, Write 384 MiB, other calls 16 MiB each. These estimates do not bound process RSS |
| `RPC_TIMEOUT` | Server duration, default `30s`, range `1ms` to `10m`. Earlier request deadlines win |
| `MAINTAIN_ONCE` | Set `true` for one pass of searchlight-maintain. The default worker repeats until stopped |
| `REBUILD_SOURCE` | One source registration for searchlight-rebuild. Include the source epoch as 32 lowercase hexadecimal digits |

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

Keep the public RPC port on a private network. Restrict `/livez` and `/readyz` to internal probes because they accept TLS without a client certificate. Grant [Prometheus](metrics.md) access separately. The maintenance process must continue to run. At 32 visible runs in a partition, writes can receive `RESOURCE_EXHAUSTED` until a merge completes.

## Rebuild and recover

Follow [SL-18](storage.md#sl-18--rebuild-and-recovery) before changing deployment routes. Stop writes and maintenance for both histories and reconcile source changes, including deletes. Check a restored Hitch backup against the authoritative inventory or a proven source checkpoint. A connector may be behind even before the cut.

For a fenced copy on the same Hitch deployment, grant the offline command both Keyspaces. Set `SEARCHLIGHT_REBUILD_SOURCE` to the old registration with its known epoch. In `SEARCHLIGHT_INDEXES` put only the destination registration with the same index name, another unused Keyspace and a fresh explicit epoch. Both epochs are mandatory and must differ. Run `searchlight-rebuild`. This streams the latest state including tombstones, recomputes postings and verifies each retained ID against the source. The command never switches traffic or creates an external source checkpoint. Use an authoritative import through Write if the original format or analyzer is no longer readable.

Keep an interrupted destination offline. Retry against the same pair while fenced or choose a new destination if reconciliation fails. Before switching, validate counts and representative queries under the new epoch. Revoke old writer access and update all grants, clients and routes. After admitting new writes, reconcile those changes before any rollback.
