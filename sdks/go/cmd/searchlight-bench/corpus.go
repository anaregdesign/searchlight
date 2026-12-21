package main

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/anaregdesign/searchlight/sdks/go"
)

const pageSize = 10

// Each template has independent relevance judgments. A through service that
// combines both modes is more useful for the ANY query than a single mode.
type topic struct {
	title, detail      string
	nightRail, express bool
	transfer           int
}

var topics = []topic{
	{"Night rail timetable", "東京駅 快速 列車の運行時刻を変更します。", true, true, 0},
	{"Airport transfer", "Ferry to metro connections. 서울역 환승 안내입니다.", false, false, 2},
	{"Harbour departures", "Ferry boarding changes. El muelle cierra antes del anochecer.", false, false, 1},
	{"City rail closures", "東京駅 各駅 快速 列車の停車位置が変わります。", false, false, 0},
	{"Late metro trains", "Night departures. تحديث مواعيد القطارات في وسط المدينة.", false, false, 1},
	{"Night rail connections", "A new platform is open. Änderung an der Straße zum Bahnhof.", true, false, 0},
	{"Regional platform guide", "東京 京駅 快速 は別の区間です。", false, false, 0},
	{"Tram accessibility", "Accès à la gare. 无障碍通道已经开放。", false, false, 0},
}

var notes = []string{
	"Check the revised timetable before travelling.",
	"Staff will assist at the temporary entrance during construction. Allow extra time.",
	"Normal hours resume on Monday.",
	"Use the northern entrance. Passengers with bicycles should follow the marked diversion past the ticket office.",
}

type article struct {
	ID, Title, Body string
	Topic           int
}

func generate(i int) article {
	t := i % len(topics)
	row := i / len(topics)
	return article{
		ID:    fmt.Sprintf("bulletin%08d", i),
		Title: fmt.Sprintf("%s · District %d · Notice %d", topics[t].title, row%17+1, i+1),
		Body:  fmt.Sprintf("Service update for route%08d. %s %s", i, topics[t].detail, notes[(row+t)%len(notes)]),
		Topic: t,
	}
}

func (a article) put(version uint64) *sdk.Change {
	return sdk.Put(a.ID, version, &sdk.Field{Name: "body", Text: a.Body}, &sdk.Field{Name: "title", Text: a.Title})
}

type question struct {
	name, text string
	mode       sdk.Mode
	grades     map[string]int
	ideal      float64
	limit      int
	version    uint64
}

func gain(grade, position int) float64 {
	return float64((int(1)<<uint(grade))-1) / math.Log2(float64(position+2))
}

// Build the ideal ranking from the template labels, never from service output.
func judge(docs []article, name, text string, mode sdk.Mode, label func(article, topic) int) question {
	return ranked(docs, name, text, mode, pageSize, func(a article) int { return label(a, topics[a.Topic]) })
}

func ranked(docs []article, name, text string, mode sdk.Mode, limit int, label func(article) int) question {
	q := question{name: name, text: text, mode: mode, limit: limit, version: 1, grades: map[string]int{}}
	var grades []int
	for _, a := range docs {
		if g := label(a); g > 0 {
			q.grades[a.ID] = g
			grades = append(grades, g)
		}
	}
	slices.Sort(grades)
	for i := range min(pageSize, len(grades)) {
		q.ideal += gain(grades[len(grades)-1-i], i)
	}
	return q
}

func questions(docs []article) []question {
	yes := func(ok bool) int {
		if ok {
			return 1
		}
		return 0
	}
	return []question{
		judge(docs, "rare", "route00000000", sdk.All, func(a article, _ topic) int { return yes(a.ID == "bulletin00000000") }),
		judge(docs, "common", "service", sdk.All, func(article, topic) int { return 1 }),
		judge(docs, "all", "night rail", sdk.All, func(_ article, t topic) int { return yes(t.nightRail) }),
		judge(docs, "any", "ferry metro", sdk.Any, func(_ article, t topic) int { return t.transfer }),
		judge(docs, "phrase_cjk", "東京駅 快速", sdk.Phrase, func(_ article, t topic) int { return yes(t.express) }),
		judge(docs, "miss", "service noSuchRoute", sdk.All, func(article, topic) int { return 0 }),
	}
}

type hit struct {
	ID             string
	Version, Score uint64
	Title          string
}

func (q question) check(docs map[string]article, page, previous []hit, more, render bool) (float64, error) {
	want := len(q.grades) - len(previous)
	if len(page) != min(q.limit, want) || more != (want > q.limit) {
		return 0, fmt.Errorf("%s: got %d hits, has_next=%v for %d remaining matches", q.name, len(page), more, want)
	}
	seen := map[string]bool{}
	var last hit
	for _, h := range previous {
		seen[h.ID] = true
		last = h
	}
	var dcg float64
	for i, h := range page {
		a, ok := docs[h.ID]
		if !ok || q.grades[h.ID] == 0 || seen[h.ID] || h.Version != q.version || (render && h.Title != a.Title) || (!render && h.Title != "") {
			return 0, fmt.Errorf("%s: invalid hit or title at rank %d (%s)", q.name, i+1, h.ID)
		}
		if last.ID != "" && (h.Score > last.Score || (h.Score == last.Score && strings.Compare(h.ID, last.ID) <= 0)) {
			return 0, fmt.Errorf("%s: rank order violated at %s", q.name, h.ID)
		}
		if i < pageSize {
			dcg += gain(q.grades[h.ID], i)
		}
		seen[h.ID] = true
		last = h
	}
	if len(previous) > 0 || q.ideal == 0 {
		return 0, nil
	}
	return dcg / q.ideal, nil
}
