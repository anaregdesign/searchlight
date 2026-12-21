package sdk

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOpenWithoutPreparsedLeaf(t *testing.T) {
	t.Setenv("GODEBUG", "x509keypairleaf=0")
	dir := t.TempDir()
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	for n := range 3 {
		signed, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: signed}), 0600); err != nil {
			t.Fatal(err)
		}
		client, err := Open("https://example.test", certFile, certFile, keyFile)
		if (err == nil) != (n == 1) {
			t.Fatalf("Open with %d URI SANs returned %v", n, err)
		}
		if client != nil {
			client.CloseIdleConnections()
		}
		template.URIs = append(template.URIs, &url.URL{Scheme: "spiffe", Host: "example.test", Path: "/client"})
	}
}

func TestNewClientOriginAndRedirects(t *testing.T) {
	h := &http.Client{}
	for _, origin := range []string{"http://example.test", "https://example.test:65536", "https://example.test/rpc", "https://example.test?debug", "https://user@example.test"} {
		if _, err := NewClient(h, origin); err == nil {
			t.Errorf("accepted %q", origin)
		}
	}
	client, err := NewClient(h, "https://example.test:8080/")
	if err != nil {
		t.Fatal(err)
	}
	defer client.CloseIdleConnections()
	if h.CheckRedirect != nil || client.http.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
		t.Fatal("redirect policy must apply only to the SDK client")
	}
}
