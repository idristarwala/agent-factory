package confine

import (
	"fmt"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	CmdAllow = "allow"
	CmdAsk   = "ask"
	CmdDeny  = "deny"
)

// CommandRule is one deny, ask, or allow entry. Deny wins over ask, which wins over allow.
type CommandRule struct {
	Pattern string `json:"pattern" yaml:"pattern"`
	Action  string `json:"action" yaml:"action"`
}

// CommandPolicy evaluates shell commands after unpacking pipes, substitutions, and wrappers.
type CommandPolicy struct {
	Default string        `json:"default,omitempty" yaml:"default"`
	Rules   []CommandRule `json:"rules,omitempty" yaml:"rules"`
}

// CommandDecision is the policy result for one analyzed command line.
type CommandDecision struct {
	Action   string   `json:"action"`
	Commands []string `json:"commands"`
	Reason   string   `json:"reason,omitempty"`
}

var wrapperCommands = map[string]bool{
	"env": true, "timeout": true, "xargs": true, "nohup": true,
	"nice": true, "stdbuf": true, "time": true, "command": true,
}

// Evaluate parses command and applies deny > ask > allow precedence to every unpacked sub-command.
func (p CommandPolicy) Evaluate(command string) (CommandDecision, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return CommandDecision{Action: CmdDeny, Reason: "empty command"}, fmt.Errorf("empty command")
	}
	cmds, err := UnpackCommands(command)
	if err != nil {
		return CommandDecision{Action: CmdDeny, Reason: err.Error()}, err
	}
	decision := CommandDecision{Action: normalizeAction(p.Default, CmdAllow), Commands: cmds}
	rank := actionRank(decision.Action)
	for _, cmd := range cmds {
		action, reason := p.match(cmd)
		if actionRank(action) > rank {
			rank = actionRank(action)
			decision.Action = action
			decision.Reason = reason
		}
	}
	if decision.Action == CmdDeny {
		if decision.Reason == "" {
			decision.Reason = "command denied by policy"
		}
		return decision, fmt.Errorf("%s", decision.Reason)
	}
	return decision, nil
}

// UnpackCommands returns every executable invoked by a shell command line.
func UnpackCommands(command string) ([]string, error) {
	parser := syntax.NewParser()
	file, err := parser.Parse(strings.NewReader(command), "")
	if err != nil {
		return nil, fmt.Errorf("shell parse: %w", err)
	}
	var out []string
	syntax.Walk(file, func(node syntax.Node) bool {
		call, ok := node.(*syntax.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		name := wordString(call.Args[0])
		if name == "" {
			return true
		}
		base := commandBase(name)
		out = append(out, base)
		if (base == "sh" || base == "bash" || base == "zsh" || base == "dash") && len(call.Args) >= 3 {
			if wordString(call.Args[1]) == "-c" {
				nested, nestErr := UnpackCommands(wordString(call.Args[2]))
				if nestErr == nil {
					out = append(out, nested...)
				}
			}
		}
		if wrapperCommands[base] {
			rest := unwrapWrapperArgs(base, call.Args[1:])
			if rest != "" {
				nested, nestErr := UnpackCommands(rest)
				if nestErr == nil {
					out = append(out, nested...)
				} else {
					out = append(out, commandBase(rest))
				}
			}
		}
		return true
	})
	if len(out) == 0 {
		return nil, fmt.Errorf("no commands found")
	}
	return uniqueStrings(out), nil
}

func (p CommandPolicy) match(command string) (string, string) {
	best := ""
	reason := ""
	bestRank := -1
	for _, rule := range p.Rules {
		if !commandMatches(rule.Pattern, command) {
			continue
		}
		action := normalizeAction(rule.Action, CmdAsk)
		if actionRank(action) > bestRank {
			bestRank = actionRank(action)
			best = action
			reason = fmt.Sprintf("command %s matched %s rule %s", command, action, rule.Pattern)
		}
	}
	if best == "" {
		return normalizeAction(p.Default, CmdAllow), ""
	}
	return best, reason
}

func commandMatches(pattern, command string) bool {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" || pattern == "*" {
		return true
	}
	return strings.EqualFold(pattern, command)
}

func wordString(word *syntax.Word) string {
	if word == nil {
		return ""
	}
	var b strings.Builder
	for _, part := range word.Parts {
		switch t := part.(type) {
		case *syntax.Lit:
			b.WriteString(t.Value)
		case *syntax.SglQuoted:
			b.WriteString(t.Value)
		case *syntax.DblQuoted:
			for _, inner := range t.Parts {
				if lit, ok := inner.(*syntax.Lit); ok {
					b.WriteString(lit.Value)
				}
			}
		}
	}
	return b.String()
}

func unwrapWrapperArgs(wrapper string, args []*syntax.Word) string {
	skipNext := false
	var kept []string
	for i, arg := range args {
		text := wordString(arg)
		if skipNext {
			skipNext = false
			continue
		}
		if text == "" {
			continue
		}
		if strings.HasPrefix(text, "-") {
			if wrapper == "timeout" && (text == "-s" || text == "-k" || text == "--signal" || text == "--kill-after") {
				skipNext = true
			}
			continue
		}
		if strings.Contains(text, "=") {
			continue
		}
		if wrapper == "timeout" && i == 0 || (wrapper == "timeout" && isDurationOrNumber(text) && len(kept) == 0) {
			continue
		}
		if wrapper == "nice" && isDurationOrNumber(text) && len(kept) == 0 {
			continue
		}
		kept = append(kept, text)
	}
	return strings.Join(kept, " ")
}

func commandBase(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(name)
}

func isDurationOrNumber(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' && r != 's' && r != 'm' && r != 'h' {
			return false
		}
	}
	return true
}

func normalizeAction(action, fallback string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case CmdAllow, CmdAsk, CmdDeny:
		return strings.ToLower(strings.TrimSpace(action))
	default:
		return fallback
	}
}

func actionRank(action string) int {
	switch action {
	case CmdDeny:
		return 3
	case CmdAsk:
		return 2
	case CmdAllow:
		return 1
	default:
		return 0
	}
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, item := range in {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}
