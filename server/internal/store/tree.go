package store

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math"
	"slices"

	"github.com/anaregdesign/searchlight/server/internal/index"
)

// node is a single unfinished prefix-compressed block. At most one node
// per level is live, regardless of the number of keys already emitted.
type node struct {
	first, last string
	count       uint64
	body        []byte
}

func (n *node) add(key string, value []byte) (bool, error) {
	if key <= n.last {
		return false, corrupt
	}
	common := 0
	for common < len(key) && common < len(n.last) && n.last[common] == key[common] {
		common++
	}
	start := len(n.body)
	n.body = binary.AppendUvarint(n.body, uint64(common))
	n.body = putData(n.body, []byte(key[common:]))
	n.body = putData(n.body, value)
	// Format, 15-byte physical identity, count, payload size (<=3 bytes each).
	if start > 0 && len(n.body)+22 > targetBlock {
		n.body = n.body[:start]
		return false, nil
	}
	if len(n.body)+22 > maxBlock {
		return false, index.ErrLimit
	}
	if n.count == 0 {
		n.first = key
	}
	n.last = key
	n.count++
	return true, nil
}

type treeWriter struct {
	build  *builder
	kind   byte
	levels []node
}

func (w *treeWriter) add(key string, value []byte) error {
	return w.insert(0, key, value)
}

func (w *treeWriter) insert(level int, key string, value []byte) error {
	if level >= maxDepth {
		return index.ErrLimit
	}
	if level == len(w.levels) {
		w.levels = append(w.levels, node{})
	}
	placed, e := w.levels[level].add(key, value)
	if e != nil || placed {
		return e
	}
	if e = w.promote(level); e != nil {
		return e
	}
	_, e = w.levels[level].add(key, value)
	return e
}

func (w *treeWriter) emit(level int) (ref, error) {
	kind := byte(directory)
	if level == 0 {
		kind = w.kind
	}
	n := w.levels[level]
	w.levels[level] = node{}
	b := w.build
	if b.next[kind] > math.MaxUint32 {
		return ref{}, index.ErrLimit
	}
	ptr := ref{kind: kind, ordinal: uint32(b.next[kind])}
	b.next[kind]++
	key := ptr.key(b.p, b.run)
	data := make([]byte, 0, len(n.body)+22)
	data = append(data, format)
	data = append(data, key...)
	data = binary.AppendUvarint(data, n.count)
	data = putData(data, n.body)
	ptr.digest = sha256.Sum256(data)
	return ptr, b.queue(key, data)
}

func (w *treeWriter) promote(level int) error {
	n := w.levels[level]
	link, e := w.emit(level)
	if e != nil {
		return e
	}
	return w.insert(level+1, n.first, link.appendTo(putData(nil, []byte(n.last))))
}

func (w *treeWriter) finish() (ref, error) {
	if len(w.levels) == 0 {
		return ref{}, nil
	}
	for level := 0; level < len(w.levels)-1; level++ {
		if e := w.promote(level); e != nil {
			return ref{}, e
		}
	}
	return w.emit(len(w.levels) - 1)
}

const (
	// Charge retained bytes rather than assuming every list is a 64 KiB
	// block. The separate entry cap bounds map and eviction metadata.
	cacheBudget  = 8 << 20
	cacheEntries = 4096
)

// view lives only for one attempt. A block cursor retains its next key
// and byte offsets. It never pins the underlying storage between calls.
type view struct {
	s            *Store
	ctx          context.Context
	cache        map[location]*list.Element
	lru          list.List
	used         int64
	hits, misses uint64
}

type location struct {
	p   byte
	run uint64
	ptr ref
}
type page struct {
	at          location
	body        []byte
	first, last string
	charge      int64
}

func (s *Store) view(ctx context.Context) *view {
	return &view{s: s, ctx: ctx, cache: make(map[location]*list.Element)}
}

// release closes this attempt's cache, including after an early restart.
// Collect demand hits and misses locally to avoid contention per posting.
func (v *view) release() {
	v.s.stats.cacheBytes.Add(-v.used)
	v.s.stats.cacheHits.Add(v.hits)
	v.s.stats.cacheMisses.Add(v.misses)
	v.used, v.hits, v.misses = 0, 0, 0
	v.cache = nil
	v.lru.Init()
}

