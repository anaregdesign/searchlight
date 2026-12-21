package index

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestMixedAnalysis(t *testing.T) {
	marks := "q" + strings.Repeat("\u0301", 31)
	for _, c := range []struct {
		input string
		want  []Atom
	}{
		{"Ｇｏ東京駅", []Atom{{1, []string{"Wgo"}}, {3, []string{"B東京", "B京駅"}}}},
		{"京", []Atom{{1, []string{"U京"}}}},
		{"中文", []Atom{{2, []string{"B中文"}}}},
		{"서울역", []Atom{{3, []string{"B서울", "B울역"}}}},
		{"ไทย", []Atom{{3, []string{"Bไท", "Bทย"}}}},
		{"コーヒー", []Atom{{4, []string{"Bコー", "Bーヒ", "Bヒー"}}}},
		{"пʼять", []Atom{{1, []string{"Wпʼять"}}}},
		{"Straße STRASSE", []Atom{{1, []string{"Wstrasse"}}, {1, []string{"Wstrasse"}}}},
		{"Cafe\u0301 Café cafe", []Atom{{1, []string{"Wcafé"}}, {1, []string{"Wcafé"}}, {1, []string{"Wcafe"}}}},
		{"Привет العربية नमस्ते", []Atom{{1, []string{"Wпривет"}}, {1, []string{"Wالعربية"}}, {1, []string{"Wनमस्ते"}}}},
		{"İ I ı", []Atom{{1, []string{"Wi\u0307"}}, {1, []string{"Wi"}}, {1, []string{"Wı"}}}},
		{"東京 京駅", []Atom{{2, []string{"B東京"}}, {2, []string{"B京駅"}}}},
		{"東京駅, GO", []Atom{{3, []string{"B東京", "B京駅"}}, {1, []string{"Wgo"}}}},
		{"go go", []Atom{{1, []string{"Wgo"}}, {1, []string{"Wgo"}}}},
		{"山山山", []Atom{{3, []string{"B山山", "B山山"}}}},
		{marks, []Atom{{1, []string{"W" + marks}}}},
		// Unicode 17 Han ideograph from CJK Extension J.
		{"\U000323B0", []Atom{{1, []string{"U\U000323B0"}}}},
	} {
		got, err := Analyze(c.input)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("Analyze(%q) = %v, %v, want %v", c.input, got, err, c.want)
		}
	}
}

func TestAnalysisLimits(t *testing.T) {
	pair := "東" + strings.Repeat("\u0301", 63) + "京" + strings.Repeat("\u0301", 62)
	for _, c := range []struct {
		input string
		want  error
	}{
		{"", ErrInvalid}, {"👩‍🚀 !!!", ErrInvalid}, {"go\xff", ErrInvalid},
		{"go" + strings.Repeat(" ", 4094), nil}, {"go" + strings.Repeat(" ", 4095), ErrLimit},
		{strings.Repeat("go ", 64), nil}, {strings.Repeat("go ", 65), ErrLimit},
		{strings.Repeat("東", 65), ErrLimit},
		{strings.Repeat("a", 256), nil}, {strings.Repeat("a", 257), ErrLimit},
		{strings.Repeat("a", 257) + "京", ErrLimit},
		{strings.Repeat("ﬃ", 86), ErrLimit}, {pair, nil}, {pair + "\u0301", ErrLimit},
	} {
		if _, err := Analyze(c.input); err != c.want {
			t.Errorf("Analyze(%.24q, %d bytes) err = %v, want %v", c.input, len(c.input), err, c.want)
		}
	}
}

func TestDocumentTerms(t *testing.T) {
	fields := []string{"body", "title"}
	doc := Document{ID: "a", Version: 7, Fields: map[string]string{"body": "東京駅 GO 京", "title": "京 go go"}}
	p, length, err := Index(fields, doc)
	if length != 8 || err != nil || len(p) != 6 {
		t.Fatalf("Index = %v, %d, %v", p, length, err)
	}
	for term, want := range map[string][]Position{
		"U東": {{0, 0}}, "U京": {{0, 1}, {0, 4}, {1, 0}}, "U駅": {{0, 2}},
		"B東京": {{0, 0}}, "B京駅": {{0, 1}}, "Wgo": {{0, 3}, {1, 1}, {1, 2}},
	} {
		if got := p[term]; got.ID != "a" || got.Version != 7 || got.Length != length || got.Removed || !slices.Equal(got.Positions, want) {
			t.Errorf("Index %s = %#v, want %v", term, got, want)
		}
	}
	for _, doc := range []Document{{Deleted: true}, {Fields: map[string]string{"title": "!!!"}}} {
		if p, n, err := Index(fields, doc); len(p) != 0 || n != 0 || err != nil {
			t.Fatalf("empty document = %v %d %v", p, n, err)
		}
	}
}

func TestDocumentBounds(t *testing.T) {
	for _, c := range []struct {
		body, title string
		length      uint32
		want        error
	}{
		{strings.Repeat("山", 8191), "駅", 8192, nil},
		{strings.Repeat("山", 8192), "駅", 0, ErrLimit},
		{strings.Repeat(" ", 48<<10), "", 0, nil},
		{strings.Repeat(" ", 48<<10), "a", 0, ErrLimit},
		{"", strings.Repeat("a", 257), 0, ErrLimit},
		{"", "\xff", 0, ErrInvalid},
	} {
		d := Document{Fields: map[string]string{"body": c.body, "title": c.title}}
		if p, n, err := Index([]string{"body", "title"}, d); n != c.length || err != c.want || err != nil && len(p) > 0 {
			t.Fatalf("Index %d bytes = %d units, err %v", len(c.body)+len(c.title), n, err)
		}
	}
}
