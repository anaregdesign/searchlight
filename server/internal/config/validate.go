package config

import (
	"errors"

	"github.com/anaregdesign/searchlight/sdks/go/direct"
)

// Validate both histories before even connecting to Hitch. Opening a fresh
// destination can persist its manifest, so a late epoch check is unsafe.
func (c Config) validate() error {
	if c.Command != Rebuild {
		return nil
	}
	if len(c.Indexes) != 1 {
		return errors.New("one rebuild destination required")
	}
	return direct.ValidateRebuild(c.RebuildSource, c.Indexes[0])
}