func (v *view) missing(at location) error {
	hs, e := v.s.heads(v.ctx, []byte{at.p})
	if e != nil {
		return e
	}
	for _, r := range hs[0].runs {
		if r.run == at.run {
			return corrupt
		}
	}
	return restart
}

func (v *view) fetch(locations []location) error {
	for len(locations) > 0 {
		n := min(len(locations), maxGroup)
		group := locations[:n]
		locations = locations[n:]
		keys := make([][]byte, n)
		for i, x := range group {
			keys[i] = x.ptr.key(x.p, x.run)
		}
		records, e := v.s.blocks(v.ctx, keys)
		if e != nil {
			return e
		}
		for i, at := range group {
			if records[i] == nil {
				return v.missing(at)
			}
			p, e := decodePage(at, records[i].Value)
			if e != nil {
				return e
			}
			if v.cache[at] != nil {
				continue
			}
			delta := p.charge
			for v.lru.Len() >= cacheEntries || v.used+delta > cacheBudget {
				old := v.lru.Back()
				evicted := old.Value.(*page)
				delta -= evicted.charge
				delete(v.cache, evicted.at)
				v.lru.Remove(old)
			}
			v.cache[at] = v.lru.PushFront(p)
			v.used += delta
			v.s.stats.cacheBytes.Add(delta)
		}
	}
	return nil
}

func (v *view) page(at location) (*page, error) {
	if e := v.ctx.Err(); e != nil {
		return nil, e
	}
	if el := v.cache[at]; el != nil {
		v.hits++
		v.lru.MoveToFront(el)
		return el.Value.(*page), nil
	}
	v.misses++
	if e := v.fetch([]location{at}); e != nil {
		return nil, e
	}
	return v.cache[at].Value.(*page), nil
}

func (d *decoder) row(prev string) (string, []byte) {
	n := d.count(len(prev))
	tail := d.data(257 - n)
	key := prev[:n] + string(tail)
	b := d.data(maxBlock)
	if key <= prev || len(b) == 0 {
		d.bad = true
	}
	return key, b
}

func (d *decoder) child(leaf byte) (string, ref) {
	last := string(d.data(257))
	r := d.reference(leaf, false)
	if !d.done() {
		d.bad = true
	}
	return last, r
}

func decodePage(at location, data []byte) (*page, error) {
	if len(data) > maxBlock || len(data) < 18 || data[0] != format || !bytes.Equal(data[1:16], at.ptr.key(at.p, at.run)) || sha256.Sum256(data) != at.ptr.digest {
		return nil, corrupt
	}
	// Never retain a larger transport backing buffer for a small page.
	if cap(data) > maxBlock {
		data = bytes.Clone(data)
	}
	d := decoder{b: data[16:]}
	count := d.count(maxBlock / 4)
	p := &page{at: at, body: d.data(maxBlock)}
	if count == 0 || !d.done() {
		return nil, corrupt
	}
	d = decoder{b: p.body}
	var prev string
	for i := range count {
		k, b := d.row(prev)
		if d.bad || k <= p.last {
			return nil, corrupt
		}
		if i == 0 {
			p.first = k
		}
		prev, p.last = k, k
		if at.ptr.kind == directory {
			child := decoder{b: b}
			last := string(child.data(257))
			if child.bad || len(child.b) != 37 || child.b[0] < directory || child.b[0] > documents || last < k {
				return nil, corrupt
			}
			p.last = last
		}
	}
	if !d.done() {
		return nil, corrupt
	}
	// Include boundary strings and an allowance for the page, LRU and map.
	p.charge = int64(cap(data) + len(p.first) + len(p.last) + 256)
	return p, nil
}

// cursor seeks the smallest key >= target, or strictly > target when strict.
// An empty key marks end-of-stream (keys are never empty).
type cursor struct {
	v          *view
	p          byte
	run        uint64
	kind       byte
	root, leaf ref
	inline     []byte
	key        string
	start, end int
}

func (v *view) tree(p byte, run uint64, kind byte, root ref) cursor {
	return cursor{v: v, p: p, run: run, kind: kind, root: root}
}

