package engine

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const memorySimilarityCutoff = 0.25

// Embedder produces a vector for optional precedent retrieval.
type Embedder interface {
	Embed(text string) ([]float64, error)
}

// HashEmbedder is a deterministic local embedder used when no remote model is configured.
type HashEmbedder struct {
	Dim int
}

func (h HashEmbedder) dim() int {
	if h.Dim > 0 {
		return h.Dim
	}
	return 64
}

func (h HashEmbedder) Embed(text string) ([]float64, error) {
	dim := h.dim()
	vec := make([]float64, dim)
	for tok := range tokenSet(text) {
		sum := 2166136261
		for i := 0; i < len(tok); i++ {
			sum ^= int(tok[i])
			sum *= 16777619
		}
		if sum < 0 {
			sum = -sum
		}
		vec[sum%dim] += 1
	}
	var norm float64
	for _, v := range vec {
		norm += v * v
	}
	if norm > 0 {
		norm = math.Sqrt(norm)
		for i := range vec {
			vec[i] /= norm
		}
	}
	return vec, nil
}

func (f *Factory) SetEmbedder(e Embedder) {
	f.Embedder = e
}

func memoryTopK(d model.Domain) int {
	if d.DecisionMemory.TopK > 0 {
		return d.DecisionMemory.TopK
	}
	return 3
}

func memoryMinSimilarity(d model.Domain) float64 {
	if d.DecisionMemory.MinSimilarity > 0 {
		return d.DecisionMemory.MinSimilarity
	}
	return memorySimilarityCutoff
}

func memoryInterfaceEnabled(d model.Domain) bool {
	return d.Memory.Enabled || d.DecisionMemory.Enabled
}

func memoryGovernanceMode(d model.Domain) string {
	switch strings.TrimSpace(d.Memory.GovernanceMode) {
	case model.GovernanceAutonomous, model.GovernanceHumanGoverned, model.GovernanceHybrid:
		return strings.TrimSpace(d.Memory.GovernanceMode)
	default:
		return model.GovernanceHybrid
	}
}

func (f *Factory) SetMemoryConfig(domainID, actorID string, enabled bool, mode string) (model.Domain, error) {
	if _, err := f.requirePolicyActor(actorID, "SetMemoryConfig"); err != nil {
		return model.Domain{}, err
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.Domain{}, err
	}
	d.Memory.Enabled = enabled
	if strings.TrimSpace(mode) != "" {
		switch strings.TrimSpace(mode) {
		case model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned:
			d.Memory.GovernanceMode = strings.TrimSpace(mode)
		default:
			return model.Domain{}, f.refuse("SetMemoryConfig", "memory.governance_mode must be autonomous, hybrid, or human_governed")
		}
	} else if d.Memory.GovernanceMode == "" {
		d.Memory.GovernanceMode = model.GovernanceHybrid
	}
	if err := f.save("domain", d.ID, d); err != nil {
		return model.Domain{}, err
	}
	f.event("memory_config", map[string]any{"domain_id": d.ID, "enabled": enabled, "governance_mode": d.Memory.GovernanceMode, "actor_id": actorID})
	return d, nil
}

func (f *Factory) ListDomainMemories(domainID, kind string) ([]model.MemoryRecord, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, err
	}
	_ = f.syncSettledMemory(d)
	rows, err := f.Store.ListMemories(domainID, kind, true, true)
	if rows == nil {
		rows = []model.MemoryRecord{}
	}
	return rows, err
}

func (f *Factory) GetMemory(id string) (model.MemoryRecord, error) {
	rec, err := f.Store.GetMemory(id)
	if err != nil {
		return model.MemoryRecord{}, err
	}
	if rec == nil {
		return model.MemoryRecord{}, f.refuse("GetMemory", "unknown memory "+id)
	}
	return *rec, nil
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
	if enabled {
		d.Memory.Enabled = true
		if d.Memory.GovernanceMode == "" {
			d.Memory.GovernanceMode = model.GovernanceHybrid
		}
	}
	if err := f.save("domain", d.ID, d); err != nil {
		return model.Domain{}, err
	}
	f.event("decision_memory", map[string]any{"domain_id": d.ID, "enabled": enabled, "actor_id": actorID})
	return d, nil
}

