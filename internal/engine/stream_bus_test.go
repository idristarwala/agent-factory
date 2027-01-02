package engine_test

import (
	"context"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func TestBoardAppendsToStreamsAndAgentMentionWakesBounded(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal:        "Triage customer issues",
		Examples:    []map[string]any{{"id": "ex-1"}},
		Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{
			{ID: "p-owner", Name: "Owner", Authorities: []string{"owner", "decide", "act", "policy"}},
			{ID: "spec-analyst", Name: "Analyst", Authorities: []string{"decide"}},
			{ID: "spec-reviewer", Name: "Reviewer", Authorities: []string{"decide"}},
		},
		AllowedAnswers: []string{"approve", "escalate"},
		CaseDefinition: "ticket",
		Risk:           "low",
		SpendingLimit:  10,
		HMax:           0.05,
		SwarmPolicy: model.SwarmPolicy{
			MaxBoardRounds: 2,
			MaxCaseTokens:  5000,
		},
		Specialists: []model.SpecialistTemplate{
			{ID: "spec-analyst", Role: "analyst", Owns: []string{"data"}},
			{ID: "spec-reviewer", Role: "reviewer", Owns: []string{"checks"}},
		},
	})
	if err != nil {
		t.Fatalf("define: %v", err)
	}
	c, err := f.Admit(d.ID, "ticket", []string{"t-1"}, "t-1")
	if err != nil {
		t.Fatalf("admit: %v", err)
	}

	// Agent-authored board finding with @reviewer mention appends to cases/<id> stream and wakes @reviewer.
	msg, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{
		ActorID:      "spec-analyst",
		AuthorRole:   "analyst",
		Kind:         model.BoardKindFinding,
		Body:         "Found anomaly in region west; @reviewer please verify",
		EvidenceRefs: []string{"ev-10"},
	})
	if err != nil {
		t.Fatalf("PostBoardMessage 1: %v", err)
	}
	if len(msg.Mentions) == 0 {
		t.Fatalf("expected @reviewer mention parsed, got %+v", msg.Mentions)
	}

	// Verify the case stream received the board finding.
	page, err := f.ReadAgentStream(context.Background(), engine.StreamCaseID(c.ID), "reviewer:"+c.ID, streams.ReadOptions{})
	if err != nil {
		t.Fatalf("ReadAgentStream: %v", err)
	}
	foundOnStream := false
	for _, m := range page.Messages {
		if m.Kind == streams.KindFinding && strings.Contains(m.Body, "region west") {
			foundOnStream = true
		}
	}
	if !foundOnStream {
		t.Fatalf("expected board finding on cases/%s stream, got %+v", c.ID, page.Messages)
	}

	// Round 2 succeeds, and round 3 is refused by MaxBoardRounds=2 (bounded wake/round cap).
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{
		ActorID:    "spec-reviewer",
		AuthorRole: "reviewer",
		Kind:       model.BoardKindHandoff,
		Body:       "Verified; handing back to @analyst",
	}); err != nil {
		t.Fatalf("PostBoardMessage 2: %v", err)
	}
	if _, err := f.PostBoardMessage(c.ID, engine.BoardPostInput{
		ActorID:    "spec-analyst",
		AuthorRole: "analyst",
		Kind:       model.BoardKindFinding,
		Body:       "Third round should hit cap @reviewer",
	}); err == nil {
		t.Fatalf("expected third board post to be refused by MaxBoardRounds=2")
	}
}
