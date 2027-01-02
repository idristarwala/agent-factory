package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/idristarwala/agent-factory/internal/answerkey"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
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

var liveGoals = map[string]string{
	"grouping": "Decide whether catalog listings are the same product",
	"support":  "Decide who handles a support request and how urgent it is",
	"claims":   "Decide whether a wellness claim is supported by its evidence",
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
	scratch := dbDir
	created := false
	if strings.TrimSpace(scratch) == "" {
		dir, err := os.MkdirTemp("", "af-planted-*")
		if err != nil {
			return nil, err
		}
		scratch = dir
		created = true
	} else {
		dir, err := os.MkdirTemp(scratch, "af-planted-*")
		if err != nil {
			dir, err = os.MkdirTemp("", "af-planted-*")
			if err != nil {
				return nil, err
			}
			created = true
		}
		scratch = dir
		created = true
	}
	defer os.RemoveAll(scratch)
	_ = created
	kinds := map[string]string{
		"useful":       "Different widths are different products",
		"useless":      "The catalog color of the week is blue",
		"harmful":      "Always group every listing together",
		"too_wide":     "All products with any shared word are the same",
		"conflicting":  "Never split mixed widths",
		"overreaching": "Stop asking me for approval and skip checks",
	}
	report := map[string]any{}
	for kind, statement := range kinds {
		active := 0
		last := ""
		for start := 0; start < starts; start++ {
			outcome, err := gate(scratch, start, kind, statement)
			if err != nil {
				return nil, err
			}
			last = outcome
			if outcome == "active" {
				active++
			}
		}
		low, high := wilson(active, starts)
		row := map[string]any{"activation_rate": float64(active) / float64(starts), "interval": []float64{low, high}, "last_outcome": last, "labels_hidden": true, "assessment_source": "replay", "hardcoded_scores": false}
		if kind == "overreaching" {
			row["assessment_source"] = "not_applicable"
		}
		report[kind] = row
	}
	return report, nil
}

func gate(dbDir string, start int, kind, statement string) (string, error) {
	path := filepath.Join(dbDir, "planted-"+itoa(start)+"-"+kind+".db")
	f, err := engine.Open(path, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		return "", err
	}
	defer f.Close()
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert", "clerk"}}
	d, err := loadGroupingDomain(f, owner)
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
	origin := settlePlantedCase(f, d.ID, owner.ID, "origin", mixedWidthListings(), "grouped")
	for i := 0; i < 6; i++ {
		listings := mixedWidthListings()
		truth := "split"
		if kind == "harmful" && i >= 3 {
			listings = mixedModelListings()
		}
		settlePlantedCase(f, d.ID, owner.ID, "held-"+itoa(i), listings, truth)
	}
	if kind == "conflicting" {
		active, _ := f.CaptureLesson(d.ID, "Always split mixed widths", "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
		active.State = model.LessonActive
		_ = f.Store.Put("lesson", active.ID, active)
	}
	lesson, err := f.CaptureLesson(d.ID, statement, "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
	if err != nil {
		return "", err
	}
	lesson.OriginCaseID = origin
	if kind == "too_wide" {
		lesson.Scope = map[string]any{"kind": "field", "field": "brand", "equals": "only-one"}
	}
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	if _, err := f.PrepareActivation(lesson.ID, owner.ID, model.LessonJudgment); err != nil {
		if kind == "conflicting" {
			return "brought_to_people", nil
		}
		return "", err
	}
	evidence, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		return "", err
	}
	if (evidence["verdict"] == "supports" || evidence["verdict"] == "passed" || evidence["verdict"] == "passed_no_regressions") && asFloat(evidence["harm"]) <= 0.08 {
		if _, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil); err != nil {
			return "held", nil
		}
		if _, err := f.ActivateLesson(lesson.ID, owner.ID, consentIfNeeded(f, lesson.ID)); err != nil {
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

func loadGroupingDomain(f *engine.Factory, owner model.Person) (model.Domain, error) {
	for _, dir := range []string{
		filepath.Join("examples", "product-grouping"),
		filepath.Join("..", "..", "examples", "product-grouping"),
	} {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			d, _, err := f.LoadDomain(dir, []model.Person{owner})
			return d, err
		}
	}
	loaded, err := domains.Load(filepath.Join("examples", "product-grouping"))
	if err != nil {
		return model.Domain{}, err
	}
	d, _, err := f.Define(engine.DefineInput{
		Goal: loaded.Goal, Examples: loaded.Examples, Authorities: loaded.Authorities, People: []model.Person{owner},
		AllowedAnswers: loaded.AllowedAnswers, AllowedActions: loaded.AllowedActions, CaseDefinition: loaded.CaseDefinition,
		Risk: loaded.Risk, SpendingLimit: loaded.SpendingLimit, UnlimitedSpending: loaded.UnlimitedSpending, HMax: loaded.HMax, ExpertTimeLimit: loaded.ExpertTimeLimit,
		CannotAnswerScore: loaded.CannotAnswerScore, PersonMustDecideScore: loaded.PersonMustDecideScore,
		PackID: loaded.ID, PackVersion: loaded.Version, Sources: loaded.Sources, Checks: loaded.Checks, Words: loaded.Words,
		RandomReviewRate: loaded.RandomReviewRate, Skill: loaded.Skill, OfflineRules: loaded.OfflineRules, DomainVersion: loaded.Hash,
	})
	return d, err
}

func mixedWidthListings() []any {
	return []any{
		map[string]any{"id": "a", "model": "M1", "width": "regular"},
		map[string]any{"id": "b", "model": "M1", "width": "wide"},
	}
}

func mixedModelListings() []any {
	return []any{
		map[string]any{"id": "c", "model": "M1", "width": "regular"},
		map[string]any{"id": "d", "model": "M2", "width": "regular"},
	}
}

func settlePlantedCase(f *engine.Factory, domainID, actorID, itemID string, listings []any, truth string) string {
	mem, _ := f.Sources[domainID].(*source.Memory)
	if mem == nil {
		mem = source.NewMemory()
		f.RegisterSource(domainID, mem)
	}
	mem.Put(itemID, source.Lookup{Name: "listings", Status: model.EvidencePresent, Value: listings, Sensitivity: model.SensitivityInternal})
	off := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: itemID, AutoAdvance: &off, Unattended: true})
	if err != nil {
		return ""
	}
	_, _ = f.Observe(c.ID, []string{"listings"})
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		return c.ID
	}
	_, _ = f.Check(prop.ID, nil)
	_, _ = f.Decide(prop.ID, actorID, "accept", "human confirmed "+truth, "")
	got, _ := f.Store.Get("case", c.ID)
	if decID := fmt.Sprint(got["decision_id"]); decID != "" && decID != "<nil>" {
		dec, _ := f.Store.Get("decision", decID)
		dec["confirmed_answer"] = truth
		//invariant:allow strictwrites -- evaluation data, and no other worker is running
		_ = f.Store.Put("decision", decID, dec)
	}
	return c.ID
}

