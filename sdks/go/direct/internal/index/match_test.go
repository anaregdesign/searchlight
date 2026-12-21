package index

import (
	"fmt"
	"strings"
	"testing"
)

func scoreOne(t *testing.T, text string, mode Mode, body, title string) (uint64, bool) {
	t.Helper()
	doc := Document{ID: "d", Version: 5, Fields: map[string]string{"body": body, "title": title}}
	postings, length, err := Index([]string{"body", "title"}, doc)
	if err != nil {
		t.Fatal(err)
	}
	df := make(map[string]uint64)
	for term := range postings {
		df[term] = 1
	}
	atoms, err := Analyze(text)
	if err != nil {
		t.Fatal(err)
	}
	scorer, err := NewScorer(Query{Atoms: atoms, Mode: mode}, 1, uint64(length), df)
	if err != nil {
		t.Fatal(err)
	}
	score, match, err := scorer.Score(postings)
	if err != nil {
		t.Fatal(err)
	}
	return score, match
}

func TestMatch(t *testing.T) {
	for _, c := range []struct {
		query       string
		mode        Mode
		body, title string
		want        bool
	}{
		{"京", All, "東京駅", "", true},
		{"京駅", All, "東京駅", "", true},
		{"東京駅", All, "東京 京駅", "", false},
		{"東京駅", Any, "東京 京駅", "", false},
		{"東京駅", Any, "東京", "京駅", false},
		{"東京駅 go", Any, "東京 go", "", true},
		{"東京駅 go", Any, "東京", "", false},
		{"東京駅 go", All, "go", "東京駅", true},
		{"東京駅 go", Phrase, "東京駅", "go", false},
		{"東京駅 go", Phrase, "東京駅, GO", "", true},
		{"東京駅 go", Phrase, "東京駅X go", "", false},
		{"東京駅 go", Phrase, "東京駅X 東京駅 go", "", true},
		{"山山山", Phrase, "山山", "", false},
		{"山山山", Phrase, "山山山", "", true},
		{"go go", All, "go", "", true},
		{"go go", Phrase, "go", "", false},
		{"go go", Phrase, "go x GO go", "", true},
		{"go", All, "gone", "", false},
		{"go", All, "", "", false},
		{"cafe", All, "café", "", false},
		{"café", All, "Cafe\u0301", "", true},
		{"-go", All, "Go", "", true},
	} {
		if score, matched := scoreOne(t, c.query, c.mode, c.body, c.title); matched != c.want || !matched && score != 0 {
			t.Errorf("query %+v: matched=%v score=%d", c, matched, score)
		}
	}
}

func TestDistinctSatisfiedTerms(t *testing.T) {
	for _, query := range []string{"go", "go GO", "go 東京駅", "go 東京駅 東京駅"} {
		got, match := scoreOne(t, query, Any, "go 東京 京駅", "")
		if !match || got != 287682072 {
			t.Errorf("%q = %d, %v", query, got, match)
		}
	}
	if score, _ := scoreOne(t, "東京駅", All, "東京駅", ""); score != 2*287682072 {
		t.Errorf("double counted unigrams: %d", score)
	}
	var terms []string
	for i := range 64 {
		terms = append(terms, fmt.Sprintf("t%d", i))
	}
	text := strings.Join(terms, " ")
	if score, matched := scoreOne(t, text, Phrase, text, ""); !matched || score != 64*287682072 {
		t.Fatalf("64 distinct terms = %d, %v", score, matched)
	}
}

func TestWorkedScores(t *testing.T) {
	atoms, err := Analyze("GO")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		n, sum, df uint64
		text       string
		want       uint64
	}{
		{3, 6, 2, "猫 go go", 566579717},
		{3, 6, 2, "go 赤", 470003629},
		{3, 4, 1, "go 赤", 814273342},
		{2, 3, 1, "go 赤", 609969519},
		{1_000_000_000, 1_000_000_000, 1_000_000_000, "go", 0},
	} {
		s, err := NewScorer(Query{Atoms: atoms}, c.n, c.sum, map[string]uint64{"Wgo": c.df})
		if err != nil {
			t.Fatal(err)
		}
		p, _, err := Index([]string{"body"}, Document{ID: "a", Version: 1, Fields: map[string]string{"body": c.text}})
		if err != nil {
			t.Fatal(err)
		}
		if got, matched, err := s.Score(p); !matched || err != nil || got != c.want {
			t.Errorf("score(%+v) = %d, %v, %v", c, got, matched, err)
		}
	}
}

func TestBadStatistics(t *testing.T) {
	a, _ := Analyze("go")
	q := Query{Atoms: a}
	for _, c := range []struct{ n, sum, df uint64 }{{0, 1, 0}, {1, 0, 1}, {1, 5, 2}, {1, 8193, 1}, {1 << 36, 1, 1}} {
		if _, err := NewScorer(q, c.n, c.sum, map[string]uint64{"Wgo": c.df}); err != ErrCorrupt {
			t.Errorf("accepted %+v: %v", c, err)
		}
	}
	p := Posting{ID: "a", Version: 1, Length: 1, Positions: []Position{{0, 0}}}
	for _, c := range []struct{ n, sum, df uint64 }{{0, 0, 0}, {1, 0, 0}, {1, 1, 0}, {1, 1, 1}} {
		s, err := NewScorer(q, c.n, c.sum, map[string]uint64{"Wgo": c.df})
		if err != nil {
			t.Fatal(err)
		}
		if got, match, err := s.Score(nil); got != 0 || match || err != nil {
			t.Errorf("empty candidate = %d %v %v", got, match, err)
		}
		bad := p
		if c.df > 0 {
			bad.Positions = []Position{{0, 1}}
		}
		if _, _, err := s.Score(map[string]Posting{"Wgo": bad}); err != ErrCorrupt {
			t.Errorf("accepted %+v %+v: %v", c, bad, err)
		}
	}
}

func TestQueryShape(t *testing.T) {
	for _, c := range []struct {
		q    Query
		want error
	}{
		{Query{}, ErrInvalid},
		{Query{Atoms: []Atom{{Width: 0}}}, ErrInvalid},
		{Query{Atoms: []Atom{{Width: 65, Terms: make([]string, 64)}}}, ErrLimit},
		{Query{Atoms: []Atom{{Width: 1, Terms: []string{"B山山"}}}}, ErrInvalid},
		{Query{Atoms: []Atom{{Width: 2, Terms: []string{"U山"}}}}, ErrInvalid},
	} {
		if _, err := NewScorer(c.q, 1, 1, nil); err != c.want {
			t.Errorf("%+v: got %v, want %v", c.q, err, c.want)
		}
	}
}

func TestImpossiblePositions(t *testing.T) {
	atoms, _ := Analyze("go home")
	q := Query{Atoms: atoms}
	df := map[string]uint64{"Wgo": 1, "Whome": 1}
	if _, err := NewScorer(q, 1, 1, df); err != ErrCorrupt {
		t.Errorf("two distinct words in one unit: %v", err)
	}
	s, err := NewScorer(q, 1, 3, df)
	if err != nil {
		t.Fatal(err)
	}
	for _, positions := range [][]Position{nil, {{0, 0}, {0, 0}}, {{0, 1}, {0, 0}}, {{16, 0}}, {{0, 1}, {1, 1}}} {
		p := map[string]Posting{"Wgo": {ID: "d", Version: 5, Length: 3, Positions: positions}}
		if _, _, err := s.Score(p); err != ErrCorrupt {
			t.Errorf("impossible positions %v: %v", positions, err)
		}
	}
}