func (c *cursor) seek(target string, strict bool) error {
	return c.descend(target, strict, false)
}

func (c *cursor) descend(target string, strict, exact bool) error {
	c.key = ""
	if c.inline != nil {
		return c.scan(c.inline, target, strict)
	}
	ptr := c.root
	if ptr.kind == 0 {
		return nil
	}
	var first, last string
	for range maxDepth {
		if ptr.kind != c.kind && ptr.kind != directory {
			return corrupt
		}
		p, e := c.v.page(location{c.p, c.run, ptr})
		if e != nil {
			return e
		}
		if first != "" && (p.first != first || p.last != last) {
			return corrupt
		}
		if p.last < target || strict && p.last == target || exact && target < p.first {
			return nil
		}
		if ptr.kind == c.kind {
			c.leaf = ptr
			return c.scan(p.body, target, strict)
		}
		d := decoder{b: p.body}
		var prev string
		for len(d.b) > 0 {
			k, b := d.row(prev)
			sub := decoder{b: b}
			end, next := sub.child(c.kind)
			if d.bad || sub.bad {
				return corrupt
			}
			if exact && target < k {
				return nil
			}
			if end > target || end == target && !strict {
				first, last, ptr = k, end, next
				break
			}
			prev = k
		}
	}
	return corrupt
}

func (c *cursor) scan(body []byte, target string, strict bool) error {
	d := decoder{b: body}
	var prev string
	for len(d.b) > 0 {
		k, b := d.row(prev)
		if d.bad {
			return corrupt
		}
		if k > target || k == target && !strict {
			c.key = k
			c.end = len(body) - len(d.b)
			c.start = c.end - len(b)
			return nil
		}
		prev = k
	}
	return nil
}

func (c *cursor) body() ([]byte, error) {
	if c.inline != nil {
		return c.inline, nil
	}
	p, e := c.v.page(location{c.p, c.run, c.leaf})
	if e != nil {
		return nil, e
	}
	return p.body, nil
}

func (c *cursor) value() ([]byte, error) {
	if c.key == "" {
		return nil, corrupt
	}
	b, e := c.body()
	if e != nil {
		return nil, e
	}
	return b[c.start:c.end], nil
}

func (c *cursor) next() error {
	body, e := c.body()
	if e != nil {
		return e
	}
	if c.end == len(body) {
		if c.inline != nil || c.root.kind != directory {
			c.key = ""
			return nil
		}
		return c.seek(c.key, true)
	}
	d := decoder{b: body[c.end:]}
	key, b := d.row(c.key)
	if d.bad {
		return corrupt
	}
	c.key = key
	c.end = len(body) - len(d.b)
	c.start = c.end - len(b)
	return nil
}

func (c *cursor) lookup(k string) ([]byte, error) {
	if e := c.descend(k, false, true); e != nil || c.key != k {
		return nil, e
	}
	return c.value()
}

// streams ordered oldest to newest. Collapse duplicates to the newest entry
// before advancing any member.
type streams []cursor

// startStreams opens groups in order. Seek each group before fetching the
// next so a large query cannot evict all of its roots before using them.
func (v *view) startStreams(ss streams) error {
	for chunk := range slices.Chunk(ss, maxGroup) {
		var roots []location
		for i := range chunk {
			c := &chunk[i]
			if c.root.kind != 0 {
				roots = append(roots, location{c.p, c.run, c.root})
			}
		}
		if err := v.fetch(roots); err != nil {
			return err
		}
		for i := range chunk {
			if err := chunk[i].seek("", false); err != nil {
				return err
			}
		}
	}
	return nil
}

func (ss streams) first() string {
	var k string
	for i := range ss {
		if s := ss[i].key; s != "" && (k == "" || s < k) {
			k = s
		}
	}
	return k
}

func (ss streams) take(key string) ([]byte, error) {
	var value []byte
	for i := len(ss) - 1; i >= 0; i-- {
		c := &ss[i]
		if c.key != key {
			continue
		}
		if value == nil {
			b, e := c.value()
			if e != nil {
				return nil, e
			}
			value = b
		}
		if e := c.next(); e != nil {
			return nil, e
		}
	}
	return value, nil
}