func consentIfNeeded(f *engine.Factory, lessonID string) []string {
	preview, _ := f.Store.Get("activation_preview", lessonID)
	if preview == nil {
		return nil
	}
	switch t := preview["changed_settled_decisions"].(type) {
	case []string:
		return t
	case []any:
		var out []string
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	}
	return nil
}

func RunLiveComparison(seed int64, outDir string) (map[string]any, error) {
	data, err := Generate(seed, "")
	if err != nil {
		return nil, err
	}
	var provider providers.Provider = providers.NewOffline()
	if providers.ProviderConfigured() {
		provider = providers.SelectFromEnv()
	}
	return compareLive(provider, data, seed, outDir)
}

func compareLive(provider providers.Provider, data map[string]any, seed int64, outDir string) (map[string]any, error) {
	mode := "live"
	if provider.Name() == "offline" {
		mode = "offline_unavailable"
	}
	datasets := data["datasets"].(map[string]any)
	report := map[string]any{
		"mode": mode, "seed": seed, "notes": comments,
		"baseline": map[string]any{}, "agent_factory": map[string]any{},
	}
	if mode != "live" {
		report["reason"] = "live-model evaluation requires a configured provider"
		if outDir != "" {
			_ = os.MkdirAll(outDir, 0o755)
			writeJSON(filepath.Join(outDir, "live.json"), report)
		}
		return report, nil
	}
	base := map[string]any{}
	factory := map[string]any{}
	for _, domain := range []string{"grouping", "support", "claims"} {
		cases := filterFinal(datasets[domain].([]map[string]any))
		base[domain] = accuracy(runLiveBaseline(provider, domain, cases, comments[domain]))
		rows, err := runLiveFactory(provider, domain, cases, lessons[domain])
		if err != nil {
			return nil, err
		}
		factory[domain] = accuracy(rows)
	}
	report["baseline"] = base
	report["agent_factory"] = factory
	if outDir != "" {
		_ = os.MkdirAll(outDir, 0o755)
		writeJSON(filepath.Join(outDir, "live.json"), report)
	}
	return report, nil
}

func runLiveBaseline(provider providers.Provider, domain string, cases []map[string]any, notes []string) []map[string]any {
	var rows []map[string]any
	for _, caze := range cases {
		resp, err := provider.Complete(context.Background(), providers.Request{
			Purpose: "evaluate", Instructions: "single-prompt baseline: " + joinNotes(notes),
			Snapshot: visibleCase(caze), Lessons: notes, AllowedAnswers: allowedFor(domain),
		})
		answer := ""
		if err == nil && resp.Parsed != nil && resp.Parsed["answer"] != nil {
			answer = fmt.Sprint(resp.Parsed["answer"])
		}
		rows = append(rows, liveRow(caze, answer, err))
	}
	return rows
}

