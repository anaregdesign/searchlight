package direct

import (
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
)

// Rebuild copies a frozen index, including delete versions. After verification it switches
// the active epoch inside the same Namespace. The operator must fence both histories throughout.
func Rebuild(ctx context.Context, client *sdk.Client, src, dest Index) error {
	if err := ValidateRebuild(src, dest); err != nil {
		return err
	}
	if client == nil {
		return errors.New("missing Hitch client")
	}
	space, e := client.Keyspace(index.Keyspace(src.Namespace))
	if e != nil {
		return e
	}
	from, _ := src.config()
	to, _ := dest.config()
	return store.Rebuild(ctx, space, from, to, func(ctx context.Context, s, t *store.Store) error { return copyFrozen(ctx, s, t) })
}

type inventory interface {
	Walk(context.Context, func(index.Document) error) error
	Get(context.Context, string) (index.Document, error)
}

type destination interface {
	inventory
	Write(context.Context, []index.Document) error
	Maintain(context.Context) error
}

// A resume can only contain exact copies of current source records. A stale
// version, conflicting payload or extra tombstone means a different history.
func checkSubset(ctx context.Context, source, target inventory) (uint64, error) {
	var checked uint64
	err := target.Walk(ctx, func(d index.Document) error {
		old, err := source.Get(ctx, d.ID)
		if err != nil {
			return err
		}
		if old.Version != d.Version || old.Deleted != d.Deleted || !maps.Equal(old.Fields, d.Fields) {
			return index.ErrCorrupt
		}
		checked++
		return nil
	})
	return checked, err
}

func copyFrozen(ctx context.Context, source inventory, target destination) error {
	if _, err := checkSubset(ctx, source, target); err != nil {
		return fmt.Errorf("existing destination does not match frozen source: %w", err)
	}
	batch := make([]index.Document, 0, 32)
	batches := 0
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if e := target.Write(ctx, batch); e != nil {
			return e
		}
		batch = batch[:0]
		batches++
		if batches%8 == 0 {
			return target.Maintain(ctx)
		}
		return nil
	}
	var total uint64
	e := source.Walk(ctx, func(d index.Document) error {
		total++
		batch = append(batch, d)
		if len(batch) == cap(batch) {
			return flush()
		}
		return nil
	})
	if e != nil {
		return e
	}
	if e = flush(); e != nil {
		return e
	}
	if e = target.Maintain(ctx); e != nil {
		return e
	}
	checked, e := checkSubset(ctx, source, target)
	if e != nil {
		return e
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	if checked != total {
		return index.ErrCorrupt
	}

	return nil
}

// ValidateRebuild checks both histories before the destination can be created.
func ValidateRebuild(src, dest Index) error {
	if src.Name != dest.Name || src.Namespace != dest.Namespace || src.Epoch == "" || dest.Epoch == "" || src.Epoch == dest.Epoch {
		return errors.New("rebuild requires the same Namespace and index name and two explicit, distinct epochs")
	}
	if _, err := src.config(); err != nil {
		return fmt.Errorf("invalid rebuild source: %w", err)
	}
	_, err := dest.config()
	return err
}
