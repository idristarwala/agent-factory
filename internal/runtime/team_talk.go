package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/streams"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

const (
	maxQuestionsPerReport = 2
	maxQuestionLength     = 600
	maxMentionRounds      = 2
)

// TeamTalk lets agents answer each other on the case board. Only an agent that
// was asked something wakes, so a team that agrees costs nothing more.
type TeamTalk struct {
	R       *Runner
	C       model.Case
	D       model.Domain
	Req     providers.Request
	Facts   []model.Evidence
	Lessons []string
	Policy  model.SpecialistPolicy
	Budget  *SpecialistBudget
	Call    SpecialistCall
	// left is how many more rounds of replies this case may have.
	Left int
	// Unanswered collects the questions that got no answer, for the coordinator.
	Unanswered []model.TeamQuestion
}

// settle posts the questions, wakes the agents they are for, and goes on while
// the replies raise new questions. outputs keeps each agent's latest report for
// the coordinator, and runs keeps every report, so a first opinion stays on record.
func (t *TeamTalk) Settle(team []model.SpecialistTemplate, outputs, runs []model.SpecialistRun, asks []model.TeamQuestion) ([]model.SpecialistRun, []model.SpecialistRun) {
	round := 0
	for t.Left > 0 && len(asks) > 0 {
		asked := map[string][]model.TeamQuestion{}
		for _, ask := range asks {
			known := false
			for _, spec := range team {
				id := first(spec.ID, spec.Role)
				if id == ask.From || !(strings.EqualFold(ask.To, id) || strings.EqualFold(ask.To, spec.Role)) {
					continue
				}
				known, ask.To = true, id
				if t.Call.DryRun {
					msg := streams.AgentMessage{AuthorID: ask.From, AuthorRole: ask.From, Body: ask.Question, Provenance: ask.Provenance}
					if err := streams.Stamp(t.R.host.Store().CurrentTenant(), &msg); err != nil {
						return outputs, runs
					}
					ask.Provenance = msg.Provenance
				} else {
					post, err := t.R.postBoard(t.C, t.D, newPost{
						authorID: ask.From, role: ask.From, kind: model.BoardKindQuestion, body: "@" + id + " " + ask.Question, mentions: []string{id}, by: ask.Provenance,
						opens: true, thread: ask.ThreadID, deadline: t.deadline(),
					}, false)
					var stopped *streams.StoppedError
					if errors.As(err, &stopped) {
						t.unanswered(ask, "stopped", stopped.Reason+": "+stopped.Limit)
						break
					}
					if err != nil {
						t.unanswered(ask, "stopped", err.Error())
						return outputs, runs
					}
					ask.PostID, ask.Provenance = post.ID, post.Provenance
					ask.ThreadID, ask.CorrelationID, ask.DeadlineAt = post.ThreadID, post.CorrelationID, post.DeadlineAt
				}
				asked[id] = append(asked[id], ask)
				break
			}
			if !known {
				t.unanswered(ask, "declined", "the team has no such agent")
			}
		}
		if len(asked) == 0 {
			return outputs, runs
		}
		t.Left--
		round++
		replies := t.replies(team, outputs, asked, round)
		runs = append(runs, replies...)
		keepLatest(outputs, replies)
		asks = asksOf(replies)
	}
	if t.D.SwarmPolicy.MaxReplies > 0 {
		for _, ask := range asks {
			t.unanswered(ask, "stopped", "max_replies reached")
			if ask.ThreadID != "" && !t.Call.DryRun {
				by := streams.AgentMessage{CaseID: t.C.ID, DomainID: t.D.ID, CreatedAt: t.R.host.Clock().NowISO()}
				if err := t.R.bus().Stop(t.Call.context(), streams.CaseStreamID(t.C.ID), ask.ThreadID, "max_replies", by); err != nil {
					slog.Warn("conversation not stopped", "case_id", t.C.ID, "thread", ask.ThreadID, "err", err)
				}
			}
		}
	}
	return outputs, runs
}

func (t *TeamTalk) unanswered(ask model.TeamQuestion, status, detail string) {
	ask.Status, ask.Detail = status, detail
	t.Unanswered = append(t.Unanswered, ask)
}