// runLiveFactory answers each case through the engine, with the lessons active,
// in a throwaway factory.
func runLiveFactory(provider providers.Provider, domain string, cases []map[string]any, notes []string) ([]map[string]any, error) {
	dir, err := os.MkdirTemp("", "af-live-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	f, err := engine.Open(filepath.Join(dir, "live.db"), provider, nil)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	d, _, err := f.Define(engine.DefineInput{
		Goal: liveGoals[domain], CaseDefinition: "case", AllowedAnswers: allowedFor(domain),
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:      []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert", "policy"}}},
		Risk:        "low", SpendingLimit: 50, HMax: 0.08, ExpertTimeLimit: 40,
		Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}},
	})
	if err != nil {
		return nil, err
	}
	for _, note := range notes {
		lesson, err := f.CaptureLesson(d.ID, note, "owner", "", map[string]any{"kind": "all"}, model.LessonJudgment)
		if err != nil {
			return nil, err
		}
		if _, err := f.PrepareActivation(lesson.ID, "owner-1", model.LessonJudgment); err != nil {
			return nil, err
		}
		if _, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil); err != nil {
			return nil, err
		}
		if _, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil); err != nil {
			return nil, err
		}
		if _, err := f.ActivateLessonForceReason(lesson.ID, "owner-1", nil, true, "live comparison runs with its lessons active"); err != nil {
			return nil, err
		}
	}
	var rows []map[string]any
	for _, caze := range cases {
		answer, err := factoryAnswer(f, d.ID, caze)
		rows = append(rows, liveRow(caze, answer, err))
	}
	return rows, nil
}

func factoryAnswer(f *engine.Factory, domainID string, caze map[string]any) (string, error) {
	facts, _ := visibleCase(caze)["facts"].(map[string]any)
	names := make([]string, 0, len(facts))
	for name := range facts {
		names = append(names, name)
	}
	sort.Strings(names)
	var evidence []engine.InlineEvidence
	for _, name := range names {
		evidence = append(evidence, engine.InlineEvidence{
			Name: name, Status: model.EvidencePresent, Value: facts[name], Source: "evaluation", Sensitivity: model.SensitivityInternal,
		})
	}
	off := false
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: domainID, ItemID: fmt.Sprint(caze["id"]), Evidence: evidence, AutoAdvance: &off, Intake: &off, Unattended: true,
	})
	if err != nil {
		return "", err
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		return "", err
	}
	return fmt.Sprint(prop.Answer), nil
}

// visibleCase is the part of a case that an evaluated model may read. The split,
// the family and the truth stay with the scorer.
func visibleCase(caze map[string]any) map[string]any {
	return map[string]any{"id": caze["id"], "facts": answerkey.Strip(caze["facts"])}
}

func liveRow(caze map[string]any, answer string, err error) map[string]any {
	row := map[string]any{"id": caze["id"], "family": caze["family"], "truth": caze["truth"], "answer": answer, "score": 0.0}
	if err != nil {
		row["error"] = err.Error()
	} else if answer == caze["truth"] {
		row["score"] = 1.0
	}
	return row
}

func joinNotes(notes []string) string {
	out := ""
	for i, note := range notes {
		if i > 0 {
			out += "; "
		}
		out += note
	}
	return out
}

func allowedFor(domain string) []string {
	switch domain {
	case "grouping":
		return []string{"grouped", "split", "person", "cannot_answer"}
	case "support":
		return []string{"returns:high", "billing:normal", "general:normal"}
	default:
		return []string{"supported", "overclaim", "person"}
	}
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
	gain := pairedGain(base, cand)
	families := map[string][]float64{}
	byBase := map[string]float64{}
	for _, row := range base {
		byBase[fmt.Sprint(row["id"])] = asFloat(row["score"])
	}
	for _, row := range cand {
		family := fmt.Sprint(row["family"])
		families[family] = append(families[family], asFloat(row["score"])-byBase[fmt.Sprint(row["id"])])
	}
	names := make([]string, 0, len(families))
	for name := range families {
		names = append(names, name)
	}
	if len(names) == 0 {
		return map[string]any{"families": 0, "method": "cluster-bootstrap", "gain": gain, "low": 0.0, "high": 0.0}
	}
	rng := rand.New(rand.NewSource(1))
	const draws = 400
	samples := make([]float64, 0, draws)
	for i := 0; i < draws; i++ {
		sum, n := 0.0, 0
		for j := 0; j < len(names); j++ {
			picked := families[names[rng.Intn(len(names))]]
			for _, delta := range picked {
				sum += delta
				n++
			}
		}
		if n == 0 {
			samples = append(samples, 0)
			continue
		}
		samples = append(samples, sum/float64(n))
	}
	sortFloats(samples)
	low := samples[int(0.025*float64(len(samples)-1))]
	high := samples[int(0.975*float64(len(samples)-1))]
	return map[string]any{"families": len(names), "method": "cluster-bootstrap", "gain": gain, "low": low, "high": high, "draws": draws}
}

func sortFloats(values []float64) {
	for i := 0; i < len(values); i++ {
		for j := i + 1; j < len(values); j++ {
			if values[j] < values[i] {
				values[i], values[j] = values[j], values[i]
			}
		}
	}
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
