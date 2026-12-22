package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/anaregdesign/searchlight/sdks/go/direct"
)

func TestRegistration(t *testing.T) {
	ok := `{"name":"articles","namespace":"main","fields":["body","title"],"writers":["spiffe://fixture/app"]}`
	for _, bad := range []string{ok + "," + ok,
		strings.Replace(ok, "namespace", "keyspace", 1),
		strings.Replace(ok, "writers", `keyspace":"searchlight.main","writers`, 1),
		strings.Replace(ok, "main", "searchlight.main", 1), strings.Replace(ok, "body", "title", 1), strings.Replace(ok, "app", "*", 1), strings.Replace(ok, "fields", "field", 1), strings.Replace(ok, "main", "", 1), strings.Replace(ok, "writers", `partitions":3,"writers`, 1)} {
		if _, err := registrations("[" + bad + "]"); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	r, err := registrations("[" + ok + "]")
	if err != nil {
		t.Fatal(err)
	}
	if len(r) != 1 || r[0].Name != "articles" {
		t.Fatal(r)
	}
}

func TestRebuildRequiresDistinctExplicitHistories(t *testing.T) {
	source := direct.Index{Name: "articles", Namespace: "main", Epoch: strings.Repeat("a", 32), Fields: []string{"body"}}
	target := direct.Index{Name: "articles", Namespace: "main", Epoch: strings.Repeat("b", 32), Fields: []string{"body"}}
	for _, test := range []struct {
		name   string
		change func(*direct.Index, *direct.Index)
	}{
		{"valid", nil},
		{"unbound source", func(s, d *direct.Index) { s.Epoch = "" }},
		{"unbound target", func(s, d *direct.Index) { d.Epoch = "" }},
		{"same epoch", func(s, d *direct.Index) { d.Epoch = s.Epoch }},
		{"invalid source", func(s, d *direct.Index) { s.Epoch = "abc" }},
		{"invalid target", func(s, d *direct.Index) { d.Epoch = strings.Repeat("B", 32) }},
		{"different Namespace", func(s, d *direct.Index) { d.Namespace = "different" }},
		{"different index", func(s, d *direct.Index) { s.Name = "other" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			s, d := source, target
			if test.change != nil {
				test.change(&s, &d)
			}
			body, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			dest, err := json.Marshal([]direct.Index{d})
			if err != nil {
				t.Fatal(err)
			}
			values := settings()
			values[rebuildSource.name] = string(body)
			values[indexes.name] = string(dest)
			if _, err := Load(Rebuild, values.lookup); (err != nil) != (test.change != nil) {
				t.Fatalf("unexpected validation result %v", err)
			}
		})
	}
}

func TestRebuildRequiresOneDestination(t *testing.T) {
	values := settings()
	values[indexes.name] = `[{"name":"articles","namespace":"main","fields":["body"],"epoch":"0123456789abcdef0123456789abcdef"},{"name":"other","namespace":"second","fields":["body"]}]`
	values[rebuildSource.name] = `{"name":"articles","namespace":"main","fields":["body"],"epoch":"123456789abcdef0123456789abcdef0"}`
	if _, err := Load(Rebuild, values.lookup); err == nil || !strings.Contains(err.Error(), "one rebuild destination") {
		t.Fatalf("failed to reject multiple rebuild destinations: %v", err)
	}
}

type snapshot map[string]string

func (s snapshot) lookup(name string) (string, bool) {
	value, ok := s[name]
	return value, ok
}

func settings() snapshot {
	return snapshot{
		"SEARCHLIGHT_INDEXES":         `[{"name":"articles","namespace":"main","fields":["body"]}]`,
		"SEARCHLIGHT_HITCH_MODE":      "direct",
		"SEARCHLIGHT_HITCH_SEEDS":     "3=https://c:8443,1=https://a:8443,2=https://b:8443",
		"SEARCHLIGHT_HITCH_CERT_FILE": "coordinator.pem",
		"SEARCHLIGHT_HITCH_KEY_FILE":  "coordinator.key",
		"SEARCHLIGHT_HITCH_CA_FILE":   "ca.pem",
	}
}

func serverSettings() snapshot {
	values := settings()
	values["SEARCHLIGHT_TLS_CERT_FILE"] = "server.pem"
	values["SEARCHLIGHT_TLS_KEY_FILE"] = "server.key"
	values["SEARCHLIGHT_TLS_CLIENT_CA_FILE"] = "clients.pem"
	values["SEARCHLIGHT_CURSOR_KEY_FILE"] = "cursor.key"
	return values
}

func TestCommandScopes(t *testing.T) {
	values := settings()
	values["SEARCHLIGHT_MAX_WRITE"] = ""
	values["SEARCHLIGHT_REBUILD_SOURCE"] = "invalid"
	values["SEARCHLIGHT_TLS_KEY_FILE"] = ""
	values["SEARCHLIGHT_METRICS_LISTEN_ADDR"] = ""
	values["SEARCHLIGHT_MAINTAIN_ONCE"] = "true"
	for _, command := range []string{Initialize, Maintain} {
		cfg, err := Load(command, values.lookup)
		if err != nil || cfg.Address != "" || cfg.MaintainOnce != (command == Maintain) {
			t.Fatalf("%s read settings outside its scope: %v", command, err)
		}
	}
	if _, err := Load("unknown", values.lookup); err == nil {
		t.Fatal("accepted unknown command")
	}
	if _, err := Load(Rebuild, values.lookup); err == nil {
		t.Fatal("ignored invalid source")
	}
	delete(values, maintainOnce.name)
	if _, err := Load(Maintain, values.lookup); err == nil {
		t.Fatal("accepted empty metrics address for continuous maintenance")
	}
	delete(values, metricsAddr.name)
	if _, err := Load(Maintain, values.lookup); err != nil {
		t.Fatalf("TLS required without a listener: %v", err)
	}
	values[metricsAddr.name] = "127.0.0.1:8081"
	if _, err := Load(Maintain, values.lookup); err == nil {
		t.Fatal("accepted a listener without TLS")
	}
	values = serverSettings()
	values[metricsAddr.name] = "127.0.0.1:8081"
	values[metricsReaders.name] = `["spiffe://example.org/metrics"]`
	delete(values, cursorKey.name)
	cfg, err := Load(Maintain, values.lookup)
	if err != nil || cfg.Address != values[metricsAddr.name] || cfg.TLS.Key != "server.key" || len(cfg.MetricsReaders) != 1 {
		t.Fatalf("bad metrics config: %v", err)
	}
	values[maintainOnce.name] = "1"
	if _, err := Load(Maintain, values.lookup); err == nil {
		t.Fatal("accepted noncanonical boolean")
	}
}

func loadStandalone(lookup Lookup) (Config, error) {
	cfg, err := Load(Server, lookup)
	if err != nil {
		return Config{}, err
	}
	cfg.Address, cfg.HealthAddress, _, err = LoadListener(lookup)
	return cfg, err
}

func TestServerConfig(t *testing.T) {
	values := serverSettings()
	cfg, err := loadStandalone(values.lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Address != ":8080" || cfg.Limits != direct.DefaultLimits() || len(cfg.Hitch.Seeds) != 3 || cfg.Hitch.Seeds[0].StoreID != 3 || cfg.Hitch.Seeds[0].Origin != "https://c:8443" {
		t.Fatal("lost defaults or explicit Store ID")
	}
	values["WHISTLE_HITCH_MODE"] = ""
	values["FLASHLIGHT_HITCH_ENDPOINT"] = "https://other:443"
	again, err := loadStandalone(values.lookup)
	if err != nil || !reflect.DeepEqual(again, cfg) {
		t.Fatal("another product changed the Server configuration")
	}
	for key := range serverSettings() {
		s := serverSettings()
		delete(s, key)
		if _, err := loadStandalone(s.lookup); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("missing %s: %v", key, err)
		}
	}
	values[hitchMode.name] = "gateway"
	values[hitchEndpoint.name] = "https://gateway:8443"
	delete(values, hitchSeeds.name)
	values[listenAddr.name] = "127.0.0.1:8443"
	values[maxWrite.name], values[maxOther.name], values[maxSearch.name] = "1024", "3", "1"
	values[workingBytes.name], values[rpcTimeout.name] = "402653184", "1ms"
	cfg, err = loadStandalone(values.lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Hitch.Mode != Gateway || cfg.Hitch.Endpoint != values[hitchEndpoint.name] || cfg.Address != values[listenAddr.name] ||
		cfg.Limits != (direct.Limits{Search: 1, Write: 1024, Other: 3, WorkingBytes: 384 << 20, Timeout: time.Millisecond}) {
		t.Fatal("failed to load gateway or admission settings")
	}
}

func TestServerRejectsInvalidValues(t *testing.T) {
	for name, invalid := range map[string][]string{
		hitchSeeds.name:     {`["https://a:8443","https://b:8443","https://c:8443"]`},
		hitchEndpoint.name:  {"", "https://edge:8443"},
		maxWrite.name:       {"", "0", "1025"},
		maxOther.name:       {"-1"},
		maxSearch.name:      {"  "},
		workingBytes.name:   {"402653183", "1GiB"},
		rpcTimeout.name:     {"999us", "601s", ""},
		tlsKey.name:         {" "},
		metricsReaders.name: {"null", "{}", "[] []"},
		healthAddr.name:     {"", "localhost", "a:65536", "a:0"},
		listenAddr.name:     {"", "localhost", "a:65536", "a:0"},
	} {
		for _, raw := range invalid {
			values := serverSettings()
			values[name] = raw
			if _, err := loadStandalone(values.lookup); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("missing diagnostic for %s (%q): %v", name, raw, err)
			}
		}
	}
}

func TestRebuildExamples(t *testing.T) {
	values := serverSettings()
	values[indexes.name] = indexes.example
	values[rebuildSource.name] = rebuildSource.example
	if _, err := Load(Rebuild, values.lookup); err != nil {
		t.Fatal(err)
	}
}