// answerTime is how long an agent has to answer. 0 means no limit.
func (t *TeamTalk) answerTime() time.Duration {
	return time.Duration(max(0, streams.NormalizeLimits(t.D.SwarmPolicy.Conversation).AnswerDeadlineSeconds)) * time.Second
}

func (t *TeamTalk) deadline() string {
	if t.answerTime() == 0 {
		return ""
	}
	return clock.Format(t.R.host.Clock().Now().Add(t.answerTime()))
}

// answer posts a reply and ties it to the questions that are still open. One that
// comes too late is a report like any other.
func (t *TeamTalk) answer(reply newPost, questions []model.TeamQuestion) model.CaseBoardMessage {
	threads, err := t.R.bus().Threads(streams.CaseStreamID(t.C.ID))
	if err != nil {
		slog.Warn("conversations not read", "case_id", t.C.ID, "err", err)
	}
	var open []streams.ThreadRef
	for _, ask := range questions {
		for _, thread := range threads {
			if thread.ID == ask.ThreadID && thread.Waiting(ask.CorrelationID) {
				open = append(open, streams.ThreadRef{ThreadID: ask.ThreadID, CorrelationID: ask.CorrelationID})
			}
		}
	}
	plain := reply
	if len(open) > 0 {
		reply.thread, reply.correlation, reply.also = open[0].ThreadID, open[0].CorrelationID, open[1:]
	}
	post, err := t.R.postBoard(t.C, t.D, reply, false)
	if errors.Is(err, streams.ErrThreadRule) {
		post, _ = t.R.postBoard(t.C, t.D, plain, false)
	}
	return post
}

// noAnswer says on the stream why an agent did not answer, so that nobody waits.
func (t *TeamTalk) noAnswer(ctx context.Context, spec model.SpecialistTemplate, run model.SpecialistRun, questions []model.TeamQuestion, late bool) {
	id, bus := streams.CaseStreamID(t.C.ID), t.R.bus()
	for _, ask := range questions {
		if ask.ThreadID == "" {
			continue
		}
		var err error
		if late && ask.DeadlineAt != "" {
			err = bus.Expire(ctx, id, ask.DeadlineAt)
		} else {
			_, err = bus.Publish(ctx, id, streams.AgentMessage{
				ID: "decline:" + ask.CorrelationID, Kind: streams.KindDecline, ThreadID: ask.ThreadID, CorrelationID: ask.CorrelationID, CaseID: t.C.ID, DomainID: t.D.ID,
				AuthorID: first(spec.ID, spec.Role), AuthorRole: first(spec.Role, spec.ID), Mentions: []string{ask.From},
				Body: redact.Text(first(run.Detail, run.Status)), CreatedAt: t.R.host.Clock().NowISO(), Provenance: writtenBy(run), Limits: t.D.SwarmPolicy.Conversation,
			})
		}
		if err != nil && !errors.Is(err, streams.ErrThreadRule) {
			slog.Warn("missing answer not recorded", "case_id", t.C.ID, "agent", spec.ID, "err", err)
		}
	}
}

// openQuestions tells the coordinator what nobody answered.
func openQuestions(asks []model.TeamQuestion) string {
	if len(asks) == 0 {
		return ""
	}
	var b strings.Builder
	for _, ask := range asks {
		b.WriteString("- " + ask.From + " asked " + ask.To + ": " + redact.Text(ask.Question) + " (" + ask.Status + ": " + redact.Text(ask.Detail) + ")\n")
	}
	return "\nThese questions of the team got no answer. Say so in the reasons, and raise doubt, when the answer depends on one.\n" + untrusted.FencePeers(b.String())
}

// carryOn puts the follow-up questions of a reply in the conversation they continue.
func carryOn(asks, answered []model.TeamQuestion) {
	for i := range asks {
		for _, before := range answered {
			if before.ThreadID != "" && (asks[i].ThreadID == "" || before.From == asks[i].To) {
				asks[i].ThreadID = before.ThreadID
			}
		}
	}
}

