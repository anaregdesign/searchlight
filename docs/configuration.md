# Searchlight configuration

[Issue #10](https://github.com/anaregdesign/searchlight/issues/10) applies the [shared environment contract](environment.md) to all four Searchlight commands. See the [runbook](runbook.md) for index registration, initialization and rebuilds.

A [shared host](hosting.md) supplies its own listener address, serving certificate and private key. Searchlight still reads its client CA file and metrics grants. The scope column below distinguishes these inputs from standalone settings.

## Hitch settings

In Direct mode assign each Store ID to its HTTPS origin with a numeric port.

```dotenv
SEARCHLIGHT_HITCH_MODE=direct
SEARCHLIGHT_HITCH_SEEDS=1=https://a:8443,2=https://b:8443,3=https://c:8443
```

Unset `SEARCHLIGHT_HITCH_ENDPOINT` in Hitch Direct mode. For Gateway use these two settings and unset `SEARCHLIGHT_HITCH_SEEDS`.

```dotenv
SEARCHLIGHT_HITCH_MODE=gateway
SEARCHLIGHT_HITCH_ENDPOINT=https://gateway:8443
```

An empty value is an error for a setting in scope, including the prohibited route. Omit optional settings to use their defaults. Each listener needs a numeric port from 1 through 65535.

## Maintenance settings

See [maintenance notifications](maintenance.md) for the optional `maintenance_events` field on each index. It defaults to false. Only enable it after provisioning the Topic and Group in the Namespace Keyspace. Hosted maintenance reads the Hitch route, credentials and `SEARCHLIGHT_INDEXES` only.

## Command settings

The [schema](../server/internal/config/schema.go) declares the settings below. The host reads them once at startup, checks registrations and the selected route, then loads mounted files. Keep CA bundles, private keys and credentials separate for incoming requests and Hitch. Restrict each file to its intended process. The Go SDK takes explicit settings from its host.

<!-- schema:start -->

<!-- Generated from server/internal/config/schema.go. Run go generate ./server/internal/config. -->

| Variable | Meaning | Scope | Requirement | Format | Default | Example | Sensitive |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `SEARCHLIGHT_HITCH_MODE` | Hitch connection mode | all commands and shared hosts | required | direct or gateway | — | `direct` | false |
| `SEARCHLIGHT_HITCH_SEEDS` | Three Hitch Catalog voters with explicit Store IDs and ports | all commands and shared hosts | required in Direct, forbidden in Gateway | comma-separated id=https://host:port | — | `1=https://a:8443,2=https://b:8443,3=https://c:8443` | false |
| `SEARCHLIGHT_HITCH_ENDPOINT` | Hitch Gateway origin | all commands and shared hosts | required in Gateway, forbidden in Direct | HTTPS origin | — | `https://gateway:8443` | false |
| `SEARCHLIGHT_HITCH_CA_FILE` | Hitch server CA bundle | all commands and shared hosts | required | PEM file path | — | `/hitch/ca.pem` | false |
| `SEARCHLIGHT_HITCH_CERT_FILE` | Hitch coordinator or Gateway client certificate | all commands and shared hosts | required | PEM file path | — | `/hitch/cert.pem` | false |
| `SEARCHLIGHT_HITCH_KEY_FILE` | Hitch client private key | all commands and shared hosts | required | PEM file path | — | `/hitch/key.pem` | true |
| `SEARCHLIGHT_INDEXES` | Index registrations with distinct names within each Namespace | all commands and shared hosts | required | nonempty JSON array | — | `[{"name":"articles","namespace":"main","fields":["body"],"epoch":"234567890abcdef1234567890abcdef1"}]` | false |
| `SEARCHLIGHT_HEALTH_ADDR` | Private HTTP health listener. Omit to disable | searchlight and continuous searchlight-maintain | optional | host:port | — | `127.0.0.1:8081` | false |
| `SEARCHLIGHT_LISTEN_ADDR` | Server HTTPS listen address | searchlight | optional | host:port | `:8080` | `127.0.0.1:8080` | false |
| `SEARCHLIGHT_CURSOR_KEY_FILE` | Shared cursor key for all serving replicas | searchlight and shared hosts | required | file path to exactly 32 random bytes | — | `/cursor-key` | true |
| `SEARCHLIGHT_TLS_CERT_FILE` | Server TLS certificate | searchlight and continuous searchlight-maintain with metrics enabled | required | PEM file path | — | `/tls/cert.pem` | false |
| `SEARCHLIGHT_TLS_KEY_FILE` | Server TLS private key | searchlight and continuous searchlight-maintain with metrics enabled | required | PEM file path | — | `/tls/key.pem` | true |
| `SEARCHLIGHT_TLS_CLIENT_CA_FILE` | CA bundle for incoming client certificates | searchlight, shared hosts and continuous searchlight-maintain with metrics enabled | required | PEM file path | — | `/tls/ca.pem` | false |
| `SEARCHLIGHT_TLS_METRICS_CLIENT_URIS` | Exact client URI grants for /metrics. Omit to deny all | searchlight, shared hosts and continuous searchlight-maintain with metrics enabled | optional | JSON array | — | `["spiffe://example.org/metrics"]` | false |
| `SEARCHLIGHT_MAX_SEARCH` | Concurrent Search slots | searchlight and shared hosts | optional | integer 1 to 1024 | `8` | `8` | false |
| `SEARCHLIGHT_MAX_WRITE` | Concurrent Write slots | searchlight and shared hosts | optional | integer 1 to 1024 | `1` | `1` | false |
| `SEARCHLIGHT_MAX_OTHER` | Concurrent slots for other RPCs | searchlight and shared hosts | optional | integer 1 to 1024 | `8` | `8` | false |
| `SEARCHLIGHT_WORKING_BYTES` | Per-Server admission budget in bytes | searchlight and shared hosts | optional | integer of at least 402653184 | `1073741824` | `1073741824` | false |
| `SEARCHLIGHT_RPC_TIMEOUT` | RPC timeout subject to earlier request deadlines | searchlight and shared hosts | optional | Go duration from 1ms to 10m | `30s` | `30s` | false |
| `SEARCHLIGHT_MAINTENANCE_CONSUMER` | Stable unique Consumer per managed maintenance replica. Omit for a random identity | searchlight-maintain and shared maintenance hosts | optional | Hitch identifier | — | `worker` | false |
| `SEARCHLIGHT_MAINTAIN_ONCE` | Run a single maintenance pass and exit | searchlight-maintain | optional | true or false | `false` | `true` | false |
| `SEARCHLIGHT_METRICS_LISTEN_ADDR` | Worker HTTPS metrics address. Omit to disable this listener | continuous searchlight-maintain | optional | host:port | — | `127.0.0.1:9101` | false |
| `SEARCHLIGHT_REBUILD_SOURCE` | Source index registration with an explicit epoch | searchlight-rebuild | required | JSON object | — | `{"name":"articles","namespace":"main","fields":["body"],"epoch":"1234567890abcdef1234567890abcdef"}` | false |

<!-- schema:end -->

## Operational details

- Run `searchlight-init` with the same index registrations as the Server. An omitted partition count means one. Use sorted, unique fields. Each registration requires `namespace` and `name`. Use unique names and unique explicit epochs within a Namespace. Only a Namespace selects a Keyspace. For example, `main` selects `searchlight.main`.
- Keep the same cursor key on every Server. Rotation invalidates previous cursors. The admission budget reserves 48 MiB per Search, 384 MiB per Write and 16 MiB per other call. Process memory can exceed this budget.
- Continuous `searchlight-maintain` uses incoming TLS settings only when its metrics listener is enabled. A single pass ignores the metrics address and incoming TLS settings.
- Run `searchlight-rebuild` with exactly one destination index and a source with the same Namespace and name. Require distinct explicit epochs. Each epoch is 32 lowercase hexadecimal digits.