func (f *Factory) retrieveDecisionMemory(ctx context.Context, c model.Case, d model.Domain, facts []model.Evidence) ([]model.MemoryCitation, []string) {
	if !d.DecisionMemory.Enabled {
		return []model.MemoryCitation{}, []string{}
	}
	_ = f.syncSettledMemory(d)
	queryFields := structuredMemoryFields(c, facts)
	queryText := caseMemoryText(c, facts)
	cases, err := f.Store.Find("case", "domain_id", d.ID)
	if err != nil {
		return []model.MemoryCitation{}, []string{}
	}
	memories, _ := f.Store.ListMemories(d.ID, "", false, false)
	memoryByCase := map[string]model.MemoryRecord{}
	for _, rec := range memories {
		if rec.SourceCaseID == "" {
			continue
		}
		if rec.Kind != model.MemoryKindPrecedent && rec.Kind != model.MemoryKindAntiPrecedent {
			continue
		}
		if !f.memoryVisibleAsOf(ctx, rec.CreatedAt, "") {
			continue
		}
		memoryByCase[rec.SourceCaseID] = rec
	}
	decisions := map[string]model.Decision{}
	snapshots := map[string]model.Snapshot{}
	evidence := map[string]model.Evidence{}
	for _, raw := range cases {
		other, err := decode[model.Case](raw)
		if err != nil {
			continue
		}
		if other.DecisionID != "" {
			if decRaw, getErr := f.Store.Get("decision", other.DecisionID); getErr == nil && decRaw != nil {
				if dec, decErr := decode[model.Decision](decRaw); decErr == nil && dec.ID != "" {
					decisions[dec.ID] = dec
				}
			}
		}
		if other.SnapshotID != "" {
			if snapRaw, getErr := f.Store.Get("snapshot", other.SnapshotID); getErr == nil && snapRaw != nil {
				if snap, snapErr := decode[model.Snapshot](snapRaw); snapErr == nil && snap.ID != "" {
					snapshots[snap.ID] = snap
					for _, evID := range snap.EvidenceIDs {
						if evRaw, evErr := f.Store.Get("evidence", evID); evErr == nil && evRaw != nil {
							if ev, decodeErr := decode[model.Evidence](evRaw); decodeErr == nil && ev.ID != "" {
								evidence[ev.ID] = ev
							}
						}
					}
				}
			}
		}
	}
	configs := f.configurationOrder(d.ID)
	stored, _ := f.Store.ListAntiPrecedents(d.ID)
	antis := make([]model.AntiPrecedent, 0, len(stored))
	for _, item := range stored {
		if f.antiPrecedentHidden(d.ID, item.CaseID) || !f.memoryVisibleAsOf(ctx, item.CreatedAt, "") {
			continue
		}
		antis = append(antis, item)
	}
	antiByCase := map[string][]model.AntiPrecedent{}
	for _, item := range antis {
		antiByCase[item.CaseID] = append(antiByCase[item.CaseID], item)
	}
	type scored struct {
		cite  model.MemoryCitation
		score float64
	}
	var ranked []scored
	cutoff := memoryMinSimilarity(d)
	for _, raw := range cases {
		other, err := decode[model.Case](raw)
		if err != nil || other.ID == c.ID || other.DecisionID == "" || f.readTheWeb(other) {
			continue
		}
		if rec, ok := memoryByCase[other.ID]; ok && (rec.Quarantined || rec.Archived) {
			continue
		}
		if f.memoryCaseQuarantined(d.ID, other.ID) {
			continue
		}
		dec, ok := decisions[other.DecisionID]
		if !ok || dec.Reopened {
			continue
		}
		if dec.Verdict != "accept" && dec.Verdict != "reject" {
			continue
		}
		if dec.Verdict == "reject" && f.antiPrecedentHidden(d.ID, other.ID) {
			continue
		}
		if !f.memoryVisibleAsOf(ctx, "", dec.DecidedAt) {
			continue
		}
		otherFacts := f.filterEvidenceAsOf(ctx, factsFromSnapshot(other.SnapshotID, snapshots, evidence))
		score := f.precedentScore(d, c, queryFields, queryText, other, otherFacts, configs)
		if score < cutoff {
			continue
		}
		label := "accepted"
		kind := model.MemoryKindPrecedent
		anti := false
		if dec.Verdict == "reject" {
			label = "rejected"
			kind = model.MemoryKindAntiPrecedent
			anti = true
		}
		summary := decisionSummary(dec)
		verbatim := verbatimEpisode(other, otherFacts, dec, antiByCase[other.ID])
		ranked = append(ranked, scored{
			score: score,
			cite: model.MemoryCitation{
				CaseID: other.ID, DecisionID: dec.ID, Verdict: dec.Verdict,
				DecisionSummary: label + ": " + summary, Similarity: score,
				Kind: kind, Verbatim: verbatim, AntiPrecedent: anti,
			},
		})
	}
	for _, anti := range antis {
		if anti.CaseID == c.ID {
			continue
		}
		otherRaw, err := f.Store.Get("case", anti.CaseID)
		if err != nil || otherRaw == nil {
			continue
		}
		other, err := decode[model.Case](otherRaw)
		if err != nil || f.readTheWeb(other) {
			continue
		}
		otherFacts := []model.Evidence{}
		if other.SnapshotID != "" {
			otherFacts, _ = f.snapshotFacts(ctx, other.SnapshotID)
		}
		score := f.precedentScore(d, c, queryFields, queryText, other, otherFacts, configs)
		if score < cutoff {
			continue
		}
		verbatim := fmt.Sprintf("anti-precedent case %s rejected %v rationale: %s", anti.CaseID, anti.RejectedValue, anti.Rationale)
		ranked = append(ranked, scored{
			score: score,
			cite: model.MemoryCitation{
				CaseID: anti.CaseID, Verdict: "reject", DecisionSummary: "anti-precedent: " + anti.Rationale,
				Similarity: score, Kind: model.MemoryKindAntiPrecedent, Verbatim: verbatim, AntiPrecedent: true,
			},
		})
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].score == ranked[j].score {
			return ranked[i].cite.CaseID < ranked[j].cite.CaseID
		}
		return ranked[i].score > ranked[j].score
	})
	seen := map[string]bool{}
	deduped := ranked[:0]
	for _, item := range ranked {
		key := item.cite.CaseID + "|" + item.cite.Kind
		if seen[key] {
			continue
		}
		seen[key] = true
		deduped = append(deduped, item)
	}
	ranked = deduped
	k := memoryTopK(d)
	if len(ranked) > k {
		ranked = ranked[:k]
	}
	cites := make([]model.MemoryCitation, 0, len(ranked))
	snippets := make([]string, 0, len(ranked))
	budget := d.Memory.RecallTokenBudget
	used := 0
	for _, item := range ranked {
		cites = append(cites, item.cite)
		snippet := fmt.Sprintf("case %s verdict %s similarity %.2f: %s", item.cite.CaseID, item.cite.Verdict, item.cite.Similarity, item.cite.DecisionSummary)
		if item.cite.Verbatim != "" {
			snippet += "\nverbatim: " + item.cite.Verbatim
		}
		tokens := len(strings.Fields(snippet))
		if budget > 0 && used+tokens > budget && len(snippets) > 0 {
			break
		}
		used += tokens
		snippets = append(snippets, snippet)
		f.logMemoryRecall(d.ID, c.ID, "precedent:"+item.cite.CaseID, "inject")
	}
	return cites, snippets
}