// keepLatest puts each new report in the place of the agent's last one.
func keepLatest(outputs, replies []model.SpecialistRun) (replaced bool) {
	for _, reply := range replies {
		if reply.Status != "completed" || (reply.Finding == "" && reply.Answer == nil) {
			continue
		}
		for i := range outputs {
			if outputs[i].Agent == reply.Agent {
				outputs[i], replaced = reply, true
			}
		}
	}
	return replaced
}

// Mentioned wakes agents that someone named on the board after they last read it,
// so a post made while the team works still reaches them. It uses the same limits
// on posts, tokens, cost and time as the rest of the case.
func (t *TeamTalk) Mentioned(team []model.SpecialistTemplate, outputs, runs []model.SpecialistRun) ([]model.SpecialistRun, []model.SpecialistRun) {
	if t.Call.DryRun || t.R.host.AsOfActive(t.Call.context()) {
		return outputs, runs
	}
	for round := 1; round <= maxMentionRounds; round++ {
		if _, _, _, exhausted, _, _ := t.Budget.snapshot(); exhausted {
			break
		}
		asked := map[string][]model.TeamQuestion{}
		for _, spec := range team {
			id := first(spec.ID, spec.Role)
			for _, run := range outputs {
				if run.Agent == id && run.Status == "completed" && run.ReadThrough > 0 {
					if asks := t.R.unreadMentions(t.Call.context(), t.C, spec); len(asks) > 0 {
						asked[id] = asks
					}
				}
			}
		}
		if len(asked) == 0 {
			break
		}
		replies := t.replies(team, outputs, asked, round)
		runs = append(runs, replies...)
		if !keepLatest(outputs, replies) {
			break
		}
	}
	return outputs, runs
}

func (t *TeamTalk) replies(team []model.SpecialistTemplate, outputs []model.SpecialistRun, asked map[string][]model.TeamQuestion, round int) []model.SpecialistRun {
	ctx, span := obs.Start(t.Call.context(), "team_talk.round", obs.WithAttrs("agent_factory.round", round, "agent_factory.team.asked", len(asked)))
	defer span.End()
	call := t.Call
	call.Ctx = ctx
	var awake []model.SpecialistTemplate
	for _, spec := range team {
		if len(asked[first(spec.ID, spec.Role)]) > 0 {
			awake = append(awake, spec)
		}
	}
	replies := make([]model.SpecialistRun, len(awake))
	slots := make(chan struct{}, max(1, t.Policy.MaxConcurrency))
	var wg sync.WaitGroup
	var missing sync.Mutex
	for i, spec := range awake {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			questions := asked[first(spec.ID, spec.Role)]
			briefed := spec
			briefed.Prompt += t.questionBrief(ctx, outputs, questions) + teammates(spec, team)
			told := brief{read: readReports(outputs)}
			keepsTools := escalationRole(t.D, spec)
			for _, ask := range questions {
				told.ask(ask, keepsTools)
			}
			own := call
			if within := t.answerTime(); within > 0 {
				limited, cancel := context.WithTimeout(ctx, within)
				defer cancel()
				own.Ctx = limited
			}
			own.briefs = map[string]brief{first(spec.ID, spec.Role): told}
			run := t.R.RunSpecialist(t.C, t.D, t.Req, t.Facts, t.Lessons, briefed, t.Policy, t.Budget, own)
			run.Prompt, run.Answers = spec.Prompt, questions
			if err := t.R.ValidateSpecialistContribution(t.C, t.D, spec, run, t.Call.DryRun); err != nil {
				run.Status, run.Detail = "failed", err.Error()
			}
			carryOn(run.Asks, questions)
			if run.Status != "completed" {
				late := own.Ctx.Err() != nil && ctx.Err() == nil
				if !t.Call.DryRun {
					t.noAnswer(ctx, spec, run, questions, late)
				}
				status, detail := "declined", first(run.Detail, run.Status)
				if late {
					status, detail = "timed_out", "no answer in time"
				}
				missing.Lock()
				for _, ask := range questions {
					t.unanswered(ask, status, detail)
				}
				missing.Unlock()
			} else if !t.Call.DryRun {
				var to []string
				for _, ask := range questions {
					to = append(to, ask.From)
				}
				reply := reportPost(spec, run, model.BoardKindReply, fmt.Sprint(RunContribution(run)))
				reply.mentions = to
				run.PostID = t.answer(reply, questions).ID
				t.R.commitBoard(ctx, t.C, spec, run)
				t.R.RecordRosterUsage(t.C, spec, run.Usage, "idle", "parked", false)
			}
			replies[i] = run
		}()
	}
	wg.Wait()
	return replies
}

