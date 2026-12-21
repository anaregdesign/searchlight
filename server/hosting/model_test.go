//go:build leandiff

package hosting

import (
	"crypto/tls"
	"crypto/x509"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestLeanHostingSettings(t *testing.T) {
	raw, err := os.ReadFile(os.Getenv("SEARCHLIGHT_HOSTING_TRACES"))
	if err != nil {
		t.Fatal(err)
	}
	valid, root := issue(t)
	foreign, other := issue(t)
	pool := x509.NewCertPool()
	pool.AddCert(root)
	var configs, trust int
	for _, row := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		f := strings.Fields(row)
		switch f[0] {
		case "config":
			configs++
			s := settings()
			for i, key := range []string{"SEARCHLIGHT_TLS_CLIENT_CA_FILE", "SEARCHLIGHT_TLS_METRICS_CLIENT_URIS"} {
				switch f[i+1] {
				case "missing":
					delete(s, key)
				case "invalid":
					s[key] = "{}"
				case "empty":
					s[key] = ""
				case "valid":
				default:
					t.Fatal(row)
				}
			}
			if f[3] == "true" {
				s["SEARCHLIGHT_LISTEN_ADDR"] = ":8080"
				s["SEARCHLIGHT_TLS_CERT_FILE"] = "cert"
				s["SEARCHLIGHT_TLS_KEY_FILE"] = "key"
			}
			cfg, err := Load(s.lookup)
			got := "reject"
			if err == nil {
				got = "deny"
				if len(cfg.MetricsReaders) > 0 {
					got = "grant"
				}
			}
			if got != f[4] {
				t.Fatalf("%s: got %s (%v)", row, got, err)
			}
		case "trust":
			trust++
			state := tls.ConnectionState{Version: tls.VersionTLS12}
			if f[1] == "true" {
				state.Version = tls.VersionTLS13
			}
			state.PeerCertificates = []*x509.Certificate{valid.Leaf, root}
			if f[3] == "false" {
				state.PeerCertificates = []*x509.Certificate{foreign.Leaf, other}
			}
			if f[2] == "true" {
				state.VerifiedChains = [][]*x509.Certificate{state.PeerCertificates}
			}
			if strconv.FormatBool(trusted(&state, pool)) != f[4] {
				t.Fatal(row)
			}
		}
	}
	if configs != 24 || trust != 8 {
		t.Fatalf("incomplete configuration/identity corpus: %d/%d", configs, trust)
	}
}
