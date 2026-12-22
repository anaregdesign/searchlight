package config

import (
	"errors"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct"
)

const (
	Server     = "searchlight"
	Initialize = "searchlight-init"
	Maintain   = "searchlight-maintain"
	Rebuild    = "searchlight-rebuild"
)

type TLSFiles struct {
	CA, Certificate, Key string
}

type Hitch struct {
	Mode     HitchMode
	Endpoint string
	Seeds    []hitch.SeedStore
	TLS      TLSFiles
}

// Config captures one command's settings. A worker without a listener does not
// need a TLS identity for serving metrics.
type Config struct {
	Command                string
	Hitch                  Hitch
	Indexes                []direct.Index
	RebuildSource          direct.Index
	MaintainOnce           bool
	MaintenanceConsumer    string
	Address, HealthAddress string
	TLS                    TLSFiles
	MetricsReaders         []string
	CursorKeyFile          string
	Limits                 direct.Limits
}

// LoadListener reads only the standalone Searchlight listener settings.
// Client trust and grants belong to the product on either listener.
func LoadListener(lookup Lookup) (string, string, TLSFiles, error) {
	env := &environment{lookup: lookup}
	address := read(env, listenAddr)
	files := TLSFiles{Certificate: read(env, tlsCert), Key: read(env, tlsKey)}
	return address, read(env, healthAddr), files, env.err
}

// Load checks one command's settings before accessing files, connecting to
// Hitch or opening a listener.
func Load(command string, lookup Lookup) (Config, error) {
	env := &environment{lookup: lookup}
	c := Config{Command: command}
	c.loadStorage(env)
	switch command {
	case Server:
		c.CursorKeyFile = read(env, cursorKey)
		c.Limits = direct.Limits{
			Search: read(env, maxSearch), Write: read(env, maxWrite), Other: read(env, maxOther),
			WorkingBytes: read(env, workingBytes), Timeout: read(env, rpcTimeout),
		}
	case Maintain:
		c.MaintenanceConsumer = read(env, maintenanceConsumer)
		c.MaintainOnce = read(env, maintainOnce)
		if !c.MaintainOnce {
			c.Address = read(env, metricsAddr)
			c.HealthAddress = read(env, healthAddr)
		}
	case Rebuild:
		c.RebuildSource = read(env, rebuildSource)
	case Initialize:
		// The initializer uses only the shared settings.
	default:
		return Config{}, errors.New("invalid command")
	}
	if c.Address != "" {
		c.TLS.Certificate, c.TLS.Key = read(env, tlsCert), read(env, tlsKey)
	}
	if command == Server || c.Address != "" {
		c.TLS.CA = read(env, tlsClientCA)
		c.MetricsReaders = read(env, metricsReaders)
	}
	if env.err != nil {
		return Config{}, env.err
	}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c *Config) loadStorage(env *environment) {
	route := readRoute(env)
	c.Hitch = Hitch{
		Mode: route.Mode, Seeds: route.Seeds, Endpoint: route.Endpoint,
		TLS: TLSFiles{CA: read(env, hitchCA), Certificate: read(env, hitchCert), Key: read(env, hitchKey)},
	}
	c.Indexes = read(env, indexes)
}

// MaintenanceConfig contains no listener, signal or one-shot policy.
type MaintenanceConfig struct {
	storage Config
}

func LoadMaintenance(lookup Lookup) (MaintenanceConfig, error) {
	if lookup == nil {
		return MaintenanceConfig{}, errors.New("missing maintenance settings lookup")
	}
	env := &environment{lookup: lookup}
	var c Config
	c.loadStorage(env)
	c.MaintenanceConsumer = read(env, maintenanceConsumer)
	if env.err != nil {
		return MaintenanceConfig{}, env.err
	}
	return ForMaintenance(c), nil
}

func ForMaintenance(c Config) MaintenanceConfig {
	return MaintenanceConfig{storage: Config{MaintenanceConsumer: c.MaintenanceConsumer, Indexes: c.Indexes, Hitch: c.Hitch, MetricsReaders: c.MetricsReaders}}
}

func Storage(c MaintenanceConfig) Config { return c.storage }

// Keyspaces returns the sorted, unique reservations of this worker.
func (c MaintenanceConfig) Keyspaces() []string { return direct.Keyspaces(c.storage.Indexes) }
