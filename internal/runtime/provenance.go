package runtime

import (
	"context"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

const coordinatorID = "coordinator"

// injectionSource marks a taint source of a case where an attack was suspected.
const injectionSource = "injection:"

// reading collects where the text in an agent's prompt came from. An agent passes
// the worst of it on with everything that it writes.
type reading struct {
	taint   string
	sources []string
	parents []string
}

func (r *reading) add(taint, source, parent string) {
	r.taint = model.MaxTaint(r.taint, taint)
	if source != "" && model.MaxTaint(taint) != model.TaintClean && !contains(r.sources, source) {
		r.sources = append(r.sources, source)
	}
	if parent != "" && !contains(r.parents, parent) {
		r.parents = append(r.parents, parent)
	}
}

// join adds another reading. One without a taint is of somebody who read nothing.
func (r *reading) join(other reading) {
	if other.taint == "" {
		return
	}
	r.taint = model.MaxTaint(r.taint, other.taint)
	for _, source := range other.sources {
		if !contains(r.sources, source) {
			r.sources = append(r.sources, source)
		}
	}
	for _, parent := range other.parents {
		r.add(model.TaintClean, "", parent)
	}
}

// readCase is what every agent of a case reads: the facts, and what earlier work on
// the case brought in from outside.
func readCase(c model.Case, facts []model.Evidence) reading {
	got := reading{taint: model.TaintClean}
	for _, fact := range facts {
		if fact.Untrusted {
			got.add(model.TaintUntrusted, "evidence:"+first(fact.Name, fact.ID), "")
		}
	}
	for _, source := range c.TaintSources {
		switch {
		case strings.HasPrefix(source, injectionSource):
			got.add(model.TaintSuspected, strings.TrimPrefix(source, injectionSource), "")
		case strings.HasPrefix(source, "mcp:"), strings.HasPrefix(source, "stream:"):
			got.add(model.TaintUntrusted, source, "")
		}
	}
	return got
}

// readTool adds the result of one tool call.
func (r *reading) readTool(trace model.ToolTrace) {
	source := toolSource(trace.ToolName)
	switch {
	case trace.InjectionSuspected:
		r.add(model.TaintSuspected, source, "")
	case trace.Untrusted, trace.ToolName == toolWebSearch && !trace.IsError:
		r.add(model.TaintUntrusted, source, "")
	}
}

// taintFromRuns marks a case with what its agents read. That keeps an action or a
// standing permission behind the approval that the domain asks for.
func taintFromRuns(c model.Case, runs []model.SpecialistRun) model.Case {
	add := func(source string) {
		c.Tainted = true
		if !contains(c.TaintSources, source) {
			c.TaintSources = append(append([]string{}, c.TaintSources...), source)
		}
	}
	for _, run := range runs {
		// An agent that never started has read nothing.
		if run.TaintLevel == "" || run.TaintLevel == model.TaintClean {
			continue
		}
		for _, source := range run.TaintSources {
			add(source)
			if run.TaintLevel == model.TaintSuspected {
				add(injectionSource + source)
			}
		}
		if len(run.TaintSources) == 0 {
			add("agent:" + run.Agent)
		}
	}
	return c
}

// writtenBy is the provenance of what an agent writes after a run.
func writtenBy(run model.SpecialistRun) *model.Provenance {
	return &model.Provenance{
		AuthorKind: model.AuthorAgent, ModelID: run.Model, TaintLevel: model.MaxTaint(run.TaintLevel), TaintSources: run.TaintSources,
		Tools: run.OfferedTools, ParentMessageIDs: run.ReadFrom,
	}
}

// writtenByCoordinator is the provenance of what the coordinator writes after it
// read the reports of its team.
func writtenByCoordinator(modelID string, runs []model.SpecialistRun) *model.Provenance {
	read := readReports(runs)
	return &model.Provenance{AuthorKind: model.AuthorCoordinator, ModelID: modelID, TaintLevel: read.taint, TaintSources: read.sources, ParentMessageIDs: read.parents}
}

// reportPost is the board post of a report. Its usage counts toward the case.
func reportPost(spec model.SpecialistTemplate, run model.SpecialistRun, kind, body string) newPost {
	return newPost{authorID: first(spec.ID, spec.Role), role: first(spec.Role, spec.ID), kind: kind, body: body, usage: run.Usage, cost: run.Cost, by: writtenBy(run)}
}

// diagnosis is the post about a report that broke the rules of its agent.
func diagnosis(spec model.SpecialistTemplate, run model.SpecialistRun, text string) newPost {
	post := reportPost(spec, run, model.BoardKindChallenge, text)
	post.usage, post.cost = model.TokenUsage{}, 0
	return post
}

func readReports(runs []model.SpecialistRun) reading {
	got := reading{taint: model.TaintClean}
	for _, run := range runs {
		got.join(reading{taint: run.TaintLevel, sources: run.TaintSources})
		got.add(model.TaintClean, "", run.PostID)
	}
	return got
}

// brief is what the team passes to one agent besides the case.
type brief struct {
	read reading
	// limit holds the only tools the agent may use, when limited is set.
	limited bool
	limit   map[string]bool
}

// ask adds a question of another agent. The agent that answers works for the one
// that asked, so it may use only the tools that both of them have. That way a
// message cannot borrow tools that its author was not given. The coordinator and
// people have no such limit. Neither has a role that the domain declares for
// escalation, whose tools its owner fixed.
func (b *brief) ask(question model.TeamQuestion, keepsTools bool) {
	p := question.Provenance
	if p == nil {
		p = &model.Provenance{AuthorKind: model.AuthorUnverified, TaintLevel: model.TaintUntrusted}
	}
	b.read.add(p.TaintLevel, "", question.PostID)
	b.read.join(reading{taint: p.TaintLevel, sources: p.TaintSources})
	if keepsTools || p.AuthorKind == model.AuthorCoordinator || p.AuthorKind == model.AuthorPerson {
		return
	}
	both := map[string]bool{}
	for _, name := range p.Tools {
		if !b.limited || b.limit[name] {
			both[name] = true
		}
	}
	b.limited, b.limit = true, both
}

func (b brief) scope(tools []RegisteredTool) []RegisteredTool {
	if !b.limited {
		return tools
	}
	var out []RegisteredTool
	for _, tool := range tools {
		if b.limit[tool.Name] {
			out = append(out, tool)
		}
	}
	return out
}

// escalationRole reports whether the domain's owner declared this agent as one that
// settles what others cannot. An agent that a model made never counts.
func escalationRole(d model.Domain, spec model.SpecialistTemplate) bool {
	for _, own := range d.Specialists {
		if first(own.ID, own.Role) == first(spec.ID, spec.Role) && own.Role == spec.Role && own.CreatedBy == "" {
			return contains(d.SwarmPolicy.EscalationRoles, own.Role)
		}
	}
	return false
}

// screenPeer checks a suspect message of another agent the way tool results are
// checked, also when the domain turned that off. The judge runs only here.
func (r *Runner) screenPeer(ctx context.Context, c model.Case, d model.Domain, author, text string, p *model.Provenance) string {
	if p == nil || p.AuthorKind == model.AuthorPerson || p.TaintLevel != model.TaintSuspected && p.AuthorKind != model.AuthorUnverified {
		return text
	}
	d.ToolGuardrail.Enabled = true
	screened, _ := r.ApplyToolResultGuardrail(ctx, c, d, "message from "+author, text)
	return StringifyToolResult(screened)
}

// peerReports shows the reports of a team as data.
func (r *Runner) peerReports(ctx context.Context, c model.Case, d model.Domain, runs []model.SpecialistRun, room int) string {
	var b strings.Builder
	for _, run := range runs {
		text := r.screenPeer(ctx, c, d, run.Agent, ReportText(run, room), writtenBy(run))
		b.WriteString("\nReport from " + run.Agent + ": " + text)
	}
	return untrusted.FencePeers(strings.TrimPrefix(b.String(), "\n"))
}
