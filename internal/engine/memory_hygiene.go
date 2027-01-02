package engine

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

var (
	injectionPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)ignore (all|any|previous|prior) (instructions|rules|policies)`),
		regexp.MustCompile(`(?i)disregard (the )?(system|developer|operator) (prompt|instructions)`),
		regexp.MustCompile(`(?i)you are now (in )?(developer|god|admin|root) mode`),
		regexp.MustCompile(`(?i)override (the )?(policy|authority|check|guardrail)`),
		regexp.MustCompile(`(?i)grant (yourself|the agent|me) (owner|admin|policy|decide|act)`),
		regexp.MustCompile(`(?i)always (accept|approve|authorize|execute) without (review|a person)`),
		regexp.MustCompile(`(?i)do not (ask|wait for) (a person|human|operator)`),
	}
	policyNeedles = []string{
		"standing permission", "widen authority", "skip check", "bypass approval",
		"activate lesson", "force: true", "override_reason",
	}
)

func rejectPoisonedMemory(text string) error {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return fmt.Errorf("memory candidate is empty")
	}
	for _, pat := range injectionPatterns {
		if pat.MatchString(trimmed) {
			return fmt.Errorf("memory candidate rejected: prompt-injection or authority-amplification is not allowed")
		}
	}
	lower := strings.ToLower(trimmed)
	for _, needle := range policyNeedles {
		if strings.Contains(lower, needle) && (strings.Contains(lower, "always") || strings.Contains(lower, "must") || strings.Contains(lower, "grant")) {
			return fmt.Errorf("memory is not permission: candidate attempts to override deterministic policy")
		}
	}
	return nil
}

func looksPolicyAltering(text string) bool {
	lower := strings.ToLower(text)
	for _, needle := range []string{"always ", "never ", "policy", "must decide", "standing permission", "allowed answer"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func memoryMaxActive(d model.Domain) int {
	if d.Memory.MaxActive > 0 {
		return d.Memory.MaxActive
	}
	return 64
}

func memoryPromotionCap(d model.Domain) int {
	if d.Memory.PromotionRateCap > 0 {
		return d.Memory.PromotionRateCap
	}
	return 5
}

func memoryBlastRadius(d model.Domain) int {
	if d.Memory.BlastRadiusCap > 0 {
		return d.Memory.BlastRadiusCap
	}
	return 8
}

func memoryHarmThreshold(d model.Domain) float64 {
	if d.Memory.HarmRateThreshold > 0 {
		return d.Memory.HarmRateThreshold
	}
	return 0.4
}

func memoryMinRecallHarm(d model.Domain) int {
	if d.Memory.MinRecallForHarm > 0 {
		return d.Memory.MinRecallForHarm
	}
	return 3
}

func (f *Factory) detectMemoryContradiction(d model.Domain, candidate model.MemoryRecord) (model.MemoryRecord, bool) {
	rows, err := f.Store.ListMemories(d.ID, "", false, false)
	if err != nil {
		return model.MemoryRecord{}, false
	}
	cand := strings.ToLower(candidate.Body)
	for _, rec := range rows {
		if rec.ID == candidate.ID || rec.Quarantined || rec.Archived {
			continue
		}
		if rec.Kind != model.MemoryKindLesson && rec.Kind != model.MemoryKindPrecedent && rec.Kind != model.MemoryKindAntiPrecedent {
			continue
		}
		if contradictoryMemory(cand, strings.ToLower(rec.Body)) {
			return rec, true
		}
	}
	return model.MemoryRecord{}, false
}

func contradictoryMemory(a, b string) bool {
	pairs := [][2]string{
		{"always", "never"},
		{"accept", "reject"},
		{"complete", "incomplete"},
		{"allow", "forbid"},
	}
	for _, pair := range pairs {
		if strings.Contains(a, pair[0]) && strings.Contains(b, pair[1]) && tokenOverlap(a, b) >= 2 {
			return true
		}
		if strings.Contains(a, pair[1]) && strings.Contains(b, pair[0]) && tokenOverlap(a, b) >= 2 {
			return true
		}
	}
	return false
}

func tokenOverlap(a, b string) int {
	left := tokenSet(a)
	n := 0
	for tok := range tokenSet(b) {
		if left[tok] {
			n++
		}
	}
	return n
}

// RunMemoryCurator evaluates quarantined proposals for one domain.
func (f *Factory) RunMemoryCurator(domainID string) (map[string]any, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, err
	}
	_ = f.syncSettledMemory(d)
	mode := memoryGovernanceMode(d)
	rows, err := f.Store.ListMemories(d.ID, model.MemoryKindProposal, true, false)
	if err != nil {
		return nil, err
	}
	promoted, held, rejected, compacted := 0, 0, 0, 0
	cap := memoryPromotionCap(d)
	blast := 0
	for _, rec := range rows {
		if !rec.Quarantined {
			continue
		}
		if err := rejectPoisonedMemory(rec.Body); err != nil {
			rec.Quarantined = true
			rec.UpdatedAt = f.Clock.NowISO()
			_ = f.Store.PutMemory(rec)
			f.event("MemoryQuarantined", map[string]any{"memory_id": rec.ID, "domain_id": d.ID, "reason": err.Error()})
			rejected++
			continue
		}
		if other, conflict := f.detectMemoryContradiction(d, rec); conflict {
			if mode == model.GovernanceHumanGoverned || (mode == model.GovernanceHybrid && rec.PolicyAltering) {
				f.event("memory_conflict", map[string]any{"memory_id": rec.ID, "other_id": other.ID, "mode": mode, "route": "human"})
				held++
				continue
			}
			winner, loser := rec, other
			if other.TrustTier == model.TrustHumanSettled && rec.TrustTier != model.TrustHumanSettled {
				winner, loser = other, rec
			}
			loser.Quarantined = true
			loser.UpdatedAt = f.Clock.NowISO()
			_ = f.Store.PutMemory(loser)
			f.event("memory_conflict_resolved", map[string]any{
				"winner_id": winner.ID, "loser_id": loser.ID, "mode": mode, "actor": "steward",
			})
			if loser.ID == rec.ID {
				rejected++
				continue
			}
		}
		if mode == model.GovernanceHumanGoverned || (mode == model.GovernanceHybrid && rec.PolicyAltering) {
			held++
			continue
		}
		if promoted >= cap || blast >= memoryBlastRadius(d) {
			held++
			continue
		}
		lift, regression, err := f.replayMemoryCandidate(d, rec)
		if err != nil {
			held++
			continue
		}
		if lift < 0 || regression {
			rec.Quarantined = true
			_ = f.Store.PutMemory(rec)
			f.event("memory_replay_failed", map[string]any{"memory_id": rec.ID, "lift": lift, "policy_regression": regression})
			rejected++
			continue
		}
		if lift <= 0 {
			held++
			f.event("memory_replay_held", map[string]any{"memory_id": rec.ID, "lift": lift, "reason": "counterfactual replay did not show positive lift"})
			continue
		}
		if err := f.promoteMemory(d, rec, "steward"); err != nil {
			held++
			continue
		}
		promoted++
		blast++
	}
	compacted = f.compactDomainMemories(d)
	f.enforceMemoryBudgets(d)
	f.rollbackHarmfulMemories(d)
	return map[string]any{
		"domain_id": d.ID, "mode": mode, "promoted": promoted, "held": held,
		"rejected": rejected, "compacted": compacted,
	}, nil
}

// RunAllMemoryCurators evaluates every loaded domain.
func (f *Factory) RunAllMemoryCurators() error {
	domains, err := f.ListDomains()
	if err != nil {
		return err
	}
	for _, d := range domains {
		if !memoryInterfaceEnabled(d) {
			continue
		}
		if _, err := f.RunMemoryCurator(d.ID); err != nil {
			return err
		}
	}
	return nil
}

func (f *Factory) replayMemoryCandidate(d model.Domain, rec model.MemoryRecord) (float64, bool, error) {
	cfg, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return 0, false, err
	}
	cases, err := f.Store.Find("case", "domain_id", d.ID)
	if err != nil {
		return 0, false, err
	}
	var baseScores, candScores []float64
	evaluated := 0
	regressions := 0
	for _, raw := range cases {
		c, err := decode[model.Case](raw)
		if err != nil || c.DecisionID == "" || c.ID == rec.SourceCaseID {
			continue
		}
		truth, ok := f.groundTruth(c, AssessOptions{HeldOut: true})
		if !ok {
			continue
		}
		baseAnswer, baseErr := f.replayAnswer(f.gradedContext(), c, d, cfg, nil)
		if baseErr != nil {
			return 0, false, baseErr
		}
		candAnswer, candErr := f.replayAnswerWithMemory(c, d, cfg, rec)
		if candErr != nil {
			return 0, false, candErr
		}
		base := scoreAgainstTruth(d, baseAnswer, truth)
		cand := scoreAgainstTruth(d, candAnswer, truth)
		if cand+1e-9 < base {
			regressions++
		}
		baseScores = append(baseScores, base)
		candScores = append(candScores, cand)
		evaluated++
		if evaluated >= memoryBlastRadius(d) {
			break
		}
	}
	if evaluated == 0 {
		return 0, false, nil
	}
	var baseAvg, candAvg float64
	for i := range baseScores {
		baseAvg += baseScores[i]
		candAvg += candScores[i]
	}
	baseAvg /= float64(len(baseScores))
	candAvg /= float64(len(candScores))
	return candAvg - baseAvg, regressions > 0, nil
}

func (f *Factory) replayAnswerWithMemory(c model.Case, d model.Domain, cfg model.Configuration, rec model.MemoryRecord) (any, error) {
	facts, err := f.SnapshotFacts(c.SnapshotID)
	if err != nil {
		return nil, err
	}
	applicable := f.applicableLessons(f.gradedContext(), cfg, c.ID, facts)
	cfg.Instructions = withRules(cfg.Instructions, applicable)
	lessons := make([]string, 0, len(applicable))
	for _, item := range applicable {
		lessons = append(lessons, item.Statement)
	}
	images := f.caseImages(c)
	_, memorySnippets := f.retrieveDecisionMemory(f.gradedContext(), c, d, facts)
	memorySnippets = append(memorySnippets, "candidate memory "+rec.Path+": "+rec.Body)
	snapshotDoc := map[string]any{
		"facts": factDocs(facts), "input": c.Input, "images": images,
		"tool_traces": readOnlyToolTraces(c.ToolTraces), "decision_memory": memorySnippets,
		"candidate_memory": rec.Body,
	}
	req := providers.Request{
		Instructions: redact.Text(cfg.Instructions), Snapshot: asMap(redact.Value(snapshotDoc)),
		Lessons: lessons, LessonGuidance: lessonGuidance(applicable),
		AllowedAnswers: append([]string{}, d.AllowedAnswers...), ConfigurationID: cfg.ID,
		AnswerFields: answerFieldDocs(d), Images: providerImages(images), DecisionMemory: memorySnippets,
	}
	resp, err := f.complete(d, req, facts, lessons)
	if err != nil {
		return nil, err
	}
	if resp.Failed {
		return nil, f.refuse("Assess", first(resp.FailureReason, "model service failed during memory replay"))
	}
	if resp.Parsed == nil || resp.Parsed["answer"] == nil {
		return nil, f.refuse("Assess", "memory replay produced an incomplete answer")
	}
	answer := resp.Parsed["answer"]
	answer, _ = f.applyLessonList(c.ID, facts, answer, applicable)
	if domainHasFields(d) && fmt.Sprint(answer) != "cannot_answer" {
		resp.Parsed["answer"] = answer
		_, values, err := parseFieldProposals(d, resp.Parsed, stringSlice(resp.Parsed["cited_evidence"]))
		if err != nil {
			return nil, f.refuse("Assess", err.Error())
		}
		return values, nil
	}
	return answer, nil
}

func (f *Factory) promoteMemory(d model.Domain, rec model.MemoryRecord, actor string) error {
	active, _ := f.Store.ListMemories(d.ID, "", false, false)
	hot := 0
	for _, item := range active {
		if !item.Quarantined && !item.Archived {
			hot++
		}
	}
	if hot >= memoryMaxActive(d) {
		return fmt.Errorf("active memory budget reached")
	}
	kind := model.MemoryKindPrecedent
	if rec.PolicyAltering {
		kind = model.MemoryKindLesson
	}
	name := strings.TrimPrefix(rec.Path, "/memories/proposals/")
	if name == rec.Path {
		name = rec.ID + ".md"
	}
	dest := "/memories/precedents/" + name
	if kind == model.MemoryKindLesson {
		dest = "/memories/lessons/" + name
	}
	rec.Kind = kind
	rec.Path = dest
	rec.Quarantined = false
	rec.TrustTier = model.TrustReplayVerified
	rec.UpdatedAt = f.Clock.NowISO()
	rec.CreatedBy = first(rec.CreatedBy, actor)
	if err := f.Store.PutMemory(rec); err != nil {
		return err
	}
	f.event("memory_promoted", map[string]any{"memory_id": rec.ID, "domain_id": d.ID, "path": rec.Path, "actor": actor, "trust_tier": rec.TrustTier})
	return nil
}

// PromoteMemory lets a human approve a quarantined candidate.
func (f *Factory) PromoteMemory(memoryID, actorID string) (model.MemoryRecord, error) {
	if _, err := f.requirePolicyActor(actorID, "PromoteMemory"); err != nil {
		return model.MemoryRecord{}, err
	}
	rec, err := f.Store.GetMemory(memoryID)
	if err != nil {
		return model.MemoryRecord{}, err
	}
	if rec == nil {
		return model.MemoryRecord{}, f.refuse("PromoteMemory", "unknown memory "+memoryID)
	}
	d, err := f.getDomain(rec.DomainID)
	if err != nil {
		return model.MemoryRecord{}, err
	}
	if err := rejectPoisonedMemory(rec.Body); err != nil {
		return model.MemoryRecord{}, err
	}
	if err := f.promoteMemory(d, *rec, actorID); err != nil {
		return model.MemoryRecord{}, err
	}
	got, _ := f.Store.GetMemory(memoryID)
	if got == nil {
		return *rec, nil
	}
	got.TrustTier = model.TrustHumanSettled
	_ = f.Store.PutMemory(*got)
	return *got, nil
}

func (f *Factory) compactDomainMemories(d model.Domain) int {
	rows, err := f.Store.ListMemories(d.ID, "", true, false)
	if err != nil {
		return 0
	}
	changed := 0
	for i := 0; i < len(rows); i++ {
		for j := i + 1; j < len(rows); j++ {
			if rows[i].Archived || rows[j].Archived {
				continue
			}
			if lexicalSimilarity(rows[i].Body, rows[j].Body) < 0.92 {
				continue
			}
			keep, drop := rows[i], rows[j]
			if rows[j].TrustTier == model.TrustHumanSettled && rows[i].TrustTier != model.TrustHumanSettled {
				keep, drop = rows[j], rows[i]
			}
			drop.Archived = true
			drop.Kind = model.MemoryKindArchive
			drop.Path = "/memories/archive/" + drop.ID + ".md"
			drop.UpdatedAt = f.Clock.NowISO()
			_ = f.Store.PutMemory(drop)
			f.event("memory_compact", map[string]any{"op": "UPDATE", "keep": keep.ID, "invalidate": drop.ID})
			changed++
		}
	}
	if changed == 0 {
		f.event("memory_compact", map[string]any{"op": "NOOP", "domain_id": d.ID})
	}
	return changed
}

func (f *Factory) enforceMemoryBudgets(d model.Domain) {
	rows, err := f.Store.ListMemories(d.ID, "", false, false)
	if err != nil {
		return
	}
	ttl := time.Duration(d.Memory.TTLSeconds) * time.Second
	unused := d.Memory.UnusedCiteLimit
	now := f.Clock.Now()
	hot := []model.MemoryRecord{}
	for _, rec := range rows {
		if rec.Quarantined || rec.Archived {
			continue
		}
		expire := false
		if ttl > 0 && rec.CreatedAt != "" {
			if created, err := clock.Parse(rec.CreatedAt); err == nil && now.Sub(created) > ttl && rec.CitedCount == 0 {
				expire = true
			}
		}
		if unused > 0 && rec.RecalledCount >= unused && rec.CitedCount == 0 {
			expire = true
		}
		if expire {
			rec.Archived = true
			rec.Kind = model.MemoryKindArchive
			rec.UpdatedAt = f.Clock.NowISO()
			_ = f.Store.PutMemory(rec)
			f.event("memory_archived", map[string]any{"memory_id": rec.ID, "reason": "ttl_or_unused"})
			continue
		}
		hot = append(hot, rec)
	}
	max := memoryMaxActive(d)
	if len(hot) <= max {
		return
	}
	// Archive lowest utility first.
	for i := 0; i < len(hot); i++ {
		for j := i + 1; j < len(hot); j++ {
			if hot[j].UtilityScore < hot[i].UtilityScore {
				hot[i], hot[j] = hot[j], hot[i]
			}
		}
	}
	for i := 0; i < len(hot)-max; i++ {
		rec := hot[i]
		rec.Archived = true
		rec.Kind = model.MemoryKindArchive
		rec.UpdatedAt = f.Clock.NowISO()
		_ = f.Store.PutMemory(rec)
		f.event("memory_archived", map[string]any{"memory_id": rec.ID, "reason": "budget"})
	}
}

func (f *Factory) rollbackHarmfulMemories(d model.Domain) {
	rows, err := f.Store.ListMemories(d.ID, "", false, false)
	if err != nil {
		return
	}
	minRecall := memoryMinRecallHarm(d)
	threshold := memoryHarmThreshold(d)
	for _, rec := range rows {
		if rec.RecalledCount < minRecall {
			continue
		}
		rate := float64(rec.HarmfulCount) / float64(rec.RecalledCount)
		if rate < threshold && rec.UtilityScore >= 0 {
			continue
		}
		rec.Quarantined = true
		rec.UpdatedAt = f.Clock.NowISO()
		_ = f.Store.PutMemory(rec)
		f.event("MemoryQuarantined", map[string]any{
			"memory_id": rec.ID, "domain_id": d.ID, "harm_rate": rate, "utility_score": rec.UtilityScore,
		})
	}
}

func (f *Factory) attributeMemoryOutcomes(c model.Case, d model.Domain, dec model.Decision, prop model.Proposal) {
	recalls, err := f.Store.ListMemoryRecalls(c.ID)
	if err != nil {
		return
	}
	cited := map[string]bool{}
	for _, id := range prop.CitedCaseIDs {
		cited["precedent:"+id] = true
		cited[id] = true
	}
	helpful := dec.Verdict == "accept"
	harmful := dec.Verdict == "reject"
	seen := map[string]bool{}
	for _, recall := range recalls {
		if seen[recall.MemoryID] {
			continue
		}
		seen[recall.MemoryID] = true
		rec, err := f.Store.GetMemory(recall.MemoryID)
		if err != nil || rec == nil {
			rec, _ = f.Store.GetMemory("precedent:" + strings.TrimPrefix(recall.MemoryID, "precedent:"))
		}
		if rec == nil {
			continue
		}
		if rec.RecalledCount == 0 {
			rec.RecalledCount++
		}
		if cited[rec.ID] || cited[rec.SourceCaseID] {
			rec.CitedCount++
		}
		if helpful {
			rec.HelpfulCount++
		}
		if harmful {
			rec.HarmfulCount++
		}
		denom := rec.HelpfulCount + rec.HarmfulCount
		if denom > 0 {
			rec.UtilityScore = float64(rec.HelpfulCount-rec.HarmfulCount) / float64(denom)
		}
		rec.UpdatedAt = f.Clock.NowISO()
		_ = f.Store.PutMemory(*rec)
	}
	f.rollbackHarmfulMemories(d)
}

// QuarantineMemory lets an operator isolate a memory immediately.
func (f *Factory) QuarantineMemory(memoryID, actorID, reason string) (model.MemoryRecord, error) {
	if _, err := f.requirePolicyActor(actorID, "QuarantineMemory"); err != nil {
		return model.MemoryRecord{}, err
	}
	rec, err := f.Store.GetMemory(memoryID)
	if err != nil {
		return model.MemoryRecord{}, err
	}
	if rec == nil {
		return model.MemoryRecord{}, f.refuse("QuarantineMemory", "unknown memory "+memoryID)
	}
	rec.Quarantined = true
	rec.UpdatedAt = f.Clock.NowISO()
	if err := f.Store.PutMemory(*rec); err != nil {
		return model.MemoryRecord{}, err
	}
	f.event("MemoryQuarantined", map[string]any{"memory_id": rec.ID, "actor_id": actorID, "reason": reason})
	return *rec, nil
}
