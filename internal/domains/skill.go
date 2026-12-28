package domains

import (
	"fmt"
	"strings"
)

func splitSkillFrontmatter(body string) (mode, text string) {
	text = body
	trimmed := strings.TrimPrefix(body, "\ufeff")
	if !strings.HasPrefix(trimmed, "---\n") && !strings.HasPrefix(trimmed, "---\r\n") {
		return "", body
	}
	rest := trimmed[3:]
	rest = strings.TrimPrefix(rest, "\r\n")
	rest = strings.TrimPrefix(rest, "\n")
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", body
	}
	front := rest[:end]
	after := rest[end+4:]
	after = strings.TrimPrefix(after, "\r\n")
	after = strings.TrimPrefix(after, "\n")
	for _, line := range strings.Split(front, "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.ToLower(strings.TrimSpace(strings.Trim(val, `"'`)))
		if key == "extends_mode" || key == "skill_mode" || key == "prompt_mode" {
			if validSkillMode(val) {
				mode = val
			}
		}
	}
	return mode, after
}

func validSkillMode(mode string) bool {
	switch mode {
	case "append", "prepend", "replace":
		return true
	default:
		return false
	}
}

func composeSkill(base, child []skillPart, mode string) ([]skillPart, string) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "append"
	}
	if !validSkillMode(mode) {
		mode = "append"
	}
	if len(child) == 0 {
		return append([]skillPart{}, base...), joinSkill(base)
	}
	if len(base) == 0 || mode == "replace" {
		out := append([]skillPart{}, child...)
		for i := range out {
			out[i].Mode = mode
		}
		return out, joinSkill(out)
	}
	var out []skillPart
	switch mode {
	case "prepend":
		out = append(out, child...)
		out = append(out, base...)
	default:
		out = append(out, base...)
		out = append(out, child...)
	}
	for i := range out {
		if out[i].Mode == "" {
			out[i].Mode = mode
		}
	}
	return out, joinSkill(out)
}

func joinSkill(parts []skillPart) string {
	var b strings.Builder
	for i, part := range parts {
		text := strings.TrimSpace(part.Text)
		if text == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(text)
		_ = i
	}
	if b.Len() == 0 {
		return ""
	}
	return b.String() + "\n"
}

func skillSections(parts []skillPart, role string) []SkillSection {
	out := make([]SkillSection, 0, len(parts))
	for _, part := range parts {
		out = append(out, SkillSection{
			Source: part.Source,
			Ref:    part.Ref,
			Mode:   part.Mode,
			Role:   role,
			Hash:   hashText(part.Text),
		})
	}
	return out
}

func validateSkillMode(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" || validSkillMode(mode) {
		return nil
	}
	return fmt.Errorf("skill_mode must be append, prepend, or replace")
}
