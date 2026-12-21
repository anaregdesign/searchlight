package store

import (
	"errors"

	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Materialize only the final page. Reading through these captured heads is
// essential: a later Get may see a new version or a deletion.
func (v *view) project(heads []head, names []string, page *index.Page) error {
	if len(names) == 0 || len(page.Hits) == 0 {
		return nil
	}
	return v.s.metrics.phase("search_project", func() error {
		// Group the newest roots of the partitions actually represented
		// in the page. Older roots and nonmatching leaves stay on demand.
		var used [16]bool
		var roots []location
		for _, hit := range page.Hits {
			p := partition(hit.ID, v.s.cfg.Partitions)
			if used[p-1] {
				continue
			}
			used[p-1] = true
			h := heads[p-1]
			if len(h.runs) == 0 {
				return corrupt
			}
			r := h.runs[len(h.runs)-1]
			if r.docs.kind != 0 {
				roots = append(roots, location{p, r.run, r.docs})
			}
		}
		if err := v.fetch(roots); err != nil {
			return err
		}
		fields := make([]map[string]string, len(page.Hits))
		for i, hit := range page.Hits {
			p := partition(hit.ID, v.s.cfg.Partitions)
			doc, err := v.get(heads[p-1], hit.ID)
			if errors.Is(err, index.ErrMissing) {
				return corrupt
			}
			if err != nil {
				return err
			}
			if doc.Deleted || doc.Version != hit.Version {
				return corrupt
			}
			fields[i] = make(map[string]string, len(names))
			for _, name := range names {
				if text, exists := doc.Fields[name]; exists {
					fields[i][name] = text
				}
			}
		}
		page.Fields = fields
		return nil
	})
}
