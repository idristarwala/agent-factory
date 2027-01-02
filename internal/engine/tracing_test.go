package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func linkReasons(span tracetest.SpanStub) map[string]string {
	out := map[string]string{}
	for _, link := range span.Links {
		out[fmt.Sprint(obstest.Value(link.Attributes, "agent_factory.link.reason"))] = link.SpanContext.SpanID().String()
	}
	return out
}

func TestARoundWithoutPartitionsHasASpan(t *testing.T) {
	recorder := obstest.Record(t)
	f := openFactory(t)
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "budget", Records: supplierDelayRecords(), Measures: []string{"delay_days"},
		GroupBy: []string{"store"}, Swarm: true, PartitionBy: []string{"store"}, MaxCostUSD: 0.000001, Wait: true, MaxRounds: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	rounds := recorder.Named("discovery.round")
	if len(rounds) != 1 {
		t.Fatalf("%d round spans for %#v", len(rounds), run)
	}
	round := rounds[0]
	if obstest.Attr(round, "agent_factory.round") != int64(1) || obstest.Attr(round, "agent_factory.partitions.run") != int64(0) || obstest.Attr(round, "agent_factory.partitions.skipped") == int64(0) {
		t.Errorf("round %v", round.Attributes)
	}
	if len(recorder.Named("discovery.partition")) != 0 {
		t.Error("a partition ran")
	}
	if confirm := recorder.Named("discovery.confirm"); len(confirm) != 1 || obstest.Attr(confirm[0], "agent_factory.holdout_used") == nil {
		t.Errorf("confirm spans %v", confirm)
	}
	whole := recorder.Named("investigation.run")
	if len(whole) != 1 || whole[0].SpanContext.TraceID() != round.SpanContext.TraceID() {
		t.Errorf("investigation spans %v", whole)
	}
}

func TestSpanCountDoesNotGrowWithTheRows(t *testing.T) {
	recorder := obstest.Record(t)
	count := func(copies int) int {
		before := len(recorder.Spans())
		f := openFactory(t)
		d := define(t, f)
		var rows []map[string]any
		for i := 0; i < copies; i++ {
			for _, row := range supplierDelayRecords() {
				more := map[string]any{}
				for key, value := range row {
					more[key] = value
				}
				more["id"] = fmt.Sprintf("%v-%d", row["id"], i)
				rows = append(rows, more)
			}
		}
		if _, err := f.StartInvestigation(engine.InvestigationRequest{
			DomainID: d.ID, Question: "where are delays", Records: rows, Measures: []string{"delay_days"},
			GroupBy: []string{"store"}, Swarm: true, PartitionBy: []string{"store"}, Wait: true, MaxRounds: 1,
		}); err != nil {
			t.Fatal(err)
		}
		return len(recorder.Spans()) - before
	}
	small, large := count(1), count(20)
	// A bigger sample can confirm more patterns, which are events of their own.
	if small == 0 || large > 2*small {
		t.Errorf("%d spans for 48 rows, %d for 960", small, large)
	}
	for _, span := range recorder.Spans() {
		for _, attr := range span.Attributes {
			if strings.Contains(attr.Value.String(), "delayco") && strings.Contains(string(attr.Key), "record") {
				t.Errorf("%s carries a row: %v", span.Name, attr)
			}
		}
	}
}

