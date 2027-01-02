package domaintest

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// TreeOptions controls a hermetic execution-tree run.
type TreeOptions struct {
	SkillsDisabled bool
	Script         []providers.Response
	// Provider replaces the scripted provider when set.
	Provider providers.Provider
}

// TreeReport records tool trajectories and artifacts from a hermetic run.
type TreeReport struct {
	CaseID     string   `json:"case_id"`
	Tools      []string `json:"tools"`
	Reply      string   `json:"reply"`
	Artifacts  []string `json:"artifacts"`
	SkillLift  float64  `json:"skill_lift,omitempty"`
	Governance []string `json:"governance,omitempty"`
}

type scriptedProvider struct {
	mu     sync.Mutex
	script []providers.Response
	calls  int
}

func (s *scriptedProvider) Name() string { return "scripted" }
func (s *scriptedProvider) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.calls >= len(s.script) {
		return providers.Response{Text: `{"answer":"complete","reasons":["script exhausted"],"doubt":0.1,"cited_evidence":[]}`}, nil
	}
	resp := s.script[s.calls]
	s.calls++
	return resp, nil
}

// RunTree boots a domain in t.TempDir-equivalent workDir against a scripted provider.
func RunTree(workDir, domainDir string, opts TreeOptions) (TreeReport, error) {
	provider := opts.Provider
	if provider == nil {
		provider = &scriptedProvider{script: opts.Script}
	}
	f, err := engine.Open(filepath.Join(workDir, "tree.db"), provider, nil)
	if err != nil {
		return TreeReport{}, err
	}
	defer f.Close()
	f.WithoutSkills = opts.SkillsDisabled
	d, _, err := f.LoadDomain(domainDir, nil)
	if err != nil {
		return TreeReport{}, err
	}
	c, err := f.Admit(d.ID, "tree-case", nil, "")
	if err != nil {
		return TreeReport{}, err
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		return TreeReport{}, err
	}
	report := TreeReport{CaseID: c.ID}
	if d.GovernanceMode != "" {
		report.Governance = append(report.Governance, d.GovernanceMode)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		return report, err
	}
	report.Reply = fmt.Sprint(prop.Answer)
	if loaded, getErr := f.Store.Get("case", c.ID); getErr == nil && loaded != nil {
		if traces, ok := loaded["tool_traces"].([]any); ok {
			for _, item := range traces {
				if m, ok := item.(map[string]any); ok {
					report.Tools = append(report.Tools, fmt.Sprint(m["tool_name"]))
				}
			}
		}
	}
	_ = prop
	if arts, listErr := f.Store.List("artifact", 100, 0); listErr == nil {
		for _, art := range arts {
			if id, ok := art["id"].(string); ok {
				report.Artifacts = append(report.Artifacts, id)
			}
		}
	}
	_ = model.Case{}
	return report, nil
}

// SkillLift compares a skills-enabled run with a SkillsDisabled run.
func SkillLift(enabled, disabled TreeReport) float64 {
	if enabled.Reply == "" && disabled.Reply == "" {
		return 0
	}
	if enabled.Reply == disabled.Reply {
		return 0
	}
	return 1
}
