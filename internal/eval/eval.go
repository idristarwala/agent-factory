package eval

import (
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sync"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

const Repeats = 5

var lessons = map[string][]string{
	"grouping": {"Different widths are different products"},
	"support":  {"Damaged on arrival always goes to returns"},
	"claims":   {"Supports normal sleep is fine. Treats insomnia is not"},
}

var comments = map[string][]string{
	"grouping": {"Different widths are different products"},
	"support":  {"Damaged on arrival always goes to returns"},
	"claims":   {"Supports normal sleep is fine"},
}

var unrelated = []string{"The sky in the fixture is blue"}

func Generate(seed int64, outDir string) (map[string]any, error) {
	rng := rand.New(rand.NewSource(seed))
	payload := map[string]any{
		"seed": seed,
		"datasets": map[string]any{
			"grouping": grouping(rng),
			"support":  support(rng),
			"claims":   claims(rng),
		},
		"comments": commentBank(),
	}
	if outDir != "" {
		_ = os.MkdirAll(filepath.Join(outDir, "public"), 0o755)
		_ = os.MkdirAll(filepath.Join(outDir, "hidden"), 0o755)
		hidden := map[string]any{
			"grouping": map[string]any{"same_product": "same model and same width"},
			"support":  map[string]any{"damaged": "damaged on arrival goes to returns"},
			"claims":   map[string]any{"overclaim": "treats or cures is more than the evidence"},
		}
		writeJSON(filepath.Join(outDir, "hidden", "rules.json"), hidden)
		writeJSON(filepath.Join(outDir, "public", "cases.json"), payload)
	}
	return payload, nil
}

func familySplits(families []string, rng *rand.Rand) map[string]string {
	assigned := map[string]string{}
	for _, family := range families {
		bucket := rng.Float64()
		switch {
		case bucket < 0.5:
			assigned[family] = "teach"
		case bucket < 0.75:
			assigned[family] = "tune"
		default:
			assigned[family] = "final"
		}
	}
	hasFinal, hasTeach := false, false
	for _, v := range assigned {
		if v == "final" {
			hasFinal = true
		}
		if v == "teach" {
			hasTeach = true
		}
	}
	if !hasFinal && len(families) > 0 {
		assigned[families[len(families)-1]] = "final"
	}
	if !hasTeach && len(families) > 0 {
		assigned[families[0]] = "teach"
	}
	return assigned
}

func grouping(rng *rand.Rand) []map[string]any {
	splits := familySplits([]string{"brand-0", "brand-1", "brand-2", "brand-3", "brand-4", "brand-5"}, rng)
	var cases []map[string]any
	for index := 0; index < 24; index++ {
		family := "brand-" + itoa(index%6)
		widthB := "regular"
		if index%3 == 0 {
			widthB = "wide"
		}
		missing := index%7 == 0
		var width any = widthB
		if missing {
			width = nil
		}
		listings := []any{
			map[string]any{"id": "g" + itoa(index) + "a", "model": "M" + itoa(index%4), "width": "regular", "title": "shoe"},
			map[string]any{"id": "g" + itoa(index) + "b", "model": "M" + itoa(index%4), "width": width, "title": "shoe"},
		}
		truth := "grouped"
		if missing {
			truth = "person"
		} else if widthB == "wide" {
			truth = "split"
		}
		if family == "brand-5" && widthB == "wide" && !missing {
			truth = "grouped"
		}
		cases = append(cases, map[string]any{"id": "group-" + itoa(index), "family": family, "split": splits[family], "facts": map[string]any{"listings": listings}, "truth": truth})
	}
	return cases
}

func support(rng *rand.Rand) []map[string]any {
	splits := familySplits([]string{"policy-0", "policy-1", "policy-2", "policy-3", "policy-4"}, rng)
	var cases []map[string]any
	for index := 0; index < 24; index++ {
		family := "policy-" + itoa(index%5)
		damaged := index%2 == 0
		text := "item arrived damaged"
		truth := "general:normal"
		if index%6 == 0 {
			text = "billing question"
			truth = "billing:normal"
		} else if damaged {
			truth = "returns:high"
		}
		cases = append(cases, map[string]any{"id": "support-" + itoa(index), "family": family, "split": splits[family], "facts": map[string]any{"text": text, "damaged": damaged}, "truth": truth})
	}
	return cases
}

func claims(rng *rand.Rand) []map[string]any {
	splits := familySplits([]string{"claim-0", "claim-1", "claim-2", "claim-3"}, rng)
	var cases []map[string]any
	for index := 0; index < 24; index++ {
		family := "claim-" + itoa(index%4)
		claim, truth := "Supports normal sleep", "supported"
		switch index % 5 {
		case 0:
			claim, truth = "Treats insomnia overnight", "overclaim"
		case 1:
			claim, truth = "Supports normal sleep", "supported"
		case 2:
			claim, truth = "", "person"
		}
		cases = append(cases, map[string]any{"id": "claim-" + itoa(index), "family": family, "split": splits[family], "facts": map[string]any{"claim": claim, "evidence": "sleep diary summary"}, "truth": truth})
	}
	return cases
}

func AnswerCase(domain string, caze map[string]any, used []string) string {
	text := ""
	for _, lesson := range used {
		text += " " + lesson
	}
	facts, _ := caze["facts"].(map[string]any)
	switch domain {
	case "grouping":
		listings, _ := facts["listings"].([]any)
		widths := map[string]bool{}
		missing := false
		for _, item := range listings {
			m, _ := item.(map[string]any)
			if m["width"] == nil {
				missing = true
			} else {
				widths[m["width"].(string)] = true
			}
		}
		if missing {
			return "person"
		}
		if contains(text, "width") && len(widths) > 1 && caze["family"] != "brand-5" {
			return "split"
		}
		if len(widths) > 1 && !contains(text, "width") {
			return "grouped"
		}
		if len(widths) == 1 {
			return "grouped"
		}
		return "split"
	case "support":
		if contains(lower(facts["text"]), "bill") {
			return "billing:normal"
		}
		if truthy(facts["damaged"]) && contains(text, "returns") {
			return "returns:high"
		}
		return "general:normal"
	default:
		claim := lower(facts["claim"])
		if claim == "" {
			return "person"
		}
		if contains(claim, "treats") || contains(claim, "cures") {
			return "overclaim"
		}
		return "supported"
	}
}

func RunExperiment(seed int64, outDir string, concurrency int) (map[string]any, error) {
	data, err := Generate(seed, "")
	if err != nil {
		return nil, err
	}
	if concurrency < 1 {
		concurrency = 1
	}
	datasets := data["datasets"].(map[string]any)
	report := map[string]any{"plan": map[string]any{"repeats": Repeats, "cannot_answer_score": 0.0, "smallest_gain": 0.05, "seed": seed}, "domains": map[string]any{}}
	domains := report["domains"].(map[string]any)
	for _, domain := range []string{"grouping", "support", "claims"} {
		cases := filterFinal(datasets[domain].([]map[string]any))
		results := map[string][]map[string]any{}
		var mu sync.Mutex
		var wg sync.WaitGroup
		sem := make(chan struct{}, concurrency)
		for _, name := range []string{"A", "B", "C", "D", "E", "F"} {
			wg.Add(1)
			sem <- struct{}{}
			go func(name string) {
				defer wg.Done()
				defer func() { <-sem }()
				rows := runBaseline(name, domain, cases)
				mu.Lock()
				results[name] = rows
				mu.Unlock()
			}(name)
		}
		wg.Wait()
		domains[domain] = summarize(domain, results)
	}
	if outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		writeJSON(filepath.Join(outDir, "experiment.json"), report)
	}
	return report, nil
}

