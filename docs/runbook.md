# Running Searchlight

[Service](specification.md) · [Storage](storage.md) · [Operations](operations.md) · [Verification](verification.md) · [Glossary](glossary.md)

## Use a disposable installation

Run `scripts/check-hitch.sh direct --serve` from a checkout with Go 1.26.11 or later, Bash, OpenSSL 3, Docker Compose, jq and curl. It builds the image, provisions three private Hitch Stores and two Servers, and prints the HTTPS origin and a temporary writer directory. Use the example in the [README](../README.md). Stop with Ctrl+C to remove these containers, volumes and test credentials. Substitute `gateway` to isolate Stores behind Gateway. Omit `--serve` for the automated tests. Never deploy test certificates.

## Configure a deployment

Provision an empty Keyspace for each Namespace, such as `searchlight.main`. Each registration supplies a Namespace. Assign a Hitch grant for every Keyspace to the configured identity. Use the [Hitch v0.23.1 deployment instructions](https://github.com/anaregdesign/hitch/blob/v0.23.1/docs/adopting.md) to provision storage. Prefer release image digests.

See the [configuration reference](configuration.md) for all settings. All commands take no arguments. Grant each process read access only to its own mounted files. In Hitch Direct mode, allow access to every advertised Store origin.

Example registration for two partitions with a writer and a reader.

```json
[{
  "name": "articles",
  "namespace": "main",
  "fields": ["body", "title"],
  "partitions": 2,
  "writers": ["spiffe://example.org/ingest"],
  "readers": ["spiffe://example.org/backend"]
}]
```

Run `searchlight-init` once before starting the `searchlight` Servers and `searchlight-maintain`. An omitted epoch is generated during initialization and read from the manifest on subsequent starts. To assert a specific history, supply its `epoch` explicitly on every replica. A successful initialization can be repeated. Never respond to a mismatch by deleting the manifest.

Keep the public RPC port on a private network. Set `SEARCHLIGHT_HEALTH_ADDR=:8081` on each Pod for private HTTP probes at `/livez` and `/readyz`. Keep this port out of Services and ingress. Choose a different port for worker metrics. The Server accepts GET and HEAD on both probes. Grant [Prometheus](metrics.md) access separately. The maintenance process must continue to run. See [notification setup and recovery](maintenance.md) before enabling `maintenance_events` on any index. At 32 visible runs in a partition, writes can receive `RESOURCE_EXHAUSTED` until a merge completes.

## Rebuild and recover

Follow [SL-18](storage.md#sl-18--rebuild-and-recovery). Stop foreground traffic to the affected index. Reconcile uncertain writes, wait for all outstanding notifications to complete and stop maintenance before copying. Keep that fence until new instances are ready. A shared subscription must finish its entire range.

Set `SEARCHLIGHT_REBUILD_SOURCE` to the active registration with its known epoch. Supply exactly one destination in `SEARCHLIGHT_INDEXES` with the same Namespace and name, a fresh explicit epoch and the desired partition count. Run `searchlight-rebuild`. The command copies current versions including tombstones, verifies both inventories and activates the new registration inside the same Keyspace. It never switches traffic. If interrupted, resume with the same two declarations while fenced.

Restart the Server and worker with the new registration. Check readiness, counts and representative queries before allowing writes. Clients must refresh their epoch using DescribeIndex.
