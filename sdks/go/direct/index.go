package direct

import (
	"encoding/hex"
	"errors"
	"slices"

	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/identity"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Index binds an index name to its explicit Namespace and its caller grants.
// Epoch is optional for serving. A nonempty value must be 16 bytes in lowercase hex.
type Index struct {
	Name       string   `json:"name"`
	Namespace  string   `json:"namespace"`
	Epoch      string   `json:"epoch"`
	Fields     []string `json:"fields"`
	Partitions int      `json:"partitions"`
	Readers    []string `json:"readers"`
	Writers    []string `json:"writers"`
	// MaintenanceEvents requires the Namespace maintenance Topic and Group. It
	// affects notification delivery only and is absent from the manifest.
	MaintenanceEvents bool `json:"maintenance_events,omitempty"`
}

func validGrants(uris []string) bool {
	seen := make(map[string]bool)
	for _, id := range uris {
		if !identity.Valid(id) || seen[id] {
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
	if !index.ValidNamespace(r.Namespace) || !validGrants(r.Readers) || !validGrants(r.Writers) {
		return c, index.ErrInvalid
	}
	return c, index.ValidateConfig(c)
}

// ValidateIndexes checks logical destinations before any storage call.
func ValidateIndexes(regs []Index) error {
	if len(regs) == 0 {
		return errors.New("at least one index is required")
	}
	names := map[string]bool{}
	epochs := map[[2]string]bool{}
	for _, r := range regs {
		key := r.qualified()
		if _, err := r.config(); err != nil || names[key] {
			return errors.New("invalid registration or duplicate index within Namespace")
		}
		names[key] = true
		if r.Epoch != "" {
			pair := [2]string{r.Namespace, r.Epoch}
			if epochs[pair] {
				return errors.New("duplicate epoch within Namespace")
			}
			epochs[pair] = true
		}
	}
	return nil
}

func (r Index) qualified() string { return index.Qualified(r.Namespace, r.Name) }

// Keyspaces returns the sorted, unique reservations of validated registrations.
func Keyspaces(regs []Index) []string {
	if ValidateIndexes(regs) != nil {
		return nil
	}
	names := make([]string, len(regs))
	for i, r := range regs {
		names[i] = index.Keyspace(r.Namespace)
	}
	slices.Sort(names)
	return slices.Compact(names)
}