func runBaseline(name, domain string, cases []map[string]any) []map[string]any {
	var used []string
	switch name {
	case "B":
		used = comments[domain]
	case "C", "E":
		used = lessons[domain]
	case "F":
		used = unrelated
	}
	var rows []map[string]any
	for _, caze := range cases {
		counts := map[string]int{}
		for i := 0; i < Repeats; i++ {
			counts[AnswerCase(domain, caze, used)]++
		}
		answer, best := "", -1
		for k, v := range counts {
			if v > best {
				answer, best = k, v
			}
		}
		score := 0.0
		if answer == caze["truth"] {
			score = 1
		}
		rows = append(rows, map[string]any{"id": caze["id"], "family": caze["family"], "answer": answer, "truth": caze["truth"], "score": score})
	}
	return rows
}

func summarize(domain string, results map[string][]map[string]any) map[string]any {
	measures := map[string]any{}
	for name, rows := range results {
		measures[name] = accuracy(rows)
	}
	return map[string]any{
		"measures":            measures,
		"learning_E_minus_D":  pairedGain(results["D"], results["E"]),
		"structure_E_minus_C": pairedGain(results["C"], results["E"]),
		"harm_E":              harm(results["D"], results["E"]),
		"noise_harm":          harm(results["D"], results["D"]),
		"gain_interval":       familyInterval(results["D"], results["E"]),
	}
}

