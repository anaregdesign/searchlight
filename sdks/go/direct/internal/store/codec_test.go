package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

func TestOrderedKeysAndStrictControlBoundaries(t *testing.T) {
	k := ref{kind: postings, ordinal: 10}.key(2, 9)
	want := []byte{2, 0x20, 0, 0, 0, 0, 0, 0, 0, 9, 3, 0, 0, 0, 10}
	if !bytes.Equal(k, want) || !bytes.Equal(prefixEnd(blockPrefix(2, 9)), blockPrefix(2, 10)) ||
		!bytes.Equal(prefixEnd(blockPrefix(2, math.MaxUint64)), []byte{2, 0x21}) || prefixEnd([]byte{255}) != nil {
		t.Fatalf("wrong range %x", k)
	}
	h := head{p: 1, rev: []byte{1}, gen: 32, retained: math.MaxUint32, live: math.MaxUint32, length: math.MaxUint32 * 8192}
	for i := uint64(1); i <= 32; i++ {
		h.runs = append(h.runs, descriptor{run: 33 - i, first: i, last: i, docs: ref{kind: documents}})
	}
	b := h.encode()
	if len(b) > maxControl || len(h.runs[0].appendTo(nil)) > 192 {
		t.Fatal("control budget")
	}
	if out, e := decodeHead(1, h.rev, b); e != nil || !reflect.DeepEqual(h, out) {
		t.Fatal(e)
	}
	for i := range b {
		if _, e := decodeHead(1, h.rev, b[:i]); !errors.Is(e, corrupt) {
			t.Fatalf("accepted truncation at %d", i)
		}
	}
	h.runs[15].run = h.runs[6].run
	if _, e := decodeHead(1, h.rev, h.encode()); !errors.Is(e, corrupt) {
		t.Fatal("duplicate run", e)
	}
	for _, bad := range [][]byte{
		{format, stageTag, building, 0x80, 0}, // overlong zero
		{format, stageTag, building, 0, 1},    // trailing byte
		{format, stageTag, sealed, 1},         // incomplete descriptor
		{format, stageTag, 99, 1},
	} {
		if _, e := decodeStage(bad); !errors.Is(e, corrupt) {
			t.Fatalf("accepted control %x", bad)
		}
	}
}

func TestRejectDamagedPostingAndDirectoryBytes(t *testing.T) {
	s := newTestStore(t, 1)
	p := index.Posting{ID: "a", Version: math.MaxUint64, Length: 8, Positions: []index.Position{{Field: 0, Offset: 1}, {Field: 0, Offset: 4}, {Field: 1, Offset: 0}}}
	encoded := encodePosting(p)
	if got, e := s.posting("a", 1, encoded); e != nil || !reflect.DeepEqual(p, got) {
		t.Fatal(got, e)
	}
	for _, bad := range [][]byte{
		append(bytes.Clone(encoded), 0),
		{1, 2, 2, 0, 2, 0, 0}, // duplicate positions
		{1, 2, 1, 0, 1, 2},    // offset outside document
		{1, 1, 1, 2, 1, 0},    // unknown field
		{1, 1, 1, 0, 0},       // empty group
		{0, 0},                // removal with trailing content
	} {
		if _, e := s.posting("a", 1, bad); !errors.Is(e, corrupt) {
			t.Fatalf("accepted posting %x", bad)
		}
	}
	// An intact digest must not hide two overlapping directory ranges.
	n := node{}
	r := ref{kind: lexicon}
	for _, k := range []string{"Wa", "Wb"} {
		if ok, e := n.add(k, r.appendTo(putData(nil, []byte("Wz")))); !ok || e != nil {
			t.Fatal(e)
		}
	}
	at := location{p: 1, run: 1, ptr: ref{kind: directory}}
	data := append([]byte{format}, at.ptr.key(1, 1)...)
	data = putData(binary.AppendUvarint(data, n.count), n.body)
	at.ptr.digest = sha256.Sum256(data)
	if _, e := decodePage(at, data); !errors.Is(e, corrupt) {
		t.Fatal("overlapping ranges", e)
	}
}

func TestCannotPublishUnsealedOrAppendToSealedStage(t *testing.T) {
	s := newTestStore(t, 1)
	b, e := s.reserve(t.Context(), head{p: 1})
	if e != nil {
		t.Fatal(e)
	}
	h := oneHead(t, s)
	if err := b.publish(&sdk.ApplyRequest{}, h); !errors.Is(err, corrupt) {
		t.Fatal("unsealed stage", err)
	}
	c, e := s.analyze(putDoc("a", 1, "text"))
	if e != nil {
		t.Fatal(e)
	}
	if e = b.buildWrite(&h, []change{c}); e != nil {
		t.Fatal(e)
	}
	if e = b.queue(ref{kind: lexicon, ordinal: 123}.key(1, b.run), []byte("later")); !errors.Is(e, corrupt) {
		t.Fatal("sealed stage modified", e)
	}
}

func FuzzControlAndBlockDecoders(f *testing.F) {
	f.Add([]byte{1, 0x12, 1, 0})
	f.Add([]byte{1, 0x10, 1, 1, 1, 1, 1})
	f.Add([]byte{0xff, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80, 0x80})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxBlock {
			return
		}
		s := Store{cfg: index.Config{Name: "test", Fields: []string{"body"}, Partitions: 1}}
		_, _ = decodeHead(1, []byte{1}, data)
		_, _ = decodeStage(data)
		_, _ = decodeList(1, data)
		_, _ = s.document("a", 1, data)
		_, _ = s.posting("a", 1, data)
		at := location{p: 1, run: 1, ptr: ref{kind: directory}}
		b := append([]byte{format}, at.ptr.key(1, 1)...)
		b = append(b, data...)
		at.ptr.digest = sha256.Sum256(b)
		_, _ = decodePage(at, b)
	})
}