func (f *Factory) precedentScore(d model.Domain, current model.Case, queryFields map[string]string, queryText string, other model.Case, otherFacts []model.Evidence, configs map[string]int) float64 {
	otherFields := structuredMemoryFields(other, otherFacts)
	score := fieldWeightedSimilarity(queryFields, otherFields, d.DecisionMemory.FieldWeights)
	if score == 0 {
		score = lexicalSimilarity(queryText, caseMemoryText(other, otherFacts))
	}
	if d.DecisionMemory.Embeddings.Enabled {
		if embedScore := f.embeddingScore(d, current, other, queryText, caseMemoryText(other, otherFacts)); embedScore > 0 {
			score = 0.5*score + 0.5*embedScore
		}
	}
	decay := d.DecisionMemory.ConfigVersionDecay
	if decay <= 0 {
		decay = 0.92
	}
	if current.ConfigurationID != "" && other.ConfigurationID != "" && current.ConfigurationID != other.ConfigurationID {
		dist := configDistance(configs, current.ConfigurationID, other.ConfigurationID)
		if dist > 0 {
			score *= math.Pow(decay, float64(dist))
		}
	}
	return score
}

func (f *Factory) embeddingScore(d model.Domain, current, other model.Case, queryText, otherText string) float64 {
	embedder := f.Embedder
	if embedder == nil {
		embedder = HashEmbedder{Dim: d.DecisionMemory.Embeddings.Dim}
	}
	left, err := embedder.Embed(queryText)
	if err != nil {
		return 0
	}
	right, err := f.cachedEmbedding(d, other, otherText, embedder)
	if err != nil {
		return 0
	}
	_ = f.Store.PutMemoryEmbedding(model.MemoryEmbedding{
		ID: "emb-" + current.ID, DomainID: d.ID, ConfigurationID: current.ConfigurationID, Vector: left, CreatedAt: f.Clock.NowISO(),
	})
	return cosineSimilarity(left, right)
}

