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
	Command        string
	Hitch          Hitch
	Indexes        []direct.Index
	RebuildSource  direct.Index
	MaintainOnce   bool
	Address        string
	TLS            TLSFiles
	MetricsReaders []string
	CursorKeyFile  string
	Limits         direct.Limits
}

// Load checks one command's settings before accessing files, connecting to
// Hitch or opening a listener.
func Load(command string, lookup Lookup) (Config, error) {
	env := &environment{lookup: lookup}
	c := Config{Command: command}
	route := readRoute(env)
	c.Hitch = Hitch{
		Mode: route.Mode, Seeds: route.Seeds, Endpoint: route.Endpoint,
		TLS: TLSFiles{CA: read(env, hitchCA), Certificate: read(env, hitchCert), Key: read(env, hitchKey)},
	}
	c.Indexes = read(env, indexes)
	switch command {
	case Server:
		c.Address = read(env, listenAddr)
		c.CursorKeyFile = read(env, cursorKey)
		c.Limits = direct.Limits{
			Search: read(env, maxSearch), Write: read(env, maxWrite), Other: read(env, maxOther),
			WorkingBytes: read(env, workingBytes), Timeout: read(env, rpcTimeout),
		}
	case Maintain:
		c.MaintainOnce = read(env, maintainOnce)
		if !c.MaintainOnce {
			c.Address = read(env, metricsAddr)
		}
	case Rebuild:
		c.RebuildSource = read(env, rebuildSource)
	case Initialize:
		// The initializer uses only the shared settings.
	default:
		return Config{}, errors.New("invalid command")
	}
	if c.Address != "" {
		c.TLS = TLSFiles{CA: read(env, tlsClientCA), Certificate: read(env, tlsCert), Key: read(env, tlsKey)}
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
