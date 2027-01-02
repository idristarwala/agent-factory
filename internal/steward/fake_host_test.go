package steward

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// fakeHost is a small in-memory host for steward tests that do not need a Factory.
type fakeHost struct {
	track       []model.OutcomeTrack
	mu          sync.Mutex
	provider    providers.Provider
	store       map[string]map[string]map[string]any
	domains     map[string]model.Domain
	designs     map[string]Design
	people      map[string]model.Person
	refuse      error
	now         time.Time
	ruleLog     []string
	adoptErr    error
	callUSD     float64
	renewErr    error
	investigate model.InvestigationRun
}

func newFakeHost(provider providers.Provider) *fakeHost {
	return &fakeHost{
		provider: provider,
		store:    map[string]map[string]map[string]any{},
		domains:  map[string]model.Domain{},
		designs:  map[string]Design{},
		people:   map[string]model.Person{"owner": {ID: "owner", Authorities: []string{"owner"}}},
		now:      time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func (h *fakeHost) Now() time.Time { return h.now }
func (h *fakeHost) NowISO() string { return h.now.Format(time.RFC3339) }
func (h *fakeHost) Refuse(op, reason string) error {
	if h.refuse != nil {
		return h.refuse
	}
	return fmt.Errorf("%s: %s", op, reason)
}
func (h *fakeHost) RequireBuilder(actorID, op string) error {
	if actorID == "" || actorID == "local" {
		return nil
	}
	person, err := h.Person(actorID)
	if err != nil {
		return h.Refuse(op, "only an owner can build or change a team")
	}
	for _, authority := range person.Authorities {
		if authority == "owner" {
			return nil
		}
	}
	return h.Refuse(op, "only an owner can build or change a team")
}
func (h *fakeHost) Person(id string) (model.Person, error) {
	person, ok := h.people[id]
	if !ok {
		return model.Person{}, fmt.Errorf("unknown person %s", id)
	}
	return person, nil
}
func (h *fakeHost) StewardProvider() providers.Provider { return h.provider }
func (h *fakeHost) GetDomain(id string) (model.Domain, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	d, ok := h.domains[id]
	if !ok {
		return model.Domain{}, fmt.Errorf("unknown domain %s", id)
	}
	return d, nil
}
func (h *fakeHost) Save(kind, id string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.store[kind] == nil {
		h.store[kind] = map[string]map[string]any{}
	}
	h.store[kind][id] = row
	if kind == "swarm_design" {
		design, err := decode[Design](row)
		if err != nil {
			return err
		}
		h.designs[id] = design
	}
	if kind == "domain" {
		d, err := decode[model.Domain](row)
		if err != nil {
			return err
		}
		h.domains[id] = d
	}
	return nil
}
func (h *fakeHost) ClaimBuildLease(id, token string, ttl time.Duration) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	current := h.leaseLocked(id)
	if current.Token != "" && current.Token != token && leaseUnexpired(current.ExpiresAt, h.now) {
		return false, nil
	}
	return true, h.saveLeaseLocked(id, buildLease{Token: token, ExpiresAt: h.now.Add(ttl).Format(time.RFC3339)})
}
func (h *fakeHost) RenewBuildLease(id, token string, ttl time.Duration) (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.renewErr != nil {
		return false, h.renewErr
	}
	if h.leaseLocked(id).Token != token {
		return false, nil
	}
	return true, h.saveLeaseLocked(id, buildLease{Token: token, ExpiresAt: h.now.Add(ttl).Format(time.RFC3339)})
}
func (h *fakeHost) ReleaseBuildLease(id, token string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.leaseLocked(id).Token != token {
		return nil
	}
	return h.saveLeaseLocked(id, buildLease{})
}
func (h *fakeHost) leaseLocked(id string) buildLease {
	if h.store["swarm_build_lease"] == nil {
		return buildLease{}
	}
	row := h.store["swarm_build_lease"][id]
	if row == nil {
		return buildLease{}
	}
	lease, err := decode[buildLease](row)
	if err != nil {
		return buildLease{}
	}
	return lease
}
func (h *fakeHost) saveLeaseLocked(id string, lease buildLease) error {
	raw, err := json.Marshal(lease)
	if err != nil {
		return err
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		return err
	}
	if h.store["swarm_build_lease"] == nil {
		h.store["swarm_build_lease"] = map[string]map[string]any{}
	}
	h.store["swarm_build_lease"][id] = row
	return nil
}
func (h *fakeHost) Get(kind, id string) (map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.store[kind] == nil {
		return nil, nil
	}
	return h.store[kind][id], nil
}
func (h *fakeHost) ListKind(kind string) ([]map[string]any, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []map[string]any
	for _, row := range h.store[kind] {
		out = append(out, row)
	}
	return out, nil
}
func (h *fakeHost) Event(string, map[string]any) {}
func (h *fakeHost) SuppliedRule(_ context.Context, _ model.Domain, _ string, words string, _ []model.Lesson) (model.Lesson, error) {
	return model.Lesson{ID: words, Statement: words, State: model.LessonActive}, nil
}
func (h *fakeHost) LockRules() {
	h.mu.Lock()
	h.ruleLog = append(h.ruleLog, "lock")
	h.mu.Unlock()
}
func (h *fakeHost) UnlockRules() {
	h.mu.Lock()
	h.ruleLog = append(h.ruleLog, "unlock")
	h.mu.Unlock()
}
func (h *fakeHost) AdoptSuppliedRule(lesson model.Lesson) (model.Lesson, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.ruleLog = append(h.ruleLog, "adopt:"+lesson.ID)
	if h.adoptErr != nil {
		return lesson, h.adoptErr
	}
	return lesson, nil
}
func (h *fakeHost) RuleRef(lesson model.Lesson) model.RuleRef {
	return model.RuleRef{ID: lesson.ID}
}
func (h *fakeHost) LoadDesign(domainID string) (Design, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.designs[domainID], nil
}
func (h *fakeHost) ChangeDesign(domainID string, change func(*Design)) (Design, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	design, ok := h.designs[domainID]
	if !ok {
		return Design{}, fmt.Errorf("unknown design %s", domainID)
	}
	change(&design)
	h.designs[domainID] = design
	return design, nil
}
func (h *fakeHost) DomainCases(domainID string) (Design, error) { return h.LoadDesign(domainID) }
func (h *fakeHost) LockDesign()                                 {}
func (h *fakeHost) UnlockDesign()                               {}
func (h *fakeHost) ActiveRules(model.Domain) []model.Lesson     { return nil }
func (h *fakeHost) GrantsFor(in BuildSwarmInput) []string {
	if in.Investigation() {
		return []string{"query_sql", "run_script", "compare_records", "score_anomalies", "detect_changepoints", "discover_causal_graph", "estimate_causal_effect", "localize_multidim_rca"}
	}
	return []string{"forecast_series"}
}
func (h *fakeHost) StewardTools([]string) []map[string]any { return nil }
func (h *fakeHost) PackTools(context.Context, model.Domain) ([]map[string]any, error) {
	return nil, nil
}
func (h *fakeHost) StewardDomain(in BuildSwarmInput, draft Draft, answers []string, fields []model.AnswerField) (*domains.Domain, error) {
	if draft.Skill == "" {
		return nil, fmt.Errorf("the design has no skill")
	}
	if len(answers) == 0 && len(fields) == 0 {
		answers = draft.Answers
	}
	id := in.DomainID
	if id == "" {
		id = first(draft.ID, SlugID(in.Goal))
	}
	return &domains.Domain{ID: id, Goal: in.Goal, Skill: draft.Skill, AllowedAnswers: answers, AnswerFields: fields, Specialists: draft.Agents, SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending}, nil
}
func (h *fakeHost) TryDefinition(context.Context, *domains.Domain) error { return nil }
func (h *fakeHost) ScoreDefinition(_ context.Context, _ *domains.Domain, _ []model.Lesson, cases []Case, team bool) model.SwarmScore {
	score := model.SwarmScore{Total: len(cases), CostUSD: 0.01 * float64(len(cases)), Near: map[string]float64{}}
	for i, item := range cases {
		score.Fields++
		if n, ok := item.Expected.(float64); ok {
			score.Numbers++
			near := 0.5
			if team {
				near = 1
				score.Correct++
				score.FieldsCorrect++
				score.NumbersExact++
			}
			score.Closeness += near
			score.Near[CaseNearKey(item, i)] = near
			_ = n
			continue
		}
		if team {
			score.Correct++
			score.FieldsCorrect++
			continue
		}
		// One agent misses the larger sizes, so the team can beat it.
		if fmt.Sprint(item.Expected) == "small" {
			score.Correct++
			score.FieldsCorrect++
		} else {
			score.Misses = append(score.Misses, model.SwarmMiss{CaseID: item.ID, Expected: item.Expected, Got: "small"})
		}
	}
	return score
}
func (h *fakeHost) AdoptDefinition(in BuildSwarmInput, def *domains.Domain, build model.SwarmBuild) (model.Domain, error) {
	d := model.Domain{ID: def.ID, Goal: in.Goal, SpendingLimit: in.SpendingLimit, UnlimitedSpending: in.UnlimitedSpending, GovernanceMode: in.Governance}
	h.mu.Lock()
	h.domains[d.ID] = d
	h.mu.Unlock()
	return d, h.Save("domain", d.ID, d)
}
func (h *fakeHost) ReserveBudget(string, float64) (string, error) { return "res", nil }
func (h *fakeHost) SettleBudget(string, *float64) error           { return nil }
func (h *fakeHost) RecordSpending(string, float64, float64) error { return nil }
func (h *fakeHost) BudgetSnapshot(string) (map[string]float64, error) {
	return map[string]float64{"used": 0}, nil
}
func (h *fakeHost) OpenImages(_ context.Context, cases []Case) []Case { return cases }
func (h *fakeHost) WithPictures(ctx context.Context) context.Context  { return ctx }
func (h *fakeHost) RecordModelCall(string, string, providers.Provider, providers.Response) {
}
func (h *fakeHost) AgentsCreatedDuringRuns(string, []model.SpecialistTemplate) []map[string]any {
	return nil
}
func (h *fakeHost) OutcomeTrackRecord(string) ([]model.OutcomeTrack, error) { return h.track, nil }
func (h *fakeHost) RequireRuleAuthority(string, model.Domain) error         { return nil }
func (h *fakeHost) StartDatasetInvestigation(context.Context, string, string, map[string][]map[string]any) (model.InvestigationRun, error) {
	if h.investigate.ID != "" {
		return h.investigate, nil
	}
	return model.InvestigationRun{ID: "inv_test", Status: model.InvestigationCompleted}, nil
}
func (h *fakeHost) CallCost(usage providers.Usage, _ string) float64 {
	if h.callUSD > 0 {
		return h.callUSD
	}
	if usage.TotalTokens > 0 {
		return 0.001 * float64(usage.TotalTokens)
	}
	return 0.001
}

type scriptedSteward struct {
	designs []string
	asked   []string
}

func (p *scriptedSteward) Name() string { return "scripted" }

func (p *scriptedSteward) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	raw, _ := json.Marshal(req.Snapshot)
	text := string(raw)
	p.asked = append(p.asked, text)
	if len(p.designs) == 0 {
		return providers.Response{Text: `{"causes":["the limit is too high"]}`, Parsed: map[string]any{"causes": []any{"the limit is too high"}}}, nil
	}
	design := p.designs[0]
	if len(p.designs) > 1 {
		p.designs = p.designs[1:]
	}
	var parsed map[string]any
	_ = json.Unmarshal([]byte(design), &parsed)
	return providers.Response{Text: design, Parsed: parsed, Usage: providers.Usage{TotalTokens: 10}}, nil
}

func parcels() []Case {
	var cases []Case
	for size := 0; size < 30; size++ {
		answer := "small"
		if size >= 15 {
			answer = "big"
		}
		cases = append(cases, Case{ID: fmt.Sprintf("p%d", size), Input: map[string]any{"size": size}, Expected: answer, Evidence: []Evidence{{Name: "size", Status: model.EvidencePresent, Value: size}}})
	}
	return cases
}

const fakeDesign = `{"id":"sort-parcels","case_definition":"parcel","skill":"Parcels of 15 or more are big.","allowed_answers":["small","big"],"tools":[],"agents":[{"id":"size-check","role":"size-check","prompt":"Read the size.","tools":[],"after":[]}],"assumptions":[],"questions":[],"change":""}`

func (h *fakeHost) TraceContext() context.Context { return context.Background() }
