//go:build leandiff

package direct

import (
	"bufio"
	"context"
	"errors"
	"github.com/anaregdesign/searchlight/sdks/go/direct/internal/store"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestLeanNamespaces(t *testing.T) {
	f, err := os.Open(os.Getenv("SEARCHLIGHT_NAMESPACE_TRACES"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scan := bufio.NewScanner(f)
	count := 0
	for scan.Scan() {
		parts := strings.Split(scan.Text(), "\t")
		got := ""
		switch parts[0] {
		case "name":
			keys := Keyspaces([]Index{{Name: "articles", Namespace: parts[1], Fields: []string{"body"}}})
			if len(keys) == 1 {
				got = keys[0]
			}
		case "next":
			n, e := strconv.ParseUint(parts[1], 10, 32)
			if e != nil {
				t.Fatal(e)
			}
			next, _ := store.NextHandle(uint32(n))
			got = strconv.FormatUint(uint64(next), 10)
		case "ack":
			d := delivery(parts[2])
			n := 5
			if strings.Contains(parts[2], "?") {
				for _, ev := range d.Events {
					if string(ev.Publication.Payload) == "?" {
						ev.Publication.Key[3] = 2
					}
				}
			}
			batch, names, _ := testFeed().prepare(t.Context(), d, func(ctx context.Context, token []byte) error {
				if parts[1] == "false" {
					return errors.New("fenced")
				}
				n += len(d.Events)
				return nil
			}, func() {})
			for _, name := range names {
				_ = batch.finish(!strings.Contains(parts[2], "?") || name != "main.b")
			}
			got = strconv.Itoa(n)
		default:
			t.Fatal(scan.Text())
		}
		if got != parts[len(parts)-1] {
			t.Fatalf("%q got %q", scan.Text(), got)
		}
		count++
	}
	if scan.Err() != nil || count != 40 {
		t.Fatal(scan.Err(), count)
	}
}
