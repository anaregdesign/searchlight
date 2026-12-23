package store

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/index"
)

func TestTransactionalNotification(t *testing.T) {
	for _, events := range []bool{false, true} {
		s := newTestStore(t, 16)
		s.notify = events
		space := s.kv.(*memorySpace)
		var docs []index.Document
		seen := map[byte]bool{}
		for i := 0; len(docs) < 16; i++ {
			id := fmt.Sprintf("x%d", i)
			p := partition(id, 16)
			if !seen[p] {
				seen[p] = true
				docs = append(docs, putDoc(id, 1, "notification"))
			}
		}
		commits := 0
		space.after = func(a *hitch.ApplyRequest) error {
			if !mutates(a, headTag) {
				if len(a.Publications) != 0 {
					t.Fatal("staging notification")
				}
				return nil
			}
			commits++
			if len(a.Checks)+len(a.Mutations) != 64 {
				t.Fatal("publication budget")
			}
			if !events {
				if len(a.Publications) != 0 {
					t.Fatal("unexpected event")
				}
				return nil
			}
			if len(a.Publications) != 1 {
				t.Fatal(a.Publications)
			}
			marker := a.Publications[0]
			if marker.TopicId != MaintenanceTopic || !bytes.Equal(marker.Key, a.Mutations[0].Key) || !bytes.Equal(marker.Payload, s.marker()) {
				t.Fatal("wrong marker")
			}
			return hitch.ErrUnknownCommit
		}
		err := s.Write(t.Context(), docs)
		if events && !errors.Is(err, index.ErrUnknown) || !events && err != nil {
			t.Fatal(err)
		}
		writeDocs(t, s, docs...)
		if commits != 1 {
			t.Fatal("replayed a committed notification", commits)
		}
	}
}

func TestPublicationFailureCannotDowngrade(t *testing.T) {
	for _, tc := range []struct {
		name        string
		fault, want error
	}{
		{"budget", hitch.ErrResourceExhausted, index.ErrLimit},
		{"publisher-grant", hitch.ErrPermissionDenied, hitch.ErrPermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestStore(t, 1)
			s.notify = true
			attempts := 0
			s.kv.(*memorySpace).before = func(a *hitch.ApplyRequest) error {
				if len(a.Publications) > 0 {
					attempts++
					return tc.fault
				}
				if mutates(a, headTag) {
					t.Fatal("retried without required notification")
				}
				return nil
			}
			if err := s.Write(t.Context(), []index.Document{putDoc("a", 1, "doc")}); !errors.Is(err, tc.want) || attempts != 1 || oneHead(t, s).gen != 0 {
				t.Fatal("invalid downgrade", err, attempts)
			}
		})
	}
}

func TestAbandonedRevisionAfterRestart(t *testing.T) {
	s := newTestStore(t, 1)
	record := &hitch.Record{Key: stageKey(1, 1), Revision: []byte("R1")}
	start := time.Now()
	if s.expired(record, start) || s.expired(record, start.Add(10*time.Minute-time.Nanosecond)) || !s.expired(record, start.Add(10*time.Minute)) {
		t.Fatal("ten minute boundary")
	}
	record.Revision = []byte("R2")
	if s.expired(record, start.Add(11*time.Minute)) {
		t.Fatal("progress lost")
	}
	fresh, err := open(t.Context(), s.kv, s.Config(), false)
	if err != nil || fresh.expired(record, start.Add(time.Hour)) {
		t.Fatal("restart retained evidence", err)
	}
}
