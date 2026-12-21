//go:build leandiff

package index

import (
	"bufio"
	"os"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// The model derives cuts over abstract classes. Go must look up the raw
// representatives and report the same cuts without normalizing the input.
func TestLeanBoundaries(t *testing.T) {
	file, err := os.Open(os.Getenv("SEARCHLIGHT_BOUNDARY_TRACES"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	expected := make(map[string]bool)
	var enumerate func(string, string, string)
	enumerate = func(kind, alphabet, prefix string) {
		if utf8.RuneCountInString(prefix) == 4 {
			return
		}
		for _, r := range alphabet {
			text := prefix + string(r)
			expected[kind+"\t"+text] = true
			enumerate(kind, alphabet, text)
		}
	}
	enumerate("G", "क्\u0301\u200d🙂🇦x", "")
	enumerate("W", "a1'.\u0301\u00ad\u200d!", "")
	for n := 2; n <= 17; n++ {
		marks := strings.Repeat("\u0301", n)
		expected["G\tक"+marks+"्"+marks+"क"] = true
		expected["G\t🙂"+marks+"\u200d🙂"] = true
		expected["G\t"+strings.Repeat("🇦", n+3)] = true
		expected["W\ta"+marks+"."+strings.Repeat("\u00ad", n)+"a"] = true
		expected["W\t1"+strings.Repeat("\u200d", n)+"'"+marks+"1"] = true
	}
	if len(expected) != 7560 {
		t.Fatal("unexpected corpus size")
	}
	rows := bufio.NewScanner(file)
	for rows.Scan() {
		row := strings.Split(rows.Text(), "\t")
		if len(row) != 3 || !expected[row[0]+"\t"+row[1]] {
			t.Fatalf("missing fields, duplicate or unexpected input: %+q", rows.Text())
		}
		delete(expected, row[0]+"\t"+row[1])
		split := graphemes
		if row[0] == "W" {
			split = words
		}
		var scalars, bytes int
		offsets := []string{"0"}
		for offset, part := range split(row[1]) {
			if offset != bytes || part == "" || !strings.HasPrefix(row[1][offset:], part) {
				t.Fatalf("broken segment at byte %d in %+q", offset, row[1])
			}
			bytes += len(part)
			scalars += utf8.RuneCountInString(part)
			offsets = append(offsets, strconv.Itoa(scalars))
		}
		if bytes != len(row[1]) || strings.Join(offsets, " ") != row[2] {
			t.Fatalf("%s %+q: got %v, Lean %s", row[0], row[1], offsets, row[2])
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(expected) != 0 {
		t.Fatalf("missing %d boundary cases", len(expected))
	}
}
