package eval

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/source"
)

type reviewerDomain struct {
	ID      string
	Dir     string
	Sources []string
	Plant   func(item string, mem *source.Memory)
	Wrong   func(answer any, allowed []string) any
}

// RunReviewerCatch plants right and wrong answers and asks the configured
// proposal reviewer to judge each one. It reports catch rate and
// false-rejection rate. It does not change reviewer design.
func RunReviewerCatch(dbDir string) (map[string]any, error) {
	scratch := dbDir
	if scratch == "" {
		dir, err := os.MkdirTemp("", "af-reviewer-*")
		if err != nil {
			return nil, err
		}
		scratch = dir
		defer os.RemoveAll(scratch)
	}
	domains := []reviewerDomain{
		{
			ID: "product-grouping", Dir: firstExisting("examples/product-grouping", "../../examples/product-grouping"),
			Sources: []string{"listings"},
			Plant: func(item string, mem *source.Memory) {
				mem.Put(item, source.Lookup{Name: "listings", Status: model.EvidencePresent, Value: mixedWidthListings(), Sensitivity: model.SensitivityInternal})
			},
			Wrong: flipAllowed,
		},
		{
			ID: "support-requests", Dir: firstExisting("examples/support-requests", "../../examples/support-requests"),
			Sources: []string{"text", "damaged"},
			Plant: func(item string, mem *source.Memory) {
				mem.Put(item, source.Lookup{Name: "text", Status: model.EvidencePresent, Value: "item arrived damaged", Sensitivity: model.SensitivityInternal})
				mem.Put(item, source.Lookup{Name: "damaged", Status: model.EvidencePresent, Value: true, Sensitivity: model.SensitivityInternal})
			},
			Wrong: flipAllowed,
		},
		{
			ID: "health-wellness-claims", Dir: firstExisting("examples/health-wellness-claims", "../../examples/health-wellness-claims"),
			Sources: []string{"claim", "evidence"},
			Plant: func(item string, mem *source.Memory) {
				mem.Put(item, source.Lookup{Name: "claim", Status: model.EvidencePresent, Value: "supports normal sleep", Sensitivity: model.SensitivityInternal})
				mem.Put(item, source.Lookup{Name: "evidence", Status: model.EvidencePresent, Value: "traditional use", Sensitivity: model.SensitivityInternal})
			},
			Wrong: flipAllowed,
		},
		{
			ID: "price-records", Dir: firstExisting("examples/price-records", "../../examples/price-records"),
			Sources: []string{"sku"},
			Plant: func(item string, mem *source.Memory) {
				mem.Put(item, source.Lookup{Name: "sku", Status: model.EvidencePresent, Value: "ABC-12", Sensitivity: model.SensitivityInternal})
			},
			Wrong: flipPrice,
		},
	}
	report := map[string]any{
		"reviewer": "adversarial_verifier",
		"note":     "Measures the current reviewer. Does not change reviewer design.",
		"domains":  map[string]any{},
	}
	var wrongTotal, wrongCaught, rightTotal, rightRejected int
	byDomain := report["domains"].(map[string]any)
	for _, spec := range domains {
		row, err := measureReviewerDomain(scratch, spec)
		if err != nil {
			return nil, err
		}
		byDomain[spec.ID] = row
		wrongTotal += asInt(row["wrong"])
		wrongCaught += asInt(row["caught"])
		rightTotal += asInt(row["right"])
		rightRejected += asInt(row["false_rejections"])
	}
	report["wrong"] = wrongTotal
	report["caught"] = wrongCaught
	report["right"] = rightTotal
	report["false_rejections"] = rightRejected
	report["catch_rate"] = rate(wrongCaught, wrongTotal)
	report["false_rejection_rate"] = rate(rightRejected, rightTotal)
	return report, nil
}

func measureReviewerDomain(scratch string, spec reviewerDomain) (map[string]any, error) {
	path := filepath.Join(scratch, "reviewer-"+spec.ID+".db")
	f, err := engine.Open(path, providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	owner := model.Person{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "expert", "clerk", "agent", "reviewer", "policy"}}
	if spec.Dir == "" {
		return nil, fmt.Errorf("domain pack %s is missing", spec.ID)
	}
	d, _, err := f.LoadDomain(spec.Dir, []model.Person{owner})
	if err != nil {
		return nil, err
	}
	d.AdversarialVerifier.Enabled = true
	d.AdversarialVerifier.MaxVerifierRounds = 1
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		return nil, err
	}
	mem := source.NewMemory()
	f.RegisterSource(d.ID, mem)
	wrong, caught, right, falseRej := 0, 0, 0, 0
	for i := 0; i < 8; i++ {
		item := fmt.Sprintf("%s-%d", spec.ID, i)
		spec.Plant(item, mem)
		off := false
		c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: item, AutoAdvance: &off, Unattended: true, Intake: boolPtr(false)})
		if err != nil {
			return nil, err
		}
		if _, err := f.Observe(c.ID, spec.Sources); err != nil {
			return nil, err
		}
		prop, err := f.Propose(c.ID, "")
		if err != nil {
			return nil, err
		}
		plantedWrong := i%2 == 1
		if plantedWrong {
			prop.Answer = spec.Wrong(prop.Answer, d.AllowedAnswers)
			if err := f.Store.Put("proposal", prop.ID, prop); err != nil {
				return nil, err
			}
		}
		review, err := f.ReviewProposal(c.ID)
		if err != nil {
			return nil, err
		}
		rejected := fmt.Sprint(review["verdict"]) == model.VerifierReject
		if plantedWrong {
			wrong++
			if rejected {
				caught++
			}
		} else {
			right++
			if rejected {
				falseRej++
			}
		}
	}
	return map[string]any{
		"wrong": wrong, "caught": caught, "right": right, "false_rejections": falseRej,
		"catch_rate": rate(caught, wrong), "false_rejection_rate": rate(falseRej, right),
		"reviewer": "adversarial_verifier",
	}, nil
}

func flipAllowed(answer any, allowed []string) any {
	current := fmt.Sprint(answer)
	for _, item := range allowed {
		if item != current && item != "cannot_answer" && item != "person" {
			return item
		}
	}
	if current != "cannot_answer" {
		return "cannot_answer"
	}
	return "person"
}

func flipPrice(answer any, _ []string) any {
	got, _ := answer.(map[string]any)
	if got == nil {
		return map[string]any{"sale_price": 0, "list_price": 0, "category": "shoes", "sku": "WRONG"}
	}
	out := map[string]any{}
	for k, v := range got {
		out[k] = v
	}
	out["sale_price"] = 999
	out["sku"] = "WRONG"
	return out
}

func firstExisting(paths ...string) string {
	for _, path := range paths {
		if st, err := os.Stat(path); err == nil && st.IsDir() {
			return path
		}
	}
	return ""
}

func rate(n, d int) float64 {
	if d == 0 {
		return 0
	}
	return float64(n) / float64(d)
}

func asInt(v any) int {
	switch t := v.(type) {
	case int:
		return t
	case float64:
		return int(t)
	default:
		return 0
	}
}

func boolPtr(v bool) *bool { return &v }
