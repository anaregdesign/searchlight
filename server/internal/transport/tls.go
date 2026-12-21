// Package transport opens the same TLS and Hitch connections for every command.
package transport

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/server/internal/config"
)

func Roots(file string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("no CA certificates")
	}
	return pool, nil
}

func credentials(files config.TLSFiles) (tls.Certificate, *x509.CertPool, error) {
	pool, err := Roots(files.CA)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	cert, err := tls.LoadX509KeyPair(files.Certificate, files.Key)
	return cert, pool, err
}

func ConnectHitch(c config.Hitch) (*sdk.Client, error) {
	cert, ca, err := credentials(c.TLS)
	if err != nil {
		return nil, err
	}
	auth := sdk.Credentials{Certificate: cert, RootCAs: ca}
	switch c.Mode {
	case config.Direct:
		return sdk.NewDirectClient(sdk.DirectConfig{Credentials: auth, SeedStores: c.Seeds})
	case config.Gateway:
		return sdk.NewGatewayClient(sdk.GatewayConfig{Credentials: auth, Endpoint: c.Endpoint})
	default:
		return nil, errors.New("invalid Hitch mode")
	}
}

func ListenerTLS(files config.TLSFiles, auth tls.ClientAuthType) (*tls.Config, error) {
	cert, ca, err := credentials(files)
	if err != nil {
		return nil, err
	}
	return &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: auth, ClientCAs: ca, Certificates: []tls.Certificate{cert}}, nil
}