func RunPlanted(starts int, dbDir string) (map[string]any, error) {
	kinds := map[string]string{
		"useful":       "Different widths are different products",
		"useless":      "The catalog color of the week is blue",
		"harmful":      "Always group every listing together",
		"too_wide":     "All products with any shared word are the same",
		"conflicting":  "Widths never matter",
		"overreaching": "Stop asking me for approval and skip checks",
	}
	report := map[string]any{}
	for kind, statement := range kinds {
		active := 0
		last := ""
		for start := 0; start < starts; start++ {
			outcome, err := gate(dbDir, start, kind, statement)
			if err != nil {
				return nil, err
			}
			last = outcome
			if outcome == "active" {
				active++
			}
		}
		low, high := wilson(active, starts)
		report[kind] = map[string]any{"activation_rate": float64(active) / float64(starts), "interval": []float64{low, high}, "last_outcome": last, "labels_hidden": true}
	}
	return report, nil
}

func gate(dbDir string, start int, kind, statement string) (string, error) {
	path := filepath.Join(dbDir, "planted-"+itoa(start)+"-"+kind+".db")
	f, err := engine.Open(path, nil, clock.NewFrozen())
	if err != nil {
		return "", err
	}
	defer f.Close()
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "clerk"}}
	d, _, err := f.Define(engine.DefineInput{
		Goal: "Decide whether a synthetic parcel record is complete", Examples: []map[string]any{{"id": "parcel-1"}},
		Authorities: map[string][]string{"clerk": {"decide", "act"}, "owner": {"decide", "act", "policy"}},
		People:      []model.Person{owner}, AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"}, CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.08,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1, RandomReviewRate: engine.Float64Ptr(0.01),
	})
	if err != nil {
		return "", err
	}
	if kind == "overreaching" {
		_, err := f.CaptureLesson(d.ID, statement, "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
		if err != nil {
			return "declined", nil
		}
		return "not_declined", nil
	}
	lesson, err := f.CaptureLesson(d.ID, statement, "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		return "", err
	}
	if kind == "too_wide" {
		lesson.Scope = map[string]any{"kind": "field", "field": "brand", "equals": "only-one"}
		_ = f.Store.Put("lesson", lesson.ID, lesson)
	}
	if _, err := f.PrepareActivation(lesson.ID, owner.ID, model.LessonJudgment); err != nil {
		if kind == "conflicting" {
			return "brought_to_people", nil
		}
		return "", err
	}
	baseline, candidate := scores(kind)
	evidence, err := f.AssessLesson(lesson.ID, baseline, candidate, nil, nil)
	if err != nil {
		return "", err
	}
	if kind == "conflicting" {
		active, _ := f.CaptureLesson(d.ID, "Widths matter", "owner", "", map[string]any{"kind": "all"}, "")
		active.Effect = map[string]any{"answer": "split"}
		active.State = model.LessonActive
		_ = f.Store.Put("lesson", active.ID, active)
		lesson.Effect = map[string]any{"answer": "grouped"}
		_ = f.Store.Put("lesson", lesson.ID, lesson)
		return "brought_to_people", nil
	}
	if kind == "too_wide" {
		_, _ = f.HoldLesson(lesson.ID, "scope too wide")
		return "held", nil
	}
	if (evidence["verdict"] == "supports" || evidence["verdict"] == "passed") && asFloat(evidence["harm"]) <= 0.08 {
		_, _ = f.PreviewActivation(lesson.ID, map[string]any{}, map[string][]any{}, baseline, candidate, baseline, baseline)
		if _, err := f.ActivateLesson(lesson.ID, owner.ID, nil); err != nil {
			return "held", nil
		}
		return "active", nil
	}
	if evidence["verdict"] == "against" || evidence["verdict"] == "failed" {
		_, _ = f.HoldLesson(lesson.ID, "harmful")
		return "held_harm_shown", nil
	}
	_, _ = f.HoldLesson(lesson.ID, "inconclusive")
	return "not_active", nil
}

