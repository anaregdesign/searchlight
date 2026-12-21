// Package index defines the search contract independently of transport and persistence.
package index

import (
	"context"
	"errors"
)

var (
	ErrInvalid = errors.New("invalid input")
	ErrLimit   = errors.New("capacity exceeded")
	ErrStale   = errors.New("stale state")
	ErrExists  = errors.New("version already used")
	ErrMissing = errors.New("not found")
	ErrAborted = errors.New("concurrent changes")
	ErrCorrupt = errors.New("inconsistent index")
	ErrUnknown = errors.New("publication outcome unknown")
)

const Analyzer = "mixed-1"

type Config struct {
	ID         uint32
	Name       string
	Epoch      []byte
	Fields     []string
	Partitions int
}

type Document struct {
	ID      string
	Version uint64
	Deleted bool
	Fields  map[string]string
}

type Position struct {
	Field  uint8
	Offset uint16
}

// Terms use the ASCII kind byte followed by normalized text.
type Posting struct {
	ID        string
	Version   uint64
	Length    uint32
	Positions []Position
	Removed   bool
}

type Atom struct {
	Width int
	Terms []string
}

type Mode uint8

const (
	All Mode = iota
	Any
	Phrase
)

type Hit struct {
	ID      string
	Version uint64
	Score   uint64
}

type Query struct {
	ReturnFields []string
	Atoms        []Atom
	Mode         Mode
	Limit        int
	After        *Hit
	Generations  []uint64
}

type Page struct {
	// Fields parallels Hits when a projection is requested.
	Fields      []map[string]string
	Hits        []Hit
	More        bool
	Generations []uint64
}

type Backend interface {
	Config() Config
	Get(context.Context, string) (Document, error)
	Write(context.Context, []Document) error
	Search(context.Context, Query) (Page, error)
	Ready(context.Context) error
	Maintain(context.Context) error
}
