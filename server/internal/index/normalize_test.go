package index

import (
	"bufio"
	"compress/gzip"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/clipperhouse/uax29/v2/graphemes"
	"github.com/clipperhouse/uax29/v2/words"
)

func vectors(t *testing.T, name string, check func(string)) {
	t.Helper()
	f, err := os.Open("testdata/" + name + ".txt.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	scan := bufio.NewScanner(r)
	count := 0
	for scan.Scan() {
		count++
		check(scan.Text())
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"NormalizationTest": 20034, "GraphemeBreakTest": 766, "WordBreakTest": 1944}[name]; count != want {
		t.Fatalf("read %d Unicode 17.0.0 %s vectors, want %d", count, name, want)
	}
}

func codepoint(t *testing.T, hex string) rune {
	n, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		t.Fatalf("invalid vector: %v", err)
	}
	return rune(n)
}

func TestNFKC(t *testing.T) {
	vectors(t, "NormalizationTest", func(row string) {
		var columns [5]string
		for i, seq := range strings.Split(row, ";")[:5] {
			for _, value := range strings.Fields(seq) {
				columns[i] += string(codepoint(t, value))
			}
		}
		for _, s := range columns {
			if got := nfkc(s); got != columns[3] {
				t.Fatalf("NFKC(%+q) = %+q, want %+q", s, got, columns[3])
			}
		}
	})
}

type breaks interface {
	Next() bool
	Value() string
}

func TestBoundaries(t *testing.T) {
	for _, name := range []string{"GraphemeBreakTest", "WordBreakTest"} {
		t.Run(name, func(t *testing.T) {
			vectors(t, name, func(row string) {
				var expected, actual []string
				var segment string
				for _, token := range strings.Fields(row) {
					switch token {
					case "÷":
						if segment != "" {
							expected = append(expected, segment)
							segment = ""
						}
					case "×":
					default:
						segment += string(codepoint(t, token))
					}
				}
				input := strings.Join(expected, "")
				var iter breaks
				if name == "GraphemeBreakTest" {
					iter = graphemes.FromString(input)
				} else {
					iter = words.FromString(input)
				}
				for iter.Next() {
					actual = append(actual, iter.Value())
				}
				if !slices.Equal(actual, expected) {
					t.Fatalf("%s = %+q, want %+q", row, actual, expected)
				}
			})
		})
	}
}
