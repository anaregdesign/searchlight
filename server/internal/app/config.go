// Package app assembles the Server and offline commands from environment and mounted files.
package app

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/server/internal/api"
	"github.com/anaregdesign/searchlight/server/internal/index"
)

type registration struct {
	Name       string   `json:"name"`
	Keyspace   string   `json:"keyspace"`
	Epoch      string   `json:"epoch"`
	Fields     []string `json:"fields"`
	Partitions int      `json:"partitions"`
	Readers    []string `json:"readers"`
	Writers    []string `json:"writers"`
}

func env(name string) string { return os.Getenv("SEARCHLIGHT_" + name) }

func parse(raw string, target any) error {
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(target); err != nil {
		return errors.New("invalid configuration JSON")
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected trailing content")
	}
	return nil
}

func validGrants(uris []string) bool {
	seen := make(map[string]bool)
	for _, id := range uris {
		u, err := url.Parse(id)
		if err != nil || u.Host == "" || u.Scheme == "" || u.User != nil || strings.ContainsAny(id, "*?#") || u.String() != id || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (r registration) config() (index.Config, error) {
	c := index.Config{Name: r.Name, Partitions: r.Partitions, Fields: r.Fields}
	if c.Partitions == 0 {
		c.Partitions = 1
	}
	if r.Epoch != "" {
		epoch, err := hex.DecodeString(r.Epoch)
		if err != nil || hex.EncodeToString(epoch) != r.Epoch {
			return c, index.ErrInvalid
		}
		c.Epoch = epoch
	}
	if !sdk.ValidKeyspace(r.Keyspace) || !validGrants(r.Readers) || !validGrants(r.Writers) {
		return c, index.ErrInvalid
	}
	return c, index.ValidateConfig(c)
}

func registrations() ([]registration, error) {
	var regs []registration
	if err := parse(env("INDEXES"), &regs); err != nil || len(regs) == 0 {
		return nil, errors.New("SEARCHLIGHT_INDEXES must contain at least one index")
	}
	names, spaces := map[string]bool{}, map[string]bool{}
	for _, r := range regs {
		if _, e := r.config(); e != nil || names[r.Name] || spaces[r.Keyspace] {
			return nil, errors.New("invalid index definition, duplicate name or shared Keyspace")
		}
		names[r.Name], spaces[r.Keyspace] = true, true
	}
	return regs, nil
}

func roots(name string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(env(name))
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("no CA certificates")
	}
	return pool, nil
}

func connectHitch() (*sdk.Client, error) {
	ca, err := roots("HITCH_CA_FILE")
	if err != nil {
		return nil, err
	}
	cert, err := tls.LoadX509KeyPair(env("HITCH_CERT_FILE"), env("HITCH_KEY_FILE"))
	if err != nil {
		return nil, err
	}
	auth := sdk.Credentials{Certificate: cert, RootCAs: ca}
	switch env("HITCH_MODE") {
	case "direct":
		var seeds []string
		if env("HITCH_ENDPOINT") != "" || parse(env("HITCH_SEEDS"), &seeds) != nil || len(seeds) != 3 {
			return nil, errors.New("direct requires three ordered seed origins only")
		}
		c := sdk.DirectConfig{Credentials: auth}
		for i, s := range seeds {
			if slices.Contains(seeds[:i], s) {
				return nil, errors.New("repeated seed")
			}
			c.SeedStores = append(c.SeedStores, sdk.SeedStore{StoreID: uint64(i + 1), Origin: s})
		}
		return sdk.NewDirectClient(c)
	case "gateway":
		if env("HITCH_SEEDS") != "" || env("HITCH_ENDPOINT") == "" {
			return nil, errors.New("gateway requires one endpoint only")
		}
		return sdk.NewGatewayClient(sdk.GatewayConfig{Credentials: auth, Endpoint: env("HITCH_ENDPOINT")})
	}
	return nil, errors.New("set SEARCHLIGHT_HITCH_MODE to direct or gateway")
}

func limits() (api.Limits, error) {
	l := api.Defaults()
	for key, field := range map[string]*int{"MAX_SEARCH": &l.Search, "MAX_WRITE": &l.Write, "MAX_OTHER": &l.Other} {
		if raw := env(key); raw != "" {
			n, e := strconv.Atoi(raw)
			if e != nil || n < 1 || n > 1024 {
				return l, fmt.Errorf("invalid SEARCHLIGHT_%s", key)
			}
			*field = n
		}
	}
	if raw := env("WORKING_BYTES"); raw != "" {
		n, e := strconv.ParseInt(raw, 10, 64)
		if e != nil || n < 384<<20 {
			return l, errors.New("working budget must allow at least one Write")
		}
		l.WorkingBytes = n
	}
	if raw := env("RPC_TIMEOUT"); raw != "" {
		t, e := time.ParseDuration(raw)
		if e != nil || t < time.Millisecond || t > 10*time.Minute {
			return l, errors.New("invalid RPC timeout")
		}
		l.Timeout = t
	}
	return l, nil
}