func (f *Factory) cachedEmbedding(d model.Domain, other model.Case, text string, embedder Embedder) ([]float64, error) {
	id := "emb-" + other.ID
	if stored, err := f.Store.GetMemoryEmbedding(id); err == nil && stored != nil && stored.ConfigurationID == other.ConfigurationID && len(stored.Vector) > 0 {
		return stored.Vector, nil
	}
	vec, err := embedder.Embed(text)
	if err != nil {
		return nil, err
	}
	_ = f.Store.PutMemoryEmbedding(model.MemoryEmbedding{
		ID: id, DomainID: d.ID, ConfigurationID: other.ConfigurationID, Vector: vec, CreatedAt: f.Clock.NowISO(),
	})
	return vec, nil
}

func (f *Factory) configurationOrder(domainID string) map[string]int {
	out := map[string]int{}
	rows, err := f.Store.Find("configuration", "domain_id", domainID)
	if err != nil {
		return out
	}
	type item struct {
		id string
		at string
	}
	var list []item
	for _, raw := range rows {
		cfg, err := decode[model.Configuration](raw)
		if err != nil || cfg.ID == "" {
			continue
		}
		list = append(list, item{id: cfg.ID, at: cfg.CreatedAt})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].at == list[j].at {
			return list[i].id < list[j].id
		}
		return list[i].at < list[j].at
	})
	for i, item := range list {
		out[item.id] = i
	}
	return out
}

func configDistance(order map[string]int, a, b string) int {
	left, okL := order[a]
	right, okR := order[b]
	if !okL || !okR {
		return 1
	}
	if left > right {
		return left - right
	}
	return right - left
}

func structuredMemoryFields(c model.Case, facts []model.Evidence) map[string]string {
	out := map[string]string{}
	for key, value := range c.Input {
		out["input."+key] = strings.ToLower(strings.TrimSpace(fmt.Sprint(value)))
		out[key] = out["input."+key]
	}
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		if fact.Status != model.EvidencePresent {
			out[fact.Name] = string(fact.Status)
			continue
		}
		out[fact.Name] = strings.ToLower(strings.TrimSpace(fmt.Sprint(fact.Value)))
	}
	return out
}

func fieldWeightedSimilarity(left, right map[string]string, weights map[string]float64) float64 {
	keys := map[string]bool{}
	for key := range left {
		keys[key] = true
	}
	for key := range right {
		keys[key] = true
	}
	if len(keys) == 0 {
		return 0
	}
	var weighted, total float64
	for key := range keys {
		weight := 1.0
		if weights != nil {
			if w, ok := weights[key]; ok {
				weight = w
			} else if w, ok := weights[strings.TrimPrefix(key, "input.")]; ok {
				weight = w
			}
		}
		if weight <= 0 {
			continue
		}
		total += weight
		lv, lok := left[key]
		rv, rok := right[key]
		if !lok || !rok {
			continue
		}
		if lv == rv {
			weighted += weight
			continue
		}
		weighted += weight * lexicalSimilarity(lv, rv)
	}
	if total == 0 {
		return 0
	}
	return weighted / total
}

