package quickstart

import (
	"io/fs"
	"os"
	"path/filepath"

	"time"

	"github.com/idristarwala/agent-factory/examples"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

func Run(dbPath, examplesDir string) (map[string]any, error) {
	started := time.Now()
	if dbPath == "" {
		dbPath = filepath.Join(".agent-factory", "quickstart.db")
	}
	provider := selectProvider()
	f, err := engine.Open(dbPath, provider, nil)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert"}}
	loaded, cleanup, err := loadStarter(examplesDir)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	d, _, err := f.Define(engine.DefineInput{
		Goal: loaded.Goal, Examples: loaded.Examples, Authorities: loaded.Authorities, People: []model.Person{owner},
		AllowedAnswers: loaded.AllowedAnswers, AllowedActions: loaded.AllowedActions, CaseDefinition: loaded.CaseDefinition,
		Risk: loaded.Risk, SpendingLimit: loaded.SpendingLimit, UnlimitedSpending: loaded.UnlimitedSpending, HMax: loaded.HMax, ExpertTimeLimit: loaded.ExpertTimeLimit,
		CannotAnswerScore: loaded.CannotAnswerScore, PersonMustDecideScore: loaded.PersonMustDecideScore,
		PackID: loaded.ID, PackVersion: loaded.Version, Sources: loaded.Sources, Checks: loaded.Checks, Words: loaded.Words,
		RandomReviewRate: loaded.RandomReviewRate, Skill: loaded.Skill, OfflineRules: loaded.OfflineRules, DomainVersion: loaded.Hash,
	})
	if err != nil {
		return nil, err
	}
	src := source.NewMemory()
	src.Put("set-1", source.Lookup{Name: "listings", Status: model.EvidencePresent, Value: []any{
		map[string]any{"id": "a", "model": "M1", "width": "regular"},
		map[string]any{"id": "b", "model": "M1", "width": "wide"},
	}, Sensitivity: model.SensitivityInternal})
	src.Put("set-2", source.Lookup{Name: "listings", Status: model.EvidencePresent, Value: []any{
		map[string]any{"id": "c", "model": "M2", "width": "regular"},
		map[string]any{"id": "d", "model": "M2", "width": "wide"},
	}, Sensitivity: model.SensitivityInternal})
	f.RegisterSource(d.ID, src)
	first, err := admitDemoCase(f, d.ID, "set-1")
	if err != nil {
		return nil, err
	}
	if _, err := f.Observe(first.ID, []string{"listings"}); err != nil {
		return nil, err
	}
	proposal, err := f.Propose(first.ID, "")
	if err != nil {
		return nil, err
	}
	if _, err := f.Check(proposal.ID, nil); err != nil {
		return nil, err
	}
	if _, err := f.Decide(proposal.ID, owner.ID, "accept", "looks grouped", ""); err != nil {
		return nil, err
	}
	feedback, err := f.RecordFeedback(owner.ID, "Different widths are different products", map[string]any{"proposal_id": proposal.ID}, first.ID, proposal.ID, "split")
	if err != nil {
		return nil, err
	}
	for i := 3; i <= 8; i++ {
		item := "set-" + string(rune('0'+i))
		src.Put(item, source.Lookup{Name: "listings", Status: model.EvidencePresent, Value: []any{
			map[string]any{"id": "e", "model": "M3", "width": "regular"},
			map[string]any{"id": "f", "model": "M3", "width": "wide"},
		}, Sensitivity: model.SensitivityInternal})
		held, err := admitDemoCase(f, d.ID, item)
		if err != nil {
			return nil, err
		}
		if _, err := f.Observe(held.ID, []string{"listings"}); err != nil {
			return nil, err
		}
		heldProp, err := f.Propose(held.ID, "")
		if err != nil {
			return nil, err
		}
		if _, err := f.Check(heldProp.ID, nil); err != nil {
			return nil, err
		}
		if _, err := f.Decide(heldProp.ID, owner.ID, "accept", "human confirmed split", ""); err != nil {
			return nil, err
		}
		got, _ := f.Store.Get("case", held.ID)
		if decID, _ := got["decision_id"].(string); decID != "" {
			dec, _ := f.Store.Get("decision", decID)
			dec["confirmed_answer"] = "split"
			//invariant:allow strictwrites -- demo data, and no other worker is running
			_ = f.Store.Put("decision", decID, dec)
		}
	}
	lesson, err := f.CaptureLesson(d.ID, "Different widths are different products", "owner", "", map[string]any{"kind": "all"}, "")
	if err != nil {
		return nil, err
	}
	lesson.OriginCaseID = first.ID
	_ = f.Store.Put("lesson", lesson.ID, lesson)
	if _, err := f.PrepareActivation(lesson.ID, owner.ID, model.LessonJudgment); err != nil {
		return nil, err
	}
	assessed, err := f.AssessLesson(lesson.ID, nil, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	preview, err := f.PreviewActivation(lesson.ID, nil, nil, nil, nil, nil, nil)
	if err != nil {
		return nil, err
	}
	consent := consentIDs(preview["changed_settled_decisions"])
	if _, err := f.ActivateLesson(lesson.ID, owner.ID, consent); err != nil {
		return nil, err
	}
	later, err := admitDemoCase(f, d.ID, "set-2")
	if err != nil {
		return nil, err
	}
	if _, err := f.Observe(later.ID, []string{"listings"}); err != nil {
		return nil, err
	}
	laterProposal, err := f.Propose(later.ID, "")
	if err != nil {
		return nil, err
	}
	explained := f.Explain(laterProposal.ID)
	elapsed := time.Since(started).Seconds()
	outcome := ""
	if feedback.Outcome != nil {
		outcome = string(*feedback.Outcome)
	}
	result := map[string]any{
		"first_answer": proposal.Answer, "feedback": outcome, "later_answer": laterProposal.Answer,
		"reasons": laterProposal.Reasons, "explanation_has_configuration": explained["configuration"] != nil,
		"seconds": elapsed, "within_fifteen_minutes": elapsed < 15*60, "domain_id": d.ID,
		"provider": provider.Name(), "assessment_source": assessed["replay"],
		"assessment_verdict": assessed["verdict"], "assessment_invented": false,
	}
	if assessed["replay"] == true {
		result["assessment_source"] = "replay"
	}
	if provider.Name() == "offline" {
		result["mode"] = "scripted_demo"
		result["scripted"] = true
		result["demo"] = true
		result["label"] = "offline scripted demo; assessment scores come from replayed cases, not invented figures"
	} else {
		result["mode"] = "live"
		result["scripted"] = false
		result["demo"] = true
	}
	return result, nil
}

// admitDemoCase opens a scripted quickstart case as an unattended run.
// Interactive hybrid and human-governed jobs still pause for confirmation.
func admitDemoCase(f *engine.Factory, domainID, itemID string) (model.Case, error) {
	return f.AdmitCase(engine.AdmitOptions{DomainID: domainID, ItemID: itemID, Unattended: true})
}

func consentIDs(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		var out []string
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func selectProvider() providers.Provider {
	if providers.ProviderConfigured() {
		return providers.SelectFromEnv()
	}
	return providers.NewOffline()
}

func loadStarter(examplesDir string) (*domains.Domain, func(), error) {
	if examplesDir != "" {
		if _, err := os.Stat(filepath.Join(examplesDir, "product-grouping")); err == nil {
			loaded, err := domains.Load(filepath.Join(examplesDir, "product-grouping"))
			return loaded, func() {}, err
		}
	}
	dir, err := os.MkdirTemp("", "agent-factory-examples-*")
	if err != nil {
		return nil, func() {}, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := extractEmbed(dir); err != nil {
		cleanup()
		return nil, func() {}, err
	}
	loaded, err := domains.Load(filepath.Join(dir, "product-grouping"))
	if err != nil {
		cleanup()
		return nil, func() {}, err
	}
	return loaded, cleanup, nil
}

func extractEmbed(dest string) error {
	return fs.WalkDir(examples.FS, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(dest, path)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := examples.FS.ReadFile(path)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
}
