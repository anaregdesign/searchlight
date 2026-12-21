package index

import (
	"regexp"
	"slices"
	"unicode/utf8"
)

var (
	namespacePattern = regexp.MustCompile("^[a-z][a-z0-9-]{0,51}$")
	namePattern      = regexp.MustCompile("^[a-z][a-z0-9_-]{0,62}$")
	idPattern        = regexp.MustCompile("^[A-Za-z0-9._~-]+$")
)

func ValidNamespace(s string) bool     { return namespacePattern.MatchString(s) }
func Keyspace(namespace string) string { return "searchlight." + namespace }

// Neither component may contain a dot. This key is independent of the Hitch Keyspace.
func Qualified(namespace, name string) string { return namespace + "." + name }

func ValidName(s string) bool { return namePattern.MatchString(s) }

func ValidateID(id string) error {
	if len(id) > 128 {
		return ErrLimit
	}
	if !idPattern.MatchString(id) {
		return ErrInvalid
	}
	return nil
}

func ValidateConfig(c Config) error {
	if !ValidName(c.Name) || (len(c.Epoch) != 0 && len(c.Epoch) != 16) || len(c.Fields) == 0 || len(c.Fields) > 16 ||
		c.Partitions < 1 || c.Partitions > 16 || c.Partitions&(c.Partitions-1) != 0 {
		return ErrInvalid
	}
	for i, f := range c.Fields {
		if !ValidName(f) || (i > 0 && c.Fields[i-1] >= f) {
			return ErrInvalid
		}
	}
	return nil
}

// ValidateBatch validates the entire request before checking any prior version.
func ValidateBatch(c Config, docs []Document) error {
	if len(docs) == 0 {
		return ErrInvalid
	}
	if len(docs) > 32 {
		return ErrLimit
	}
	seen := make(map[string]bool, len(docs))
	for _, doc := range docs {
		if err := ValidateID(doc.ID); err != nil {
			return err
		}
		if doc.Version == 0 || seen[doc.ID] || doc.Deleted != (len(doc.Fields) == 0) {
			return ErrInvalid
		}
		seen[doc.ID] = true
		if len(doc.Fields) > 16 {
			return ErrLimit
		}
		total := 0
		for k, v := range doc.Fields {
			if !slices.Contains(c.Fields, k) || !utf8.ValidString(v) {
				return ErrInvalid
			}
			total += len(v)
			if total > 48<<10 {
				return ErrLimit
			}
		}
	}
	return nil
}

// ProjectedPageSize bounds the largest possible encoded response. Each hit
// contains at most 48 KiB of field text and less than 2 KiB of other data.
const ProjectedPageSize = 64

func ValidateProjection(schema, fields []string, limit int) error {
	if len(fields) == 0 {
		return nil
	}
	if len(fields) > 16 {
		return ErrLimit
	}
	if limit > ProjectedPageSize {
		return ErrInvalid
	}
	for i, name := range fields {
		if !slices.Contains(schema, name) || slices.Contains(fields[:i], name) {
			return ErrInvalid
		}
	}
	return nil
}
