//go:build leandiff

package store

import (
	"bufio"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	hitch "github.com/anaregdesign/hitch/sdk"
)

func TestLeanStageDeadline(t *testing.T) {
	f, err := os.Open(os.Getenv("SEARCHLIGHT_MAINTENANCE_TRACES"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := 0
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		if !strings.HasPrefix(lines.Text(), "stage ") {
			continue
		}
		var same, want bool
		var age int
		if _, err := fmt.Sscanf(lines.Text(), "stage %t %d %t", &same, &age, &want); err != nil {
			t.Fatal(err)
		}
		s := newTestStore(t, 1)
		r := &hitch.Record{Key: stageKey(1, 1), Revision: []byte("1")}
		origin := time.Now()
		if s.expired(r, origin) {
			t.Fatal("early revoke")
		}
		if !same {
			r.Revision = []byte("2")
		}
		if s.expired(r, origin.Add(time.Duration(age)*time.Millisecond)) != want {
			t.Fatal(lines.Text())
		}
		n++
	}
	if lines.Err() != nil || n != 10 {
		t.Fatal(n, lines.Err())
	}
}
