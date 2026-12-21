package store

import (
	"bytes"
	"encoding/binary"
	"math"
	"unicode/utf8"

	"github.com/anaregdesign/searchlight/server/internal/index"
)

func encodeDocument(names []string, doc index.Document) []byte {
	b := binary.AppendUvarint(nil, doc.Version)
	b = binary.AppendUvarint(b, uint64(len(doc.Fields)))
	for i, name := range names {
		if text, ok := doc.Fields[name]; ok {
			b = putData(append(b, byte(i)), []byte(text))
		}
	}
	return b
}

func (s *Store) document(id string, p byte, b []byte) (index.Document, error) {
	d := decoder{b: b}
	doc := index.Document{ID: id, Version: d.number()}
	count := d.count(len(s.cfg.Fields))
	doc.Deleted = count == 0
	if count != 0 {
		doc.Fields = make(map[string]string, count)
	}
	last := -1
	for range count {
		pos := int(d.tag())
		if pos <= last || pos >= len(s.cfg.Fields) {
			return index.Document{}, corrupt
		}
		doc.Fields[s.cfg.Fields[pos]] = string(d.data(48 << 10))
		last = pos
	}
	if !d.done() || partition(id, s.cfg.Partitions) != p || index.ValidateBatch(s.cfg, []index.Document{doc}) != nil {
		return index.Document{}, corrupt
	}
	return doc, nil
}

func encodePosting(post index.Posting) []byte {
	if post.Removed {
		return []byte{0}
	}
	b := binary.AppendUvarint(nil, post.Version)
	b = binary.AppendUvarint(b, uint64(post.Length))
	b = binary.AppendUvarint(b, uint64(len(post.Positions)))
	positions := post.Positions
	for len(positions) > 0 {
		field := positions[0].Field
		n := 1
		for n < len(positions) && positions[n].Field == field {
			n++
		}
		b = binary.AppendUvarint(append(b, field), uint64(n))
		last := uint16(0)
		for _, pos := range positions[:n] {
			b = binary.AppendUvarint(b, uint64(pos.Offset-last))
			last = pos.Offset
		}
		positions = positions[n:]
	}
	return b
}

func (s *Store) posting(id string, part byte, b []byte) (index.Posting, error) {
	if index.ValidateID(id) != nil || partition(id, s.cfg.Partitions) != part {
		return index.Posting{}, corrupt
	}
	d := decoder{b: b}
	p := index.Posting{ID: id, Version: d.number()}
	if p.Version == 0 && d.done() {
		p.Removed = true
		return p, nil
	}
	length := d.count(8192)
	freq := d.count(length)
	if p.Version == 0 || freq == 0 || freq > len(d.b) {
		return index.Posting{}, corrupt
	}
	p.Length = uint32(length)
	p.Positions = make([]index.Position, 0, freq)
	prev := -1
	for len(p.Positions) < freq {
		field := int(d.tag())
		n := d.count(freq - len(p.Positions))
		if field <= prev || field >= len(s.cfg.Fields) || n == 0 {
			return index.Posting{}, corrupt
		}
		offset := 0
		for j := range n {
			gap := d.count(length - 1)
			offset += gap
			if d.bad || offset >= length || j > 0 && gap == 0 {
				return index.Posting{}, corrupt
			}
			p.Positions = append(p.Positions, index.Position{Field: uint8(field), Offset: uint16(offset)})
		}
		prev = field
	}
	if !d.done() {
		return index.Posting{}, corrupt
	}
	return p, nil
}

func validTerm(term string) bool {
	return len(term) > 1 && len(term) <= 257 && (term[0] == 'B' || term[0] == 'U' || term[0] == 'W') && utf8.ValidString(term[1:])
}

// list contains an inline, prefix-compressed sequence or one tree reference.
type postingList struct {
	run    uint64
	delta  int64
	root   ref
	inline []byte
}

func decodeList(run uint64, b []byte) (postingList, error) {
	d := decoder{b: b}
	x := d.number()
	l := postingList{run: run, delta: int64(x>>1) ^ -int64(x&1)}
	if l.delta > math.MaxUint32 || l.delta < -math.MaxUint32 {
		return postingList{}, corrupt
	}
	switch d.tag() {
	case 0:
		l.inline = bytes.Clone(d.data(maxInline))
		if len(l.inline) == 0 {
			return postingList{}, corrupt
		}
		check := decoder{b: l.inline}
		var prev string
		for len(check.b) > 0 {
			prev, _ = check.row(prev)
			if check.bad || index.ValidateID(prev) != nil {
				return postingList{}, corrupt
			}
		}
	case 1:
		l.root = d.reference(postings, false)
	default:
		return postingList{}, corrupt
	}
	if !d.done() {
		return postingList{}, corrupt
	}
	return l, nil
}

func (l postingList) iter(v *view, p byte) (cursor, error) {
	c := v.tree(p, l.run, postings, l.root)
	c.inline = l.inline
	err := c.seek("", false)
	return c, err
}

func (w *treeWriter) finishList(delta int64) ([]byte, error) {
	if len(w.levels) == 0 {
		if delta != 0 {
			return nil, corrupt
		}
		return nil, nil // an empty prefix after dropping removals
	}
	b := binary.AppendVarint(nil, delta)
	if len(w.levels) == 1 && len(w.levels[0].body) <= maxInline {
		return putData(append(b, 0), w.levels[0].body), nil
	}
	ptr, e := w.finish()
	if e != nil {
		return nil, e
	}
	return ptr.appendTo(append(b, 1)), nil
}
