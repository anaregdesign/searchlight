package app

import (
	"strings"
	"testing"
)

func TestRegistration(t *testing.T) {
	ok := `{"name":"articles","keyspace":"main","fields":["body","title"],"writers":["spiffe://fixture/app"]}`
	for _, bad := range []string{ok + "," + ok, strings.Replace(ok, "body", "title", 1), strings.Replace(ok, "app", "*", 1), strings.Replace(ok, "fields", "field", 1), strings.Replace(ok, "main", "", 1), strings.Replace(ok, "writers", `partitions":3,"writers`, 1)} {
		t.Setenv("SEARCHLIGHT_INDEXES", "["+bad+"]")
		if _, err := registrations(); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	t.Setenv("SEARCHLIGHT_INDEXES", "["+ok+"]")
	r, err := registrations()
	if err != nil {
		t.Fatal(err)
	}
	c, err := r[0].config()
	if err != nil || c.Partitions != 1 {
		t.Fatal(err)
	}
}