func cosineSimilarity(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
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
	if dec.ConfirmedAnswer == nil {
		return dec.Verdict
	}
	return fmt.Sprintf("%v", dec.ConfirmedAnswer)
}

func verbatimEpisode(c model.Case, facts []model.Evidence, dec model.Decision, antis []model.AntiPrecedent) string {
	var b strings.Builder
	fmt.Fprintf(&b, "case %s input=%v", c.ID, c.Input)
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		fmt.Fprintf(&b, " %s=%s", fact.Name, fact.Status)
		if fact.Status == model.EvidencePresent {
			fmt.Fprintf(&b, ":%v", fact.Value)
		}
	}
	fmt.Fprintf(&b, " verdict=%s answer=%v", dec.Verdict, dec.ConfirmedAnswer)
	if dec.Comment != "" {
		fmt.Fprintf(&b, " comment=%s", dec.Comment)
	}
	for _, anti := range antis {
		fmt.Fprintf(&b, " anti_precedent rejected=%v rationale=%s", anti.RejectedValue, anti.Rationale)
	}
	return b.String()
}

func evidenceHash(c model.Case, facts []model.Evidence) string {
	payload := map[string]any{"input": c.Input, "facts": factDocs(facts)}
	hash, err := canonical.Hash(payload)
	if err != nil {
		return ""
	}
	return hash
}

func (f *Factory) recordAntiPrecedent(d model.Domain, c model.Case, prop model.Proposal, actorID, rationale string, rejected any) {
	if f.readTheWeb(c) {
		return
	}
	if rationale == "" {
		rationale = "human rejected the proposed value"
	}
	facts := []model.Evidence{}
	if c.SnapshotID != "" {
		facts, _ = f.SnapshotFacts(c.SnapshotID)
	}
	item := model.AntiPrecedent{
		ID: ids.New("anti"), DomainID: d.ID, CaseID: c.ID, ProposalID: prop.ID,
		RejectedValue: rejected, Rationale: rationale, ActorID: actorID,
		CreatedAt: f.Clock.NowISO(), EvidenceHash: evidenceHash(c, facts),
	}
	_ = f.Store.PutAntiPrecedent(item)
	body := verbatimEpisode(c, facts, model.Decision{Verdict: "reject", ConfirmedAnswer: rejected, Comment: rationale}, []model.AntiPrecedent{item})
	_ = f.upsertMemory(model.MemoryRecord{
		ID: "mem-anti-" + item.ID, DomainID: d.ID, Path: antiPrecedentPath(c.ID),
		Kind: model.MemoryKindAntiPrecedent, Body: body, TrustTier: model.TrustHumanSettled,
		SourceCaseID: c.ID, EvidenceHash: item.EvidenceHash, CreatedBy: actorID,
		CreatedAt: item.CreatedAt, UpdatedAt: item.CreatedAt, ConfigurationID: c.ConfigurationID,
		RecommendedAnswer: rejected,
	})
	f.event("anti_precedent", map[string]any{"domain_id": d.ID, "case_id": c.ID, "proposal_id": prop.ID, "actor_id": actorID})
}

func (f *Factory) memoryCaseQuarantined(domainID, caseID string) bool {
	return f.memoryPathHidden(domainID, "/memories/precedents/"+caseID+".md")
}

func antiPrecedentPath(caseID string) string {
	return "/memories/precedents/" + caseID + "-anti.md"
}

// antiPrecedentHidden is true when the rejection itself, or the whole case, is
// quarantined or archived.
func (f *Factory) antiPrecedentHidden(domainID, caseID string) bool {
	return f.memoryPathHidden(domainID, antiPrecedentPath(caseID)) || f.memoryCaseQuarantined(domainID, caseID)
}

func (f *Factory) memoryPathHidden(domainID, path string) bool {
	rec, err := f.Store.GetMemoryByPath(domainID, path)
	if err != nil || rec == nil {
		return false
	}
	return rec.Quarantined || rec.Archived
}

