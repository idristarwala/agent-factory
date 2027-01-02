package runtime

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/streams"
)

type fakeHost struct {
	bus               *streams.Bus
	cutoff            string
	cards             []model.AgentCard
	mu                sync.Mutex
	now               time.Time
	work              map[string]map[string]any
	cases             map[string]model.Case
	domains           map[string]model.Domain
	actions           []model.Action
	live              map[string]bool
	events            []string
	saved             []string
	savedVals         map[string]any
	fenceOK           bool
	fenceCalls        int
	arbitrate         func(pause model.DeferredToolRequest, args map[string]any) model.ArbiterReceipt
	staleAfterPropose bool
	pending           bool
	intakeErr         error
	observeErr        error
	propose           model.Proposal
	proposeErr        error
	checkErr          error
	failNext          string
	failWorkID        string
	deadLetter        []string
	recoveries        int
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		now:       time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC),
		work:      map[string]map[string]any{},
		cases:     map[string]model.Case{},
		domains:   map[string]model.Domain{},
		live:      map[string]bool{},
		savedVals: map[string]any{},
		fenceOK:   true,
	}
}

func (h *fakeHost) Now() time.Time { return h.now }
func (h *fakeHost) NowISO() string { return h.now.Format(time.RFC3339Nano) }
func (h *fakeHost) Event(kind string, payload map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.events = append(h.events, kind)
}
func (h *fakeHost) Refuse(op, reason string) error { return fmt.Errorf("%s: %s", op, reason) }
func (h *fakeHost) Save(kind, id string, value any) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.saved = append(h.saved, kind+":"+id)
	if h.savedVals == nil {
		h.savedVals = map[string]any{}
	}
	h.savedVals[kind+":"+id] = value
	return nil
}
func (h *fakeHost) Get(kind, id string) (map[string]any, error) {
	if kind == "work" {
		return h.work[id], nil
	}
	return nil, nil
}
func (h *fakeHost) ClaimWork(workerID, token, now, leaseUntil string) (*model.WorkItem, error) {
	return &model.WorkItem{ID: "work-1", CaseID: "case-1", FencingToken: token}, nil
}
func (h *fakeHost) CompleteWork(workID, token string, result map[string]any) (bool, error) {
	return true, nil
}
func (h *fakeHost) FailWork(workID, token, nextAttempt string) error {
	h.failWorkID = workID
	h.failNext = nextAttempt
	return nil
}
func (h *fakeHost) DeadLetterWork(workID, token string) error {
	h.deadLetter = append(h.deadLetter, workID)
	return nil
}
func (h *fakeHost) RenewLease(workID, token, leaseUntil string) (bool, error) {
	return true, nil
}
func (h *fakeHost) RecoverLeases(now string) error {
	h.recoveries++
	return nil
}
func (h *fakeHost) LiveLeasedCases(now string) (map[string]bool, error) {
	return h.live, nil
}
func (h *fakeHost) WorkFenceMatches(workID, token string) (bool, error) {
	h.fenceCalls++
	return h.fenceOK, nil
}
func (h *fakeHost) PendingDeferred(caseID string) bool   { return h.pending }
func (h *fakeHost) SentActions() ([]model.Action, error) { return h.actions, nil }
func (h *fakeHost) InterruptAction(actionID string, receipt model.Receipt) error {
	for _, action := range h.actions {
		if action.ID == actionID {
			action.State = model.ActionUnknown
			_ = h.Save("action", action.ID, action)
		}
	}
	return h.Save("receipt", receipt.ID, receipt)
}
func (h *fakeHost) GetCase(id string) (model.Case, error) {
	c, ok := h.cases[id]
	if !ok {
		return model.Case{}, fmt.Errorf("unknown case %s", id)
	}
	return c, nil
}
func (h *fakeHost) GetDomain(id string) (model.Domain, error) {
	d, ok := h.domains[id]
	if !ok {
		return model.Domain{}, fmt.Errorf("unknown domain %s", id)
	}
	return d, nil
}
func (h *fakeHost) IntakeBlocksWork(kind, id string) error { return h.intakeErr }
func (h *fakeHost) Observe(caseID string) error {
	if h.observeErr != nil {
		return h.observeErr
	}
	c := h.cases[caseID]
	c.SnapshotID = "snap-1"
	h.cases[caseID] = c
	return nil
}
func (h *fakeHost) Propose(caseID string) (model.Proposal, error) {
	if h.proposeErr != nil {
		c := h.cases[caseID]
		c.Condition = model.CaseWaitingForPerson
		h.cases[caseID] = c
		return model.Proposal{}, h.proposeErr
	}
	c := h.cases[caseID]
	c.ProposalID = h.propose.ID
	h.cases[caseID] = c
	if h.staleAfterPropose {
		h.fenceOK = false
	}
	return h.propose, nil
}
func (h *fakeHost) Check(proposalID string) error { return h.checkErr }
func (h *fakeHost) SetCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	c.Condition = cond
	h.cases[c.ID] = c
	return c, nil
}
func (h *fakeHost) RepairChatToolPairing(messages []model.ChatMessage) []model.ChatMessage {
	return messages
}
func (h *fakeHost) FallbackProvider() providers.Provider { return nil }
func (h *fakeHost) ChargeProvider(p providers.Provider) providers.Provider {
	return p
}
func (h *fakeHost) WorkerProvider() providers.Provider { return providers.NewOffline() }
func (h *fakeHost) CompleteTurnCase(caseID string, d model.Domain, req providers.Request) (providers.Response, error) {
	return providers.Response{Text: "ok"}, nil
}
func (h *fakeHost) CanAffordRetry(d model.Domain, c model.Case, cost float64, usage providers.Usage) bool {
	return true
}
func (h *fakeHost) CallContext(caseID string) context.Context { return CallContext(caseID) }
