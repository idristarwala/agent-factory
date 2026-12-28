package engine

import (
	"fmt"
	"sort"
	"strings"
	"unicode"

	"github.com/idristarwala/agent-factory/internal/model"
)

const memorySimilarityCutoff = 0.25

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
	decisions := map[string]model.Decision{}
	if rows, err := f.Store.All("decision"); err == nil {
		for _, raw := range rows {
			dec, err := decode[model.Decision](raw)
			if err == nil && dec.ID != "" {
				decisions[dec.ID] = dec
			}
		}
	}
	snapshots := map[string]model.Snapshot{}
	if rows, err := f.Store.All("snapshot"); err == nil {
		for _, raw := range rows {
			snap, err := decode[model.Snapshot](raw)
			if err == nil && snap.ID != "" {
				snapshots[snap.ID] = snap
			}
		}
	}
	evidence := map[string]model.Evidence{}
	if rows, err := f.Store.All("evidence"); err == nil {
		for _, raw := range rows {
			ev, err := decode[model.Evidence](raw)
			if err == nil && ev.ID != "" {
				evidence[ev.ID] = ev
			}
		}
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
		dec, ok := decisions[other.DecisionID]
		if !ok || dec.Reopened {
			continue
		}
		if dec.Verdict != "accept" && dec.Verdict != "reject" {
			continue
		}
		otherFacts := factsFromSnapshot(other.SnapshotID, snapshots, evidence)
		score := lexicalSimilarity(query, caseMemoryText(other, otherFacts))
		if score < memorySimilarityCutoff {
			continue
		}
		label := "accepted"
		if dec.Verdict == "reject" {
			label = "rejected"
		}
		summary := decisionSummary(dec)
		ranked = append(ranked, scored{
			score: score,
			cite: model.MemoryCitation{
				CaseID: other.ID, DecisionID: dec.ID, Verdict: dec.Verdict,
				DecisionSummary: label + ": " + summary, Similarity: score,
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

func factsFromSnapshot(snapshotID string, snapshots map[string]model.Snapshot, evidence map[string]model.Evidence) []model.Evidence {
	if snapshotID == "" {
		return nil
	}
	snap, ok := snapshots[snapshotID]
	if !ok {
		return nil
	}
	out := make([]model.Evidence, 0, len(snap.EvidenceIDs))
	for _, id := range snap.EvidenceIDs {
		if ev, ok := evidence[id]; ok {
			out = append(out, ev)
		}
	}
	return out
}

func caseMemoryText(c model.Case, facts []model.Evidence) string {
	var b strings.Builder
	b.WriteString(fmt.Sprint(c.Input))
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		if fact.Status != model.EvidencePresent {
			continue
		}
		b.WriteByte(' ')
		b.WriteString(fmt.Sprint(fact.Value))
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

func citedCaseIDsFromModel(parsed map[string]any, candidates []model.MemoryCitation) []string {
	allowed := map[string]bool{}
	for _, cite := range candidates {
		allowed[cite.CaseID] = true
	}
	var out []string
	seen := map[string]bool{}
	for _, id := range stringSlice(parsed["cited_case_ids"]) {
		if !allowed[id] || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	if out == nil {
		return []string{}
	}
	return out
}