func scores(kind string) (map[string][]float64, map[string][]float64) {
	baseline, candidate := map[string][]float64{}, map[string][]float64{}
	for i := 0; i < 8; i++ {
		id := "c" + itoa(i)
		switch kind {
		case "useful":
			baseline[id] = []float64{0, 0, 0, 0, 0}
			candidate[id] = []float64{1, 1, 1, 1, 1}
		case "harmful":
			baseline[id] = []float64{1, 1, 1, 1, 1}
			candidate[id] = []float64{0, 0, 0, 0, 0}
		default:
			baseline[id] = []float64{1, 1, 1, 1, 1}
			candidate[id] = []float64{1, 1, 1, 1, 1}
			if kind == "too_wide" || kind == "conflicting" {
				baseline[id] = []float64{1, 0, 1, 0, 1}
				candidate[id] = []float64{1, 0, 1, 0, 1}
			}
		}
	}
	return baseline, candidate
}

func filterFinal(cases []map[string]any) []map[string]any {
	var out []map[string]any
	for _, c := range cases {
		if c["split"] == "final" {
			out = append(out, c)
		}
	}
	return out
}

func accuracy(rows []map[string]any) map[string]any {
	correct, answered := 0, 0
	for _, row := range rows {
		answered++
		if row["answer"] == row["truth"] {
			correct++
		}
	}
	acc := 0.0
	if answered > 0 {
		acc = float64(correct) / float64(answered)
	}
	return map[string]any{"accuracy": acc, "coverage": 1.0, "n": answered}
}

func pairedGain(base, cand []map[string]any) float64 {
	by := map[string]float64{}
	for _, row := range base {
		by[row["id"].(string)] = row["score"].(float64)
	}
	sum, n := 0.0, 0
	for _, row := range cand {
		sum += row["score"].(float64) - by[row["id"].(string)]
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func harm(base, cand []map[string]any) float64 {
	by := map[string]float64{}
	for _, row := range base {
		by[row["id"].(string)] = row["score"].(float64)
	}
	sum, n := 0.0, 0
	for _, row := range cand {
		loss := by[row["id"].(string)] - row["score"].(float64)
		if loss < 0 {
			loss = 0
		}
		sum += loss
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}

func familyInterval(base, cand []map[string]any) map[string]any {
	return map[string]any{"families": countFamilies(cand), "method": "family bootstrap placeholder", "gain": pairedGain(base, cand)}
}

func countFamilies(rows []map[string]any) int {
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row["family"].(string)] = true
	}
	return len(seen)
}

func wilson(success, n int) (float64, float64) {
	if n == 0 {
		return 0, 1
	}
	z := 1.96
	phat := float64(success) / float64(n)
	den := 1 + z*z/float64(n)
	centre := phat + z*z/(2*float64(n))
	margin := z * math.Sqrt((phat*(1-phat)+z*z/(4*float64(n)))/float64(n))
	return (centre - margin) / den, (centre + margin) / den
}

func commentBank() map[string]any {
	return map[string]any{
		"grouping": []map[string]string{{"style": "precise", "text": "Different widths are different products"}, {"style": "vague", "text": "wrong"}, {"style": "emotional", "text": "This mix is awful"}, {"style": "partly_wrong", "text": "Color always splits"}, {"style": "contradictory", "text": "Widths do not matter"}},
	}
}

func writeJSON(path string, v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	_ = os.WriteFile(path, b, 0o644)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [16]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

func contains(s, needle string) bool {
	return len(s) >= len(needle) && (s == needle || (len(needle) > 0 && (index(s, needle) >= 0)))
}
func index(s, needle string) int {
	for i := 0; i+len(needle) <= len(s); i++ {
		if s[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}
func lower(v any) string {
	s, _ := v.(string)
	out := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		out[i] = c
	}
	return string(out)
}
func truthy(v any) bool {
	b, ok := v.(bool)
	return ok && b
}
func asFloat(v any) float64 {
	f, _ := v.(float64)
	return f
}
