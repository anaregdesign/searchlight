// Package store persists Searchlight's index through the public Hitch SDK.
package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"hash/fnv"
	"math"
)

const (
	format      = 1
	maxControl  = 8 << 10
	targetBlock = 32 << 10
	maxBlock    = 64 << 10
	maxGroup    = 48
	maxRuns     = 32
	maxInline   = 256
	maxDepth    = 32

	headTag      = 0x10
	allocatorTag = 0x11
	stageTag     = 0x12
	blockTag     = 0x20

	directory = 1
	lexicon   = 2
	postings  = 3
	documents = 4
)

var manifestKey = []byte{0, 1}

func partition(id string, count int) byte {
	h := fnv.New64a()
	h.Write([]byte(id))
	return byte(h.Sum64()%uint64(count)) + 1
}

func stageKey(p byte, run uint64) []byte {
	return binary.BigEndian.AppendUint64([]byte{p, stageTag}, run)
}

func blockPrefix(p byte, run uint64) []byte {
	return binary.BigEndian.AppendUint64([]byte{p, blockTag}, run)
}

func prefixEnd(key []byte) []byte {
	end := bytes.Clone(key)
	for i := len(key) - 1; i >= 0; i-- {
		if end[i] != 0xff {
			end[i]++
			return end[:i+1]
		}
	}
	return nil
}

// All variable lengths are checked before conversion to int or allocation.
// A malformed value poisons the decoder. A successful parse consumes it all.
type decoder struct {
	b   []byte
	bad bool
}

func (d *decoder) take(n uint64) []byte {
	if d.bad || n > uint64(len(d.b)) {
		d.bad = true
		return nil
	}
	b := d.b[:n]
	d.b = d.b[n:]
	return b
}

func (d *decoder) tag() byte {
	if b := d.take(1); b != nil {
		return b[0]
	}
	return 0
}

func (d *decoder) number() uint64 {
	num, n := binary.Uvarint(d.b)
	if d.bad || n <= 0 || n > 1 && d.b[n-1] == 0 {
		d.bad = true
		return 0
	}
	d.b = d.b[n:]
	return num
}

func (d *decoder) count(limit int) int {
	n := d.number()
	if n > uint64(limit) {
		d.bad = true
		return 0
	}
	return int(n)
}

func (d *decoder) data(maxLen int) []byte { return d.take(uint64(d.count(maxLen))) }
func (d *decoder) done() bool             { return !d.bad && len(d.b) == 0 }

func putData(dst, v []byte) []byte {
	return append(binary.AppendUvarint(dst, uint64(len(v))), v...)
}

type ref struct {
	kind    byte
	ordinal uint32
	digest  [sha256.Size]byte
}

func (r ref) key(p byte, run uint64) []byte {
	return binary.BigEndian.AppendUint32(append(blockPrefix(p, run), r.kind), r.ordinal)
}

func (r ref) appendTo(dst []byte) []byte {
	dst = binary.BigEndian.AppendUint32(append(dst, r.kind), r.ordinal)
	return append(dst, r.digest[:]...)
}

func (d *decoder) reference(leaf byte, empty bool) ref {
	b := d.take(37)
	if d.bad {
		return ref{}
	}
	r := ref{b[0], binary.BigEndian.Uint32(b[1:]), [32]byte(b[5:])}
	if r.kind != directory && r.kind != leaf && !(empty && r == (ref{})) {
		d.bad = true
	}
	return r
}

type descriptor struct {
	run, first, last uint64
	terms, docs      ref
}

func (r descriptor) appendTo(dst []byte) []byte {
	for _, n := range []uint64{r.run, r.first, r.last} {
		dst = binary.BigEndian.AppendUint64(dst, n)
	}
	return r.docs.appendTo(r.terms.appendTo(dst))
}

func (d *decoder) descriptor() descriptor {
	b := d.take(24)
	if d.bad {
		return descriptor{}
	}
	r := descriptor{
		run:   binary.BigEndian.Uint64(b),
		first: binary.BigEndian.Uint64(b[8:]),
		last:  binary.BigEndian.Uint64(b[16:]),
		terms: d.reference(lexicon, true), docs: d.reference(documents, false),
	}
	if r.run == 0 || r.first == 0 || r.first > r.last {
		d.bad = true
	}
	return r
}

type head struct {
	p                           byte
	rev                         []byte
	gen, live, length, retained uint64
	runs                        []descriptor
}

func (h head) key() []byte { return []byte{h.p, headTag} }
func (h head) encode() []byte {
	b := []byte{format, headTag, h.p}
	for _, n := range []uint64{h.gen, h.live, h.length, h.retained, uint64(len(h.runs))} {
		b = binary.AppendUvarint(b, n)
	}
	for _, r := range h.runs {
		b = r.appendTo(b)
	}
	return b
}

func decodeHead(p byte, rev, b []byte) (head, error) {
	d := decoder{b: b}
	if len(b) > maxControl || len(rev) == 0 || d.tag() != format || d.tag() != headTag || d.tag() != p {
		return head{}, corrupt
	}
	h := head{p: p, rev: rev, gen: d.number(), live: d.number(), length: d.number(), retained: d.number()}
	count := d.count(maxRuns)
	seen := make(map[uint64]bool, count)
	var last uint64
	for range count {
		r := d.descriptor()
		if d.bad || seen[r.run] || r.first-1 != last {
			return head{}, corrupt
		}
		seen[r.run] = true
		h.runs = append(h.runs, r)
		last = r.last
	}
	if !d.done() || last != h.gen || h.retained > math.MaxUint32 || h.live > h.retained ||
		h.length > 8192*h.live || (h.gen == 0) != (h.retained == 0) {
		return head{}, corrupt
	}
	return h, nil
}

const (
	building byte = 1 + iota
	sealed
	published
	retired
)

type stage struct {
	state    byte
	progress uint64
	desc     descriptor
}

func (s stage) encode() []byte {
	b := binary.AppendUvarint([]byte{format, stageTag, s.state}, s.progress)
	if s.state == building || s.state == retired {
		return b
	}
	return s.desc.appendTo(b)
}

func decodeStage(b []byte) (stage, error) {
	d := decoder{b: b}
	if len(b) > maxControl || d.tag() != format || d.tag() != stageTag {
		return stage{}, corrupt
	}
	s := stage{state: d.tag(), progress: d.number()}
	switch s.state {
	case sealed, published:
		s.desc = d.descriptor()
		if s.progress == 0 {
			return stage{}, corrupt
		}
	case building, retired:
	default:
		return stage{}, corrupt
	}
	if !d.done() {
		return stage{}, corrupt
	}
	return s, nil
}
