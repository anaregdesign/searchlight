package main

import (
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/anaregdesign/searchlight/sdks/go"
)

// Draw without replacement, repeating the same permutation only when the
// requested sample count exceeds the inventory.
func order(n int) []int {
	return rand.New(rand.NewPCG(305, 8191)).Perm(n)
}

func exact(text, id string, version uint64) question {
	return question{name: text, text: text, mode: sdk.All, limit: 1, version: version,
		grades: map[string]int{id: 1}, ideal: 1}
}

// Keep first and repeat answers under the same key. The repeat check compares
// the ordered scores as well as IDs, versions and original titles.
func (b *runner) lookup(q question, render bool) sample {
	_, seen := b.answers[q.name]
	return b.search(q, !seen, false, render)
}

var categories = []string{"backpack", "camera", "tent", "jacket"}
var assortment = []int{0, 0, 0, 0, 1, 1, 2, 3}
var attributes = []string{"compact", "waterproof", "portable", "recycled"}

func category(i int) int { return assortment[i%len(assortment)] }
func feature(i int) int  { return i / len(assortment) % len(attributes) }

func product(i int) article {
	group := category(i)
	sku := fmt.Sprintf("sku%08d", i)
	a := feature(i)
	descriptions := []string{
		"Padded straps and a zip pocket for maps. Sac de randonnée léger.",
		"Image stabilisation for field recordings. 光学ズームと手ぶれ補正。",
		"Mesh lining and aluminium poles. Tienda de campaña para dos personas.",
		"Adjustable cuffs and detachable hood. Windschutz für Bergtouren.",
	}
	return article{ID: sku, Topic: i, Title: fmt.Sprintf("%s %s · %s", attributes[a], categories[group], sku),
		Body: fmt.Sprintf("Outdoor gear. %s %s construction. %s", attributes[(a+1)%4], []string{"Blue", "Silver", "Green"}[i%3], descriptions[group])}
}

func catalogQueries(docs []article) (groups, features, titles []question) {
	for i, name := range categories {
		groups = append(groups, ranked(docs, name, name, sdk.All, 10, func(a article) int {
			if category(a.Topic) == i {
				return 1
			}
			return 0
		}))
		text := name + " " + attributes[i]
		features = append(features, ranked(docs, text, text, sdk.Any, 10, func(a article) int {
			g := 0
			if category(a.Topic) == i {
				g++
			}
			if f := feature(a.Topic); f == i || (f+1)%4 == i {
				g++
			}
			return g
		}))
		text = "gear " + name
		titles = append(titles, ranked(docs, text, text, sdk.Any, 20, func(a article) int {
			if category(a.Topic) == i {
				return 2
			}
			return 1
		}))
	}
	return
}

func (r *report) catalog(b *runner, docs []article) {
	draw := order(len(docs))
	groups, features, titles := catalogQueries(docs)
	if !r.measure("sku", r.Samples, 1, 0, func(i int) sample {
		id := docs[draw[i%len(draw)]].ID
		return b.lookup(exact(id, id, 1), false)
	}) {
		return
	}
	if !r.measure("category", r.Samples, 1, 0, func(i int) sample { return b.lookup(groups[category(i)], false) }) {
		return
	}
	if !r.measure("attributes", r.Samples, 1, 0, func(i int) sample { return b.lookup(features[i%len(features)], false) }) {
		return
	}
	r.measure("catalog_titles", r.Samples, 1, 0, func(i int) sample { return b.lookup(titles[i%len(titles)], true) })
}

// Each complete block of 22 manuals spans four equipment families with
// different numbers of regional editions.
func family(i int) int {
	group := 4 * (i / 22)
	switch n := i % 22; {
	case n == 0:
		return group
	case n < 4:
		return group + 1
	case n < 11:
		return group + 2
	default:
		return group + 3
	}
}

var instructions = []string{
	"Inspect the intake filter before starting the pump. Record the inlet pressure on the maintenance sheet and check the retaining clip.",
	"電源を切ってから接続部の汚れを落としてください。配線の向きと固定ねじの状態を点検し、カバーを閉じます。",
	"Compruebe la posición de la válvula de retorno y el nivel del depósito. Anote cualquier cambio de presión en la hoja de servicio.",
	"Prüfen Sie die Markierung am Gehäuse und die Temperatur des Lagers. Tauschen Sie beschädigte Dichtungen vor der Inbetriebnahme aus.",
	"장치를 다시 시작하기 전에 연결 케이블의 위치를 확인하고 측정값을 기록하십시오. 점검 후 덮개를 닫습니다.",
	"Vérifiez le niveau de liquide et la position du raccord. Comparez la température avec la plage indiquée dans le tableau de référence.",
	"افحص الوصلات قبل إعادة تشغيل الجهاز وسجل قراءة الضغط في دفتر الصيانة. تأكد من إغلاق الغطاء بعد انتهاء العمل.",
	"检查进气口和连接管的状态，确认设备编号与记录一致。重新接通电源后记录指示灯的状态和温度。",
}

func manual(i int) article {
	target := (9 + i%7) * 1024
	var body strings.Builder
	body.Grow(target + 512)
	fmt.Fprintf(&body, "Fault%08d. Protocol%06d 検査 手順。\n", i, family(i))
	for j := 0; body.Len() < target; j++ {
		fmt.Fprintf(&body, "Section %d. %s\nReference reading %d kPa at %d °C.\n", j+1,
			instructions[(i*3+j+j/7)%len(instructions)], 80+(i+7*j)%91, 15+(i+j)%18)
	}
	return article{ID: fmt.Sprintf("manual%08d", i), Topic: family(i),
		Title: fmt.Sprintf("Pump station %d · Field service manual · Edition %d", family(i), i+1), Body: body.String()}
}

func (r *report) manuals(b *runner, docs []article) {
	draw := order(len(docs))
	for _, name := range []string{"manual_first", "manual_reverse"} {
		if !r.measure(name, len(docs), 1, 0, func(i int) sample {
			if name == "manual_reverse" {
				i = len(draw) - 1 - i
			}
			return b.verify(docs[draw[i]], 1, false)
		}) {
			return
		}
	}
	if !r.measure("manual_rare", r.Samples, 1, 0, func(i int) sample {
		j := draw[i%len(draw)]
		return b.lookup(exact(fmt.Sprintf("fault%08d", j), docs[j].ID, 1), false)
	}) {
		return
	}
	groups := make([]question, len(docs)/22*4)
	for j := range groups {
		text := fmt.Sprintf("protocol%06d 検査 手順", j)
		start := j / 4 * 22
		groups[j] = ranked(docs[start:start+22], text, text, sdk.Phrase, 10, func(a article) int {
			if a.Topic == j {
				return 1
			}
			return 0
		})
	}
	r.measure("manual_phrase", r.Samples, 1, 0, func(i int) sample { return b.lookup(groups[i%len(groups)], false) })
}
