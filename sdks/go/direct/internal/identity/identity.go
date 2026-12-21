// Package identity binds a grant to a single verified client certificate URI.
package identity

import (
	"crypto/tls"
	"net/url"
	"strings"
)

func Valid(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.IsAbs() && u.Hostname() != "" && u.User == nil &&
		!strings.ContainsAny(raw, "*?#") && !strings.Contains(u.Path, "*") && u.String() == raw
}

// ClientIdentity ignores unverified peers and all HTTP headers.
func ClientIdentity(state *tls.ConnectionState) string {
	if state == nil || len(state.VerifiedChains) == 0 || len(state.VerifiedChains[0]) == 0 {
		return ""
	}
	leaf := state.VerifiedChains[0][0]
	if leaf == nil || len(leaf.URIs) != 1 || leaf.URIs[0] == nil {
		return ""
	}
	id := leaf.URIs[0].String()
	if !Valid(id) {
		return ""
	}
	return id
}
