package hosting

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/anaregdesign/searchlight/sdks/go/direct"
)

type snapshot map[string]string

func (s snapshot) lookup(name string) (string, bool) { v, ok := s[name]; return v, ok }

func settings() snapshot {
	return snapshot{
		"SEARCHLIGHT_HITCH_MODE":              "gateway",
		"SEARCHLIGHT_HITCH_ENDPOINT":          "https://gateway:8443",
		"SEARCHLIGHT_HITCH_KEY_FILE":          "key.pem",
		"SEARCHLIGHT_HITCH_CERT_FILE":         "cert.pem",
		"SEARCHLIGHT_HITCH_CA_FILE":           "hitch.pem",
		"SEARCHLIGHT_INDEXES":                 `[{"name":"articles","namespace":"main","fields":["body"]}]`,
		"SEARCHLIGHT_CURSOR_KEY_FILE":         "key.bin",
		"SEARCHLIGHT_TLS_CLIENT_CA_FILE":      "clients.pem",
		"SEARCHLIGHT_TLS_METRICS_CLIENT_URIS": `["spiffe://test/metrics"]`,
	}
}

func TestSharedListener(t *testing.T) {
	s := settings()
	cfg, err := Load(s.lookup)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClientCAFile() != "clients.pem" || !reflect.DeepEqual(cfg.MetricsReaders, []string{"spiffe://test/metrics"}) || !reflect.DeepEqual(cfg.Keyspaces(), []string{"searchlight.main"}) || cfg.Limits != direct.DefaultLimits() {
		t.Fatal("lost product settings")
	}
	for _, name := range []string{"SEARCHLIGHT_LISTEN_ADDR", "SEARCHLIGHT_TLS_CERT_FILE", "SEARCHLIGHT_TLS_KEY_FILE", "WHISTLE_HITCH_MODE", "FLASHLIGHT_TLS_METRICS_CLIENT_URIS"} {
		s[name] = ""
	}
	again, err := Load(s.lookup)
	if err != nil || !reflect.DeepEqual(again, cfg) {
		t.Fatalf("unrelated settings changed configuration: %v", err)
	}
	for key, value := range map[string]string{
		"SEARCHLIGHT_HITCH_SEEDS": "1=https://a:1,2=https://b:1,3=https://c:1",
		"SEARCHLIGHT_MAX_SEARCH":  "0", "SEARCHLIGHT_TLS_METRICS_CLIENT_URIS": " ",
		"SEARCHLIGHT_TLS_CLIENT_CA_FILE": "", "SEARCHLIGHT_RPC_TIMEOUT": "11m",
	} {
		bad := settings()
		bad[key] = value
		if _, err := Load(bad.lookup); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatalf("did not reject %s: %v", key, err)
		}
	}
	cfg.CursorKeyFile = filepath.Join(t.TempDir(), "short")
	if err := os.WriteFile(cfg.CursorKeyFile, make([]byte, 31), 0600); err != nil {
		t.Fatal(err)
	}
	if rt, err := Open(t.Context(), cfg); rt != nil || err == nil || !strings.Contains(err.Error(), "32 bytes") {
		t.Fatalf("31 byte cursor key: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if rt, err := Open(ctx, cfg); rt != nil || err != context.Canceled {
		t.Fatalf("canceled open: %v", err)
	}
}

// Each issuer signs the same URI. The shared listener trusts both while
// the product must accept only one. All certificates are ephemeral.
func issue(t *testing.T) (tls.Certificate, *x509.Certificate) {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test CA"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	must(err)
	root, err := x509.ParseCertificate(der)
	must(err)
	client, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(err)
	cert := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		URIs: []*url.URL{{Scheme: "spiffe", Host: "test", Path: "/reader"}}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	der, err = x509.CreateCertificate(rand.Reader, cert, root, &client.PublicKey, key)
	must(err)
	leaf, err := x509.ParseCertificate(der)
	must(err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: client, Leaf: leaf}, root
}

func TestProductTrust(t *testing.T) {
	good, root := issue(t)
	other, second := issue(t)
	roots := x509.NewCertPool()
	roots.AddCert(root)
	all := roots.Clone()
	all.AddCert(second)
	rt := &Runtime{roots: roots}
	server := httptest.NewUnstartedServer(rt.protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 {
			w.WriteHeader(401)
			return
		}
		w.WriteHeader(204)
	})))
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: all}
	server.StartTLS()
	defer server.Close()
	for _, tc := range []struct {
		pair tls.Certificate
		want int
	}{{good, 204}, {other, 401}} {
		tr := server.Client().Transport.(*http.Transport).Clone()
		tr.TLSClientConfig.Certificates = []tls.Certificate{tc.pair}
		client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
		res, err := client.Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		tr.CloseIdleConnections()
		if res.StatusCode != tc.want {
			t.Fatalf("same URI signed by different roots: got %d want %d", res.StatusCode, tc.want)
		}
	}
}
