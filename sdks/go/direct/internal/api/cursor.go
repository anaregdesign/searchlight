package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"

	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

// Query and identity are authenticated external inputs. Including their raw
// bytes in the continuation would exceed the budget for full-length queries.
type cursorSigner [32]byte
type cursorScope struct {
	principal, index string
	indexID          uint32
	text             string
	epoch            []byte
	mode             index.Mode
	limit            int
	fields           []string
}

func (k cursorSigner) mac(scope cursorScope, payload []byte) []byte {
	m := hmac.New(sha256.New, k[:])
	m.Write([]byte("searchlight/cursor/3"))
	m.Write(binary.BigEndian.AppendUint32(nil, scope.indexID))
	for _, v := range []string{scope.principal, scope.index, scope.text} {
		m.Write(binary.BigEndian.AppendUint32(nil, uint32(len(v))))
		m.Write([]byte(v))
	}
	m.Write([]byte{byte(scope.mode), byte(scope.limit), byte(len(scope.fields))})
	for _, field := range scope.fields {
		m.Write(binary.BigEndian.AppendUint32(nil, uint32(len(field))))
		m.Write([]byte(field))
	}
	m.Write(payload)
	return m.Sum(nil)
}

func (k cursorSigner) sign(scope cursorScope, generations []uint64, last index.Hit) []byte {
	p := append([]byte{3, byte(len(generations))}, scope.epoch...)
	for _, g := range generations {
		p = binary.BigEndian.AppendUint64(p, g)
	}
	p = binary.BigEndian.AppendUint64(p, last.Score)
	p = append(p, last.ID...)
	return append(p, k.mac(scope, p)...)
}

func (k cursorSigner) read(scope cursorScope, token []byte, q *index.Query) error {
	if len(token) > 4096 {
		return index.ErrLimit
	}
	if len(token) < 18+8+8+1+sha256.Size {
		return index.ErrInvalid
	}
	p, tag := token[:len(token)-sha256.Size], token[len(token)-sha256.Size:]
	if !hmac.Equal(tag, k.mac(scope, p)) || p[0] != 3 {
		return index.ErrInvalid
	}
	if !bytes.Equal(scope.epoch, p[2:18]) {
		return index.ErrStale
	}
	n := int(p[1])
	if n < 1 || n > 16 || len(p) < 18+n*8+9 {
		return index.ErrInvalid
	}
	p = p[18:]
	q.Generations = make([]uint64, n)
	for i := range n {
		q.Generations[i] = binary.BigEndian.Uint64(p)
		p = p[8:]
	}
	q.After = &index.Hit{Score: binary.BigEndian.Uint64(p), ID: string(p[8:])}
	return index.ValidateID(q.After.ID)
}
