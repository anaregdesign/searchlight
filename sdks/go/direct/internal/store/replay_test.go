package store

import (
	"context"
	"testing"

	"github.com/anaregdesign/hitch/sdk"
)

func TestReplayContract(t *testing.T) {
	topic := sdk.TopicMetadata{Keyspace: "searchlight.books", TopicID: MaintenanceTopic, Partitions: 1, Revision: 2, Incarnation: []byte("cluster"), Publishers: []string{"pub"}, Groups: map[string][]string{MaintenanceGroup: {"sub"}}, RetentionMillis: 60000, RetentionBytes: 1048576}
	if !validReplay(&topic, topic.Keyspace) {
		t.Fatal("valid replay rejected")
	}
	for _, change := range []func(*sdk.TopicMetadata){
		func(t *sdk.TopicMetadata) { t.Keyspace = "searchlight.other" },
		func(t *sdk.TopicMetadata) { t.TopicID = "another" },
		func(t *sdk.TopicMetadata) { t.Partitions = 2 },
		func(t *sdk.TopicMetadata) { t.Revision = 0 },
		func(t *sdk.TopicMetadata) { t.Incarnation = nil },
		func(t *sdk.TopicMetadata) { t.RetentionMillis = 0 },
		func(t *sdk.TopicMetadata) { t.RetentionBytes = 0 },
		func(t *sdk.TopicMetadata) { t.RetainUntilAck = true },
		func(t *sdk.TopicMetadata) { t.Groups = nil },
		func(t *sdk.TopicMetadata) { t.Publishers = nil },
		func(t *sdk.TopicMetadata) { t.ProtectedGroups = []string{MaintenanceGroup} },
		func(t *sdk.TopicMetadata) { t.ChangeRange = &sdk.KeyRange{} },
	} {
		bad := topic
		change(&bad)
		if validReplay(&bad, topic.Keyspace) {
			t.Fatal("accepted mismatched topic")
		}
	}
}

type markerCapture struct {
	keyspace
	got *sdk.Publication
}

func (m *markerCapture) Apply(_ context.Context, req *sdk.ApplyRequest) (*sdk.ApplyResponse, error) {
	m.got = req.Publications[0]
	return &sdk.ApplyResponse{}, nil
}

func TestScopedMarkerPinsRoutingRevision(t *testing.T) {
	raw := &markerCapture{}
	scoped := indexedSpace{raw: raw, prefix: []byte("idx/")}
	pub := &sdk.Publication{TopicId: MaintenanceTopic, Key: []byte("head"), RoutingRevision: 17, Ordinal: 1, Payload: []byte("marker")}
	_, err := scoped.Apply(t.Context(), &sdk.ApplyRequest{Publications: []*sdk.Publication{pub}})
	if err != nil || raw.got.GetRoutingRevision() != 17 || string(raw.got.GetKey()) != "idx/head" || string(pub.Key) != "head" {
		t.Fatal("lost marker routing fence or scope", err)
	}
}
