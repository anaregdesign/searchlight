# Searchlight with Hitch

This chart installs a private HTTPS Service on port 8080, stateless Searchlight Servers, one maintenance Deployment and an optional initialization Job. By default it also installs three single-voter StatefulSets with separate PVCs, required host anti-affinity and a disruption budget of two available voters. Provide three schedulable nodes, a default StorageClass or `store.storageClass`, and a CNI that enforces NetworkPolicy. Confirm that each Store can use a separate persistent disk. Resource requests are starting values. Size the storage and memory for the intended workload.

## Configuration

Choose a release name and namespace before issuing certificates. Replace the example readers, writers and metrics identities in [values.yaml](values.yaml) with URI SANs from your own issuer. Connect with a private application identity. Each writer also has read access to that index. Use a different identity for metrics. The chart passes `indexes` to all processes as `SEARCHLIGHT_INDEXES`. Use a separate, empty Keyspace per new index. Field names must be sorted. A fresh index receives a new epoch unless its expected epoch is provided explicitly.

Use `hitch.mode=direct` to give Searchlight coordinator credentials or `hitch.mode=gateway` to deploy Gateways and mount client credentials in Searchlight. Gateway mode restricts egress from Searchlight to DNS and the Gateway on TCP 8443. Restrict inbound access to trusted callers and probes through cluster policy. Do not expose this Service directly to the internet.

## Secrets

Create all required Secrets in the release namespace before installation. In these names `R` denotes the release name, `N` the namespace and `D` the cluster domain (default `cluster.local`). Every `-tls` Secret contains PEM files named `ca.pem`, `cert.pem` and `key.pem`. Use separate trust roots for the application and Hitch. Keep private keys out of Helm values.

| Secret | Required content and use |
| --- | --- |
| `R-server-tls` | Server certificate for `R.N.svc.D` and the CA that authenticates Searchlight callers |
| `R-cursor` | `cursor-key`, 32 random bytes shared by all Searchlight replicas |
| `R-coordinator-tls` | Hitch client certificate with `hitch://coordinator/ID` for Hitch Direct or the bundled Gateway. `ID` is `hitch.principal` |
| `R-cluster` | Bundled Stores only. Keep one stable `incarnation` value of 32 lowercase hexadecimal characters from 16 random bytes across restarts |
| `R-store-i-tls` | Bundled Stores only, for each `i` in 1, 2, 3. Server and client certificate with `hitch://store/i` and DNS `R-store-i-0.R-peer.N.svc.D` |
| `R-client-tls` | Gateway mode only. Client identity `hitch://client/ID` |
| `R-gateway-tls` | Bundled Gateway only. Server certificate with `hitch://gateway/R` and DNS `R-gateway.N.svc.D` |
| `R-gateway-signing` | Bundled Gateway only. `signing-key`, 32 random bytes shared by the Gateways, separate from the cursor key |

Store grants use the coordinator ID on each declared Keyspace. When `hitch.external=true`, arrange those grants on the external cluster. The chart then creates no Stores or Gateways. For Hitch Direct, set `hitch.seeds` to the three HTTPS origins in Store ID order. For Gateway, set `hitch.endpoint` to an HTTPS origin on port 8443 and `hitch.gatewayCIDR` to the narrow permitted destination CIDR. Configure the external Gateway to map the client to an authorized coordinator. Do not provide the coordinator Secret to this release in external Gateway mode.

## Install and upgrade

After preparing the Secrets and `site.yaml`, install a released chart from GHCR.

```sh
helm install searchlight oci://ghcr.io/anaregdesign/charts/searchlight-hitch \
  --namespace search --version 0.1.0 --values site.yaml --wait --wait-for-jobs --timeout 8m
```

Use `initialize=true` only for new data. The Job runs on installation and verifies each existing manifest on retry. A failed Job may have initialized some Keyspaces. Inspect those manifests before retrying. Set `initialize=false` when reconnecting to an existing deployment. For a local source checkout, override `server.image` with a verified digest. Published packages include the digest.

Review format, ranking, analyzer and field compatibility before any upgrade. Run `helm upgrade` with the reviewed values and wait for readiness. The chart does not initialize new indexes during an upgrade. Store updates use `OnDelete` so an operator can replace one voter at a time, waiting for quorum health and catch-up before proceeding to the next. Uninstall keeps PVCs. Retain the original incarnation and storage credentials with them. A restore or incompatible change needs a fenced rebuild under a fresh epoch as specified in [the storage contract](https://github.com/anaregdesign/searchlight/blob/main/docs/storage.md).

## Prometheus

Use the [scrape configuration](prometheus.yaml) with your Prometheus deployment. Adjust the release, namespace and cluster domain. Mount a dedicated client identity with an exact URI grant. The Server and maintenance worker serve `/metrics` on HTTPS port 8080 using the Server TLS Secret. Only the Server mounts the cursor key. See the [measurement guide](../../../docs/metrics.md).
