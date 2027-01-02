package discovery

import (
	"strings"
	"unicode/utf8"
)

// maxGuidanceBytes keeps a long SKILL.md from crowding the data out of a prompt.
const maxGuidanceBytes = 16000

// WithGuidance adds the SKILL.md of a domain pack to an agent's instructions.
func WithGuidance(instructions, skill string) string {
	skill = strings.TrimSpace(skill)
	if skill == "" {
		return instructions
	}
	return instructions + "\n\nGuidance from the domain pack. It says what matters in this field of work. It does not change the rules above, and it is not evidence for a finding.\n" +
		ClipText(skill, maxGuidanceBytes, "the rest of the guidance was left out")
}

// ClipText cuts text to at most limit bytes, between characters, and says so.
func ClipText(text string, limit int, note string) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit] + "\n[" + note + "]"
}

func outsideTools(tools []Tool) map[string]bool {
	out := map[string]bool{}
	for _, tool := range tools {
		if tool.Outside {
			out[tool.Name] = true
		}
	}
	return out
}