// questionBrief shows a woken agent the board and what it was asked. What agents
// wrote is fenced as data. Only a person's question stands outside.
func (t *TeamTalk) questionBrief(ctx context.Context, outputs []model.SpecialistRun, questions []model.TeamQuestion) string {
	var b strings.Builder
	b.WriteString("\nYou have already reported. Here is the case board with everyone's latest report, yours included.\n")
	b.WriteString(t.R.peerReports(ctx, t.C, t.D, outputs, ReportRoom(t.C, t.Facts)))
	var people, peers []string
	for _, ask := range questions {
		line := "- " + ask.From + ": " + redact.Text(t.R.screenPeer(ctx, t.C, t.D, ask.From, ask.Question, ask.Provenance))
		if ask.Provenance != nil && ask.Provenance.AuthorKind == model.AuthorPerson {
			people = append(people, line)
		} else {
			peers = append(peers, line)
		}
	}
	if len(people) > 0 {
		b.WriteString("\nPeople who may decide this case ask you:\n" + strings.Join(people, "\n"))
	}
	if len(peers) > 0 {
		b.WriteString("\nYour teammates ask you:\n" + untrusted.FencePeers(strings.Join(peers, "\n")))
	}
	b.WriteString("\nLook at the case again, answer the questions, and then give your whole report again. Correct it where you were wrong. Keep it where the case supports you, even when others disagree, and say what in the case settles it.")
	return b.String()
}

// teammates tells an agent whom it may ask.
func teammates(spec model.SpecialistTemplate, team []model.SpecialistTemplate) string {
	var others []string
	for _, other := range team {
		if id := first(other.ID, other.Role); id != first(spec.ID, spec.Role) {
			others = append(others, id+" ("+first(other.Role, id)+")")
		}
	}
	if len(others) == 0 {
		return ""
	}
	return "\nYour teammates: " + strings.Join(others, ", ") + ". To ask one of them something, add it to questions with their id in to. Ask only when the reply could change the result, at most two questions. Otherwise leave questions empty."
}

func asksOf(runs []model.SpecialistRun) []model.TeamQuestion {
	var asks []model.TeamQuestion
	for _, run := range runs {
		asks = append(asks, run.Asks...)
	}
	return asks
}

// withQuestions adds the questions key to a reply contract.
func withQuestions(schema map[string]any) map[string]any {
	text := map[string]any{"type": "string"}
	out := map[string]any{}
	for key, value := range schema {
		out[key] = value
	}
	properties := map[string]any{"questions": map[string]any{"type": "array", "items": map[string]any{
		"type": "object", "additionalProperties": false, "required": []any{"to", "question"},
		"properties": map[string]any{"to": text, "question": text},
	}}}
	for key, value := range asMap(schema["properties"]) {
		properties[key] = value
	}
	required, _ := schema["required"].([]any)
	out["properties"], out["required"] = properties, append(append([]any{}, required...), "questions")
	return out
}

func questionsFrom(author string, parsed map[string]any, by *model.Provenance) []model.TeamQuestion {
	var asks []model.TeamQuestion
	for _, raw := range anySlice(parsed["questions"]) {
		ask := asMap(raw)
		to, question := strings.TrimPrefix(strings.TrimSpace(asString(ask["to"])), "@"), strings.TrimSpace(asString(ask["question"]))
		if to == "" || question == "" || len(asks) == maxQuestionsPerReport {
			continue
		}
		if len(question) > maxQuestionLength {
			question = strings.ToValidUTF8(question[:maxQuestionLength], "")
		}
		asks = append(asks, model.TeamQuestion{From: author, To: to, Question: redact.Text(question), Provenance: by})
	}
	return asks
}
