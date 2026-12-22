package config

import (
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct"
)

const productPrefix = "SEARCHLIGHT_"

// Scope describes which commands actually read a setting in Load.
const (
	allCommands = "all commands and shared hosts"
	serving     = "searchlight and shared hosts"
	clients     = "searchlight, shared hosts and continuous searchlight-maintain with metrics enabled"
	listeners   = "searchlight and continuous searchlight-maintain with metrics enabled"
)

var (
	hitchMode = declare(variable[HitchMode]{
		name: "SEARCHLIGHT_HITCH_MODE", meaning: "Hitch connection mode",
		format: "direct or gateway", example: "direct",
		scope: allCommands, rule: required, parse: parseHitchMode,
	})
	hitchSeeds = declare(variable[[]hitch.SeedStore]{
		name: "SEARCHLIGHT_HITCH_SEEDS", meaning: "Three Hitch Catalog voters with explicit Store IDs and ports",
		format: "comma-separated id=https://host:port", example: "1=https://a:8443,2=https://b:8443,3=https://c:8443",
		scope: allCommands, rule: inDirect, parse: seedStores,
	})
	hitchEndpoint = declare(variable[string]{
		name: "SEARCHLIGHT_HITCH_ENDPOINT", meaning: "Hitch Gateway origin",
		format: "HTTPS origin", example: "https://gateway:8443",
		scope: allCommands, rule: inGateway, parse: gatewayOrigin,
	})
	hitchCA = declare(variable[string]{
		name: "SEARCHLIGHT_HITCH_CA_FILE", meaning: "Hitch server CA bundle",
		format: "PEM file path", example: "/hitch/ca.pem",
		scope: allCommands, rule: required, parse: nonempty,
	})
	hitchCert = declare(variable[string]{
		name: "SEARCHLIGHT_HITCH_CERT_FILE", meaning: "Hitch coordinator or Gateway client certificate",
		format: "PEM file path", example: "/hitch/cert.pem",
		scope: allCommands, rule: required, parse: nonempty,
	})
	hitchKey = declare(variable[string]{
		name: "SEARCHLIGHT_HITCH_KEY_FILE", meaning: "Hitch client private key",
		format: "PEM file path", example: "/hitch/key.pem", sensitive: true,
		scope: allCommands, rule: required, parse: nonempty,
	})
	indexes = declare(variable[[]direct.Index]{
		name: "SEARCHLIGHT_INDEXES", meaning: "Index registrations with distinct names within each Namespace",
		format: "nonempty JSON array", example: `[{"name":"articles","namespace":"main","fields":["body"],"epoch":"234567890abcdef1234567890abcdef1"}]`,
		scope: allCommands, rule: required, parse: registrations,
	})
	healthAddr = declare(variable[string]{
		name: "SEARCHLIGHT_HEALTH_ADDR", meaning: "Private HTTP health listener. Omit to disable",
		format: "host:port", example: "127.0.0.1:8081",
		scope: "searchlight and continuous searchlight-maintain", rule: optional, parse: address,
	})
	listenAddr = declare(variable[string]{
		name: "SEARCHLIGHT_LISTEN_ADDR", meaning: "Server HTTPS listen address",
		format: "host:port", example: "127.0.0.1:8080",
		scope: Server, rule: optional, parse: address, fallback: ptr(":8080"),
	})
	cursorKey = declare(variable[string]{
		name: "SEARCHLIGHT_CURSOR_KEY_FILE", meaning: "Shared cursor key for all serving replicas",
		format: "file path to exactly 32 random bytes", example: "/cursor-key", sensitive: true,
		scope: serving, rule: required, parse: nonempty,
	})
	tlsCert = declare(variable[string]{
		name: "SEARCHLIGHT_TLS_CERT_FILE", meaning: "Server TLS certificate",
		format: "PEM file path", example: "/tls/cert.pem",
		scope: listeners, rule: required, parse: nonempty,
	})
	tlsKey = declare(variable[string]{
		name: "SEARCHLIGHT_TLS_KEY_FILE", meaning: "Server TLS private key",
		format: "PEM file path", example: "/tls/key.pem", sensitive: true,
		scope: listeners, rule: required, parse: nonempty,
	})
	tlsClientCA = declare(variable[string]{
		name: "SEARCHLIGHT_TLS_CLIENT_CA_FILE", meaning: "CA bundle for incoming client certificates",
		format: "PEM file path", example: "/tls/ca.pem",
		scope: clients, rule: required, parse: nonempty,
	})
	metricsReaders = declare(variable[[]string]{
		name: "SEARCHLIGHT_TLS_METRICS_CLIENT_URIS", meaning: "Exact client URI grants for /metrics. Omit to deny all",
		format: "JSON array", example: `["spiffe://example.org/metrics"]`,
		scope: clients, rule: optional, parse: grants,
	})
	maxSearch = declare(variable[int]{
		name: "SEARCHLIGHT_MAX_SEARCH", meaning: "Concurrent Search slots",
		format: "integer 1 to 1024", example: "8",
		scope: serving, rule: optional, parse: slots, fallback: ptr(direct.DefaultLimits().Search),
	})
	maxWrite = declare(variable[int]{
		name: "SEARCHLIGHT_MAX_WRITE", meaning: "Concurrent Write slots",
		format: "integer 1 to 1024", example: "1",
		scope: serving, rule: optional, parse: slots, fallback: ptr(direct.DefaultLimits().Write),
	})
	maxOther = declare(variable[int]{
		name: "SEARCHLIGHT_MAX_OTHER", meaning: "Concurrent slots for other RPCs",
		format: "integer 1 to 1024", example: "8",
		scope: serving, rule: optional, parse: slots, fallback: ptr(direct.DefaultLimits().Other),
	})
	workingBytes = declare(variable[int64]{
		name: "SEARCHLIGHT_WORKING_BYTES", meaning: "Per-Server admission budget in bytes",
		format: "integer of at least 402653184", example: "1073741824",
		scope: serving, rule: optional, parse: budget, fallback: ptr(direct.DefaultLimits().WorkingBytes),
	})
	rpcTimeout = declare(variable[time.Duration]{
		name: "SEARCHLIGHT_RPC_TIMEOUT", meaning: "RPC timeout subject to earlier request deadlines",
		format: "Go duration from 1ms to 10m", example: "30s",
		scope: serving, rule: optional, parse: timeout, fallback: ptr(direct.DefaultLimits().Timeout),
	})
	maintenanceConsumer = declare(variable[string]{
		name: "SEARCHLIGHT_MAINTENANCE_CONSUMER", meaning: "Stable unique Consumer per managed maintenance replica. Omit for a random identity",
		format: "Hitch identifier", example: "worker",
		scope: "searchlight-maintain and shared maintenance hosts", rule: optional, parse: consumer,
	})
	maintainOnce = declare(variable[bool]{
		name: "SEARCHLIGHT_MAINTAIN_ONCE", meaning: "Run a single maintenance pass and exit",
		format: "true or false", example: "true",
		scope: Maintain, rule: optional, parse: boolean, fallback: ptr(false),
	})
	metricsAddr = declare(variable[string]{
		name: "SEARCHLIGHT_METRICS_LISTEN_ADDR", meaning: "Worker HTTPS metrics address. Omit to disable this listener",
		format: "host:port", example: "127.0.0.1:9101",
		scope: "continuous searchlight-maintain", rule: optional, parse: address,
	})
	rebuildSource = declare(variable[direct.Index]{
		name: "SEARCHLIGHT_REBUILD_SOURCE", meaning: "Source index registration with an explicit epoch",
		format: "JSON object", example: `{"name":"articles","namespace":"main","fields":["body"],"epoch":"1234567890abcdef1234567890abcdef"}`,
		scope: Rebuild, rule: required, parse: decode[direct.Index],
	})
)
