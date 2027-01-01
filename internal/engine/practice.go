package engine

import (
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

func configurationTeam(d model.Domain) []string {
	if d.TeamMode == model.TeamSpecialists {
		return []string{"specialist-team"}
	}
	return []string{"single-request"}
}

func (f *Factory) requirePolicyActor(actorID, op string) (model.Person, error) {
	person, err := f.person(actorID)
	if err != nil {
		return model.Person{}, f.refuse(op, "only an owner or policy actor can change domain runtime settings")
	}
	if !contains(person.Authorities, "owner") && !contains(person.Authorities, "policy") {
		return model.Person{}, f.refuse(op, "only an owner or policy actor can change domain runtime settings")
	}
	return person, nil
}

func (f *Factory) ListDomains() ([]model.Domain, error) {
	rows, err := f.listKind("domain")
	if err != nil {
		return nil, err
	}
	out := make([]model.Domain, 0, len(rows))
	for _, raw := range rows {
		d, err := decode[model.Domain](raw)
		if err != nil {
			return nil, err
		}
		if d.ExecutionMode == "" {
			d.ExecutionMode = model.ModeLive
		}
		if d.TeamMode == "" {
			d.TeamMode = model.TeamSingle
		}
		out = append(out, d)
	}
	return out, nil
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

type missingPracticeTarget struct{ name string }

func (m missingPracticeTarget) Name() string { return m.name }
func (m missingPracticeTarget) Capabilities() target.Capabilities {
	return target.Capabilities{}
}
func (m missingPracticeTarget) ReadState() (map[string]any, error) {
	return map[string]any{}, nil
}
func (m missingPracticeTarget) Send(string, map[string]any, map[string]any) target.SendResult {
	return target.SendResult{Proof: "shadow target refused send"}
}
func (m missingPracticeTarget) Lookup(string) *target.SendResult { return nil }
func (m missingPracticeTarget) Remembers(string) bool            { return false }
