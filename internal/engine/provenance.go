package engine

import (
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/llm"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (f *Factory) skillAuthority(domainID string) string {
	loaded := f.loadedDomain(domainID)
	return llm.SkillAuthority(loaded.OperatorLoaded || loaded.ID == "")
}

func (f *Factory) assembleWindow(c model.Case, d model.Domain, cfg model.Configuration, lessons []string, snapshot map[string]any, userText string) llm.Window {
	var window llm.Window
	skillAuth := f.skillAuthority(d.ID)
	instructions := cfg.Instructions
	if skillAuth == llm.AuthorityOperator {
		window.Add(llm.Part{Role: "system", Content: instructions, Source: llm.SourceDomainPolicy, Authority: llm.AuthorityOperator})
		if d.Goal != "" {
			window.Add(llm.Part{Role: "system", Content: d.Goal, Source: llm.SourceDomainPolicy, Authority: llm.AuthorityOperator})
		}
	} else {
		window.Add(llm.Part{Role: "user", Content: instructions, Source: "skill:" + d.ID, Authority: llm.Cap(llm.AuthorityOperator, skillAuth)})
	}
	for _, lesson := range lessons {
		window.Add(llm.Part{Role: "system", Content: lesson, Source: "lesson", Authority: llm.AuthorityOperator})
	}
	if snapshot != nil {
		raw, _ := json.Marshal(snapshot)
		auth := llm.AuthorityNone
		src := "evidence_source:snapshot"
		if facts, ok := snapshot["facts"].([]map[string]any); ok {
			_ = facts
		}
		window.Add(llm.Part{Role: "user", Content: string(raw), Source: src, Authority: auth})
	}
	if userText != "" {
		window.Add(llm.Part{Role: "user", Content: userText, Source: llm.SourceUser, Authority: llm.AuthorityUser})
	}
	for _, msg := range c.Messages {
		auth := msg.Authority
		src := msg.Source
		if auth == "" {
			switch msg.Role {
			case "system":
				auth = llm.AuthorityOperator
				src = llm.SourceDomainPolicy
			case "user":
				auth = llm.AuthorityUser
				src = llm.SourceUser
			case "tool":
				auth = llm.AuthorityNone
				src = "mcp:" + msg.Name
			default:
				auth = llm.AuthorityNone
				src = llm.SourceAssistant
			}
		}
		if msg.Role == "system" && llm.Rank(auth) < llm.Rank(llm.AuthorityOperator) {
			window.Add(llm.Part{Role: "user", Content: msg.Content, Source: src, Authority: auth})
			continue
		}
		window.Add(llm.Part{Role: msg.Role, Content: msg.Content, Source: src, Authority: auth})
	}
	return window
}

func (f *Factory) persistProvenance(c *model.Case, window llm.Window, kind string) {
	if c == nil {
		return
	}
	c.Tainted = window.Tainted || c.Tainted
	for _, src := range window.TaintSources {
		if !contains(c.TaintSources, src) {
			c.TaintSources = append(c.TaintSources, src)
		}
	}
	c.ContextProvenance = nil
	for _, part := range window.Parts {
		c.ContextProvenance = append(c.ContextProvenance, model.ContextPart{
			Role: part.Role, Source: part.Source, Authority: part.Authority, Tainted: part.Authority == llm.AuthorityNone,
		})
	}
	c.UpdatedAt = f.Clock.NowISO()
	_ = f.save("case", c.ID, *c)
	f.event(kind, map[string]any{
		"case_id": c.ID, "tainted": c.Tainted, "taint_sources": c.TaintSources, "provenance": window.Provenance(),
	})
}

func stampMessage(msg model.ChatMessage, source, authority string) model.ChatMessage {
	msg.Source = source
	msg.Authority = authority
	return msg
}

func (f *Factory) taintedWriteBlocked(c model.Case, d model.Domain, mutating bool) error {
	if !mutating || !c.Tainted {
		return nil
	}
	policy := d.TaintPolicy
	if policy.BlocksWrites() {
		return f.refuse("tool", "tainted run cannot call write tools")
	}
	return nil
}