func TestReviewSpansSayWhoDecided(t *testing.T) {
	recorder := obstest.Record(t)
	worker := &countingProvider{name: "openai-compatible"}
	verdict := map[string]any{"notes": "I am not sure what to say"}
	verifier := &countingProvider{name: "anthropic", reply: func(providers.Request) providers.Response {
		return providers.Response{Text: "no verdict here", Parsed: verdict, Usage: providers.Usage{TotalTokens: 3}}
	}}
	f, err := engine.Open(filepath.Join(t.TempDir(), "review.db"), worker, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.VerifierProvider = verifier
	d := swarmDefine(t, f, engine.DefineInput{
		AdversarialVerifier: model.AdversarialVerifier{Enabled: true, Provider: "anthropic", Model: "claude-test", MaxVerifierRounds: 1},
	})
	c := admitObserve(t, f, d.ID, "parcel-unreadable")
	_, _ = f.Propose(c.ID, "")
	reviews := recorder.Named("review.verifier")
	if len(reviews) == 0 {
		t.Fatal("no verifier span")
	}
	span := reviews[0]
	if obstest.Attr(span, "agent_factory.review.model_called") != true || obstest.Attr(span, "error.type") != "unreadable_verdict" {
		t.Errorf("verifier span %v", span.Attributes)
	}

	offline := openFactory(t)
	d2 := swarmDefine(t, offline, engine.DefineInput{
		AdversarialVerifier: model.AdversarialVerifier{Enabled: true, MaxVerifierRounds: 1, OfflineVerdict: "approve"},
	})
	c2 := admitObserve(t, offline, d2.ID, "parcel-offline")
	if _, err := offline.Propose(c2.ID, ""); err != nil {
		t.Fatal(err)
	}
	reviews = recorder.Named("review.verifier")
	span = reviews[len(reviews)-1]
	if obstest.Attr(span, "agent_factory.review.model_called") != false || obstest.Attr(span, "agent_factory.review.verdict") != "approve" {
		t.Errorf("offline verifier span %v", span.Attributes)
	}
	if len(span.Events) != 1 || span.Events[0].Name != "gen_ai.evaluation.result" {
		t.Errorf("events %v", span.Events)
	}
}

func TestScheduledAndDownstreamCasesLinkToTheirCause(t *testing.T) {
	recorder := obstest.Record(t)
	f := openFactory(t)
	up, down := defineNamed(t, f, "upstream-dom"), defineNamed(t, f, "downstream-dom")
	attach(f, up.ID)
	attach(f, down.ID)
	if _, err := f.UpsertTrigger(owner().ID, model.InboundTrigger{ID: "sched-1", DomainID: up.ID, Kind: "schedule", Enabled: true, IntervalSeconds: 60, ItemID: "sched-item"}); err != nil {
		t.Fatal(err)
	}
	f.Clock.(*clock.Frozen).Advance(time.Minute)
	runs, err := f.FireDueSchedules()
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs %v, %v", runs, err)
	}
	fire, admit := recorder.Named("trigger.fire"), recorder.Named("case.admit")
	if len(fire) != 1 || len(admit) != 1 {
		t.Fatalf("%d trigger spans and %d admit spans", len(fire), len(admit))
	}
	if linkReasons(admit[0])["scheduled_trigger"] != fire[0].SpanContext.SpanID().String() || admit[0].SpanContext.TraceID() == fire[0].SpanContext.TraceID() {
		t.Errorf("scheduled case: trace %s, links %v", admit[0].SpanContext.TraceID(), admit[0].Links)
	}

	if _, err := f.SetPipelineLinks(up.ID, owner().ID, []model.PipelineLink{{ID: "to-down", DomainID: down.ID, When: "approved", FieldMap: map[string]string{"sku": "answer"}}}); err != nil {
		t.Fatal(err)
	}
	parent := admitProposeCheck(t, f, up.ID, "item-pipe")
	if _, err := f.Decide(parent.proposalID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	decide := recorder.Named("case.decide")
	admit = recorder.Named("case.admit")
	child := admit[len(admit)-1]
	if len(decide) != 1 || linkReasons(child)["upstream_case"] != decide[0].SpanContext.SpanID().String() || child.SpanContext.TraceID() == decide[0].SpanContext.TraceID() {
		t.Errorf("downstream case: links %v, decide spans %v", child.Links, decide)
	}
	if obstest.Attr(decide[0], "agent_factory.approval.by") != "human" || obstest.Attr(decide[0], "agent_factory.approval.automatic") != false {
		t.Errorf("decide span %v", decide[0].Attributes)
	}
}

func TestAStewardBuildIsOneTraceWithoutTheHeldBackAnswers(t *testing.T) {
	t.Setenv("AGENT_FACTORY_TRACE_CONTENT", "true")
	recorder := obstest.Record(t)
	m := &swarmModel{designs: []string{`{"broken`, goodDesign}, soloLimit: 90, teamLimit: 50, model: "trace-build-model"}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil || build.Status != model.SwarmBuildReady {
		t.Fatalf("build %+v, %v", build, err)
	}
	root := recorder.Named("steward.build")
	rounds := recorder.Named("steward.round")
	final := recorder.Named("steward.final_test")
	if len(root) != 1 || len(rounds) != len(build.Rounds) || len(final) != 1 {
		t.Fatalf("%d builds, %d rounds of %d, %d final tests", len(root), len(rounds), len(build.Rounds), len(final))
	}
	for i, round := range rounds {
		if obstest.Attr(round, "agent_factory.round") != int64(i+1) {
			t.Errorf("round %d: %v", i+1, round.Attributes)
		}
	}
	if obstest.Attr(rounds[0], "error.type") != "design_failed" {
		t.Errorf("failed round %v", rounds[0].Attributes)
	}
	if obstest.Attr(final[0], "agent_factory.score.team.correct") != int64(build.Team.Correct) {
		t.Errorf("final test %v", final[0].Attributes)
	}
	parents := map[string]string{}
	spans := recorder.Spans()
	for _, span := range spans {
		parents[span.SpanContext.SpanID().String()] = span.Parent.SpanID().String()
	}
	inFinal := func(id string) bool {
		for id != "" && id != "0000000000000000" {
			if id == final[0].SpanContext.SpanID().String() {
				return true
			}
			id = parents[id]
		}
		return false
	}
	tested, captured := 0, 0
	for _, span := range spans {
		if span.SpanContext.TraceID() != root[0].SpanContext.TraceID() && strings.HasPrefix(span.Name, "case.") {
			t.Errorf("%s left the build's trace", span.Name)
		}
		content := obstest.Attr(span, "gen_ai.input.messages") != nil
		if inFinal(span.SpanContext.SpanID().String()) {
			tested++
			if content {
				t.Errorf("%s in the final test carries content", span.Name)
			}
		} else if content {
			captured++
		}
	}
	if tested < 10 || captured == 0 {
		t.Errorf("%d spans in the final test, %d others with content", tested, captured)
	}
}
