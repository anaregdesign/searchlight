package direct

import (
	"encoding/hex"
	"errors"
	"net/url"
	"strings"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Index binds an index name to one dedicated Hitch Keyspace and its caller grants.
// Epoch is optional for serving. A nonempty value must be 16 bytes in lowercase hex.
type Index struct {
	Name       string   `json:"name"`
	Keyspace   string   `json:"keyspace"`
	Epoch      string   `json:"epoch"`
	Fields     []string `json:"fields"`
	Partitions int      `json:"partitions"`
	Readers    []string `json:"readers"`
	Writers    []string `json:"writers"`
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

func (r Index) config() (index.Config, error) {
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

// ValidateIndexes rejects duplicate names, shared Keyspaces and invalid grants.
func ValidateIndexes(regs []Index) error {
	if len(regs) == 0 {
		return errors.New("at least one index is required")
	}
	names, spaces := map[string]bool{}, map[string]bool{}
	for _, r := range regs {
		if _, e := r.config(); e != nil || names[r.Name] || spaces[r.Keyspace] {
			return errors.New("invalid index definition, duplicate name or shared Keyspace")
		}
		names[r.Name], spaces[r.Keyspace] = true, true
	}
	return nil
}
