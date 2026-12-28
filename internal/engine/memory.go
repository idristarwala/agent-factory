package engine

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/idristarwala/agent-factory/internal/model"
)

func memoryTopK(d model.Domain) int {
	if d.DecisionMemory.TopK > 0 {
		return d.DecisionMemory.TopK
	}
	return 3
}

func (f *Factory) SetDecisionMemory(domainID, actorID string, enabled bool, topK int) (model.Domain, error) {
	if _, err := f.requirePolicyActor(actorID, "SetDecisionMemory"); err != nil {
		return model.Domain{}, err
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.Domain{}, err
	}
	d.DecisionMemory.Enabled = enabled
	if topK > 0 {
		d.DecisionMemory.TopK = topK
	}
	if err := f.save("domain", d.ID, d); err != nil {
		return model.Domain{}, err
	}
	f.event("decision_memory", map[string]any{"domain_id": d.ID, "enabled": enabled, "actor_id": actorID})
	return d, nil
}

func (f *Factory) retrieveDecisionMemory(c model.Case, d model.Domain, facts []model.Evidence) ([]model.MemoryCitation, []string) {
	if !d.DecisionMemory.Enabled {
		return []model.MemoryCitation{}, []string{}
	}
	query := caseMemoryText(c, facts)
	cases, err := f.Store.Find("case", "domain_id", d.ID)
	if err != nil {
		return []model.MemoryCitation{}, []string{}
	}
	type scored struct {
		cite  model.MemoryCitation
		score float64
	}
	var ranked []scored
	for _, raw := range cases {
		other, err := decode[model.Case](raw)
		if err != nil || other.ID == c.ID || other.DecisionID == "" {
			continue
		}
		decRaw, err := f.Store.Get("decision", other.DecisionID)
		if err != nil || decRaw == nil {
			continue
		}
		dec, err := decode[model.Decision](decRaw)
		if err != nil || dec.Reopened {
			continue
		}
		otherFacts := []model.Evidence{}
		if other.SnapshotID != "" {
			otherFacts, _ = f.SnapshotFacts(other.SnapshotID)
		}
		score := lexicalSimilarity(query, caseMemoryText(other, otherFacts))
		if score <= 0 {
			continue
		}
		summary := decisionSummary(dec)
		ranked = append(ranked, scored{
			score: score,
			cite: model.MemoryCitation{
				CaseID: other.ID, DecisionID: dec.ID, Verdict: dec.Verdict,
				DecisionSummary: summary, Similarity: score,
			},
		})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score == ranked[j].score {
			return ranked[i].cite.CaseID < ranked[j].cite.CaseID
		}
		return ranked[i].score > ranked[j].score
	})
	k := memoryTopK(d)
	if len(ranked) > k {
		ranked = ranked[:k]
	}
	cites := make([]model.MemoryCitation, 0, len(ranked))
	snippets := make([]string, 0, len(ranked))
	for _, item := range ranked {
		cites = append(cites, item.cite)
		snippets = append(snippets, fmt.Sprintf("case %s verdict %s similarity %.2f: %s", item.cite.CaseID, item.cite.Verdict, item.cite.Similarity, item.cite.DecisionSummary))
	}
	return cites, snippets
}

func caseMemoryText(c model.Case, facts []model.Evidence) string {
	var b strings.Builder
	b.WriteString(c.Kind)
	b.WriteByte(' ')
	b.WriteString(strings.Join(c.Members, " "))
	b.WriteByte(' ')
	b.WriteString(fmt.Sprint(c.Input))
	b.WriteByte(' ')
	b.WriteString(fmt.Sprint(c.Metadata))
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		b.WriteByte(' ')
		b.WriteString(fact.Name)
		b.WriteByte(' ')
		b.WriteString(string(fact.Status))
		if fact.Status == model.EvidencePresent {
			b.WriteByte(' ')
			b.WriteString(fmt.Sprint(fact.Value))
		}
	}
	return b.String()
}

func decisionSummary(dec model.Decision) string {
	answer := dec.ConfirmedAnswer
	if answer == nil {
		answer = dec.Verdict
	}
	return fmt.Sprintf("%s %v", dec.Verdict, answer)
}

func lexicalSimilarity(a, b string) float64 {
	left := tokenSet(a)
	right := tokenSet(b)
	if len(left) == 0 || len(right) == 0 {
		return 0
	}
	inter := 0
	for tok := range left {
		if right[tok] {
			inter++
		}
	}
	union := len(left) + len(right) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}

func tokenSet(text string) map[string]bool {
	out := map[string]bool{}
	var cur strings.Builder
	flush := func() {
		tok := strings.ToLower(cur.String())
		cur.Reset()
		if len(tok) < 2 {
			return
		}
		out[tok] = true
	}
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
			continue
		}
		flush()
	}
	flush()
	return out
}
