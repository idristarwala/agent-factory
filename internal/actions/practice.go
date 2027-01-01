package actions

import "github.com/idristarwala/agent-factory/internal/target"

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