func (f *Factory) logMemoryRecall(domainID, caseID, memoryID, source string) {
	if caseID == "" || memoryID == "" {
		return
	}
	_ = f.Store.PutMemoryRecall(model.MemoryRecall{
		ID: ids.New("mrec"), DomainID: domainID, CaseID: caseID, MemoryID: memoryID, Source: source, CreatedAt: f.Clock.NowISO(),
	})
	rec, err := f.Store.GetMemory(memoryID)
	if err != nil || rec == nil {
		rec, _ = f.Store.GetMemory("precedent:" + strings.TrimPrefix(memoryID, "precedent:"))
	}
	if rec != nil {
		rec.RecalledCount++
		rec.UpdatedAt = f.Clock.NowISO()
		_ = f.Store.PutMemory(*rec)
	}
}

func (f *Factory) upsertMemory(rec model.MemoryRecord) error {
	if rec.ID == "" {
		rec.ID = ids.New("mem")
	}
	if existing, err := f.Store.GetMemoryByPath(rec.DomainID, rec.Path); err == nil && existing != nil {
		rec.ID = existing.ID
		rec.CreatedAt = existing.CreatedAt
		rec.RecalledCount = existing.RecalledCount
		rec.CitedCount = existing.CitedCount
		rec.HelpfulCount = existing.HelpfulCount
		rec.HarmfulCount = existing.HarmfulCount
		rec.UtilityScore = existing.UtilityScore
		// Only QuarantineMemory, PromoteMemory and the curator change these. A
		// rewrite of the same memory must not undo them.
		rec.Quarantined, rec.Archived = existing.Quarantined, existing.Archived
		if existing.Archived {
			rec.Kind = existing.Kind
		}
		if existing.TrustTier != "" {
			rec.TrustTier = existing.TrustTier
		}
		if rec.CreatedBy == "" {
			rec.CreatedBy = existing.CreatedBy
		}
	}
	if rec.CreatedAt == "" {
		rec.CreatedAt = f.Clock.NowISO()
	}
	if rec.UpdatedAt == "" {
		rec.UpdatedAt = rec.CreatedAt
	}
	return f.Store.PutMemory(rec)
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

func normalizeMemoryConfig(mem model.MemoryConfig, decision model.DecisionMemoryConfig) model.MemoryConfig {
	if decision.Enabled {
		mem.Enabled = true
	}
	if mem.Enabled && strings.TrimSpace(mem.GovernanceMode) == "" {
		mem.GovernanceMode = model.GovernanceHybrid
	}
	return mem
}

func (f *Factory) advertiseTools(tools []registeredTool) []providers.ToolDef {
	defs := sortedToolDefs(tools)
	worker := f.ProviderFor("worker")
	if worker == nil || worker.Name() != "anthropic" {
		return defs
	}
	for i, def := range defs {
		if def.Function.Name == toolMemory {
			defs[i] = anthropicMemoryToolDef()
		}
	}
	return defs
}

func (f *Factory) checkCaseCitations(prop model.Proposal, d model.Domain) (model.CheckFinding, string) {
	cited := prop.RawCitedCaseIDs
	if len(cited) == 0 {
		cited = prop.CitedCaseIDs
	}
	if len(cited) == 0 {
		return model.CheckPassed, "no case citations"
	}
	allowed := map[string]bool{}
	for _, cite := range prop.MemoryCitations {
		allowed[cite.CaseID] = true
	}
	for _, id := range cited {
		if strings.TrimSpace(id) == "" {
			return model.CheckFailed, "empty cited_case_id"
		}
		raw, err := f.Store.Get("case", id)
		if err != nil || raw == nil {
			return model.CheckFailed, "cited case missing"
		}
		other, err := decode[model.Case](raw)
		if err != nil || other.DomainID != d.ID {
			return model.CheckFailed, "cited case is not in this domain"
		}
		if other.DecisionID == "" {
			return model.CheckFailed, "cited case is not settled"
		}
		if len(allowed) > 0 && !allowed[id] {
			return model.CheckFailed, "cited case was not retrieved for this proposal"
		}
	}
	return model.CheckPassed, "case citations exist"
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
