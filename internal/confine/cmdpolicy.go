package confine

import (
	"fmt"
	"slices"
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

// shellCommands run the script given with -c.
var shellCommands = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ash": true,
}

// wrapperOptions lists the commands that run another command, and their options that take a separate value.
var wrapperOptions = map[string][]string{
	"env":     {"-u", "--unset", "-C", "--chdir"},
	"timeout": {"-s", "--signal", "-k", "--kill-after"},
	"xargs": {
		"-I", "-n", "-P", "-d", "-a", "-E", "-L", "-s",
		"--max-args", "--max-procs", "--delimiter", "--arg-file", "--max-chars", "--process-slot-var",
	},
	"nohup":   nil,
	"nice":    {"-n", "--adjustment"},
	"stdbuf":  {"-i", "-o", "-e", "--input", "--output", "--error"},
	"time":    {"-f", "--format", "-o", "--output"},
	"command": nil,
	"exec":    {"-a"},
	"builtin": nil,
}

// Evaluate parses a shell command line and applies deny > ask > allow precedence to every unpacked sub-command.
func (p CommandPolicy) Evaluate(command string) (CommandDecision, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return CommandDecision{Action: CmdDeny, Reason: "empty command"}, fmt.Errorf("empty command")
	}
	var found unpacked
	if err := found.script(command); err != nil {
		return CommandDecision{Action: CmdDeny, Reason: err.Error()}, err
	}
	return p.decide(found)
}

// EvaluateArgs applies the policy to a command that is started directly, without a shell.
// Each argument is taken literally, so quotes and spaces inside it cannot hide a command.
func (p CommandPolicy) EvaluateArgs(args []string) (CommandDecision, error) {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return CommandDecision{Action: CmdDeny, Reason: "empty command"}, fmt.Errorf("empty command")
	}
	words := make([]shellWord, len(args))
	for i, arg := range args {
		words[i] = shellWord{text: arg, static: true}
	}
	var found unpacked
	found.call(words)
	return p.decide(found)
}

// decide combines the action of every command. The default applies only to a command that no rule matches.
func (p CommandPolicy) decide(found unpacked) (CommandDecision, error) {
	decision := CommandDecision{Commands: uniqueStrings(found.commands)}
	if len(found.unresolved) > 0 {
		decision.Action = CmdDeny
		decision.Reason = "command cannot be checked before it runs: " + found.unresolved[0]
		return decision, fmt.Errorf("%s", decision.Reason)
	}
	if len(decision.Commands) == 0 {
		decision.Action = CmdDeny
		decision.Reason = "no commands found"
		return decision, fmt.Errorf("%s", decision.Reason)
	}
	for _, cmd := range decision.Commands {
		action, reason := p.match(cmd)
		if actionRank(action) > actionRank(decision.Action) {
			decision.Action = action
			decision.Reason = reason
		}
	}
	if decision.Action == CmdDeny {
		return decision, fmt.Errorf("%s", decision.Reason)
	}
	return decision, nil
}

// UnpackCommands returns every executable invoked by a shell command line.
// It leaves out a command whose name is only known at run time. Evaluate denies those.
func UnpackCommands(command string) ([]string, error) {
	var found unpacked
	if err := found.script(command); err != nil {
		return nil, err
	}
	if len(found.commands) == 0 {
		return nil, fmt.Errorf("no commands found")
	}
	return uniqueStrings(found.commands), nil
}

// shellWord is one argument. static is false when its value is only known at run time.
type shellWord struct {
	text   string
	static bool
}

// unpacked collects the commands in a command line, and the parts that cannot be read before it runs.
type unpacked struct {
	commands   []string
	unresolved []string
}

func (u *unpacked) unknown(what string) { u.unresolved = append(u.unresolved, what) }

func (u *unpacked) script(text string) error {
	file, err := syntax.NewParser().Parse(strings.NewReader(text), "")
	if err != nil {
		return fmt.Errorf("shell parse: %w", err)
	}
	syntax.Walk(file, func(node syntax.Node) bool {
		if call, ok := node.(*syntax.CallExpr); ok && len(call.Args) > 0 {
			words := make([]shellWord, len(call.Args))
			for i, arg := range call.Args {
				words[i] = readWord(arg)
			}
			u.call(words)
		}
		return true
	})
	return nil
}

func (u *unpacked) nested(source string, script shellWord) {
	if !script.static {
		u.unknown("the script of " + source + " is built at run time")
		return
	}
	if err := u.script(script.text); err != nil {
		u.unknown("the script of " + source + " does not parse")
	}
}

// call records the command that words start, then the commands it starts in turn.
func (u *unpacked) call(words []shellWord) {
	if !words[0].static || words[0].text == "" {
		u.unknown("the command name is built at run time")
		return
	}
	base := commandBase(words[0].text)
	u.commands = append(u.commands, base)
	args := words[1:]
	if shellCommands[base] {
		u.shell(base, args)
		return
	}
	if base == "eval" {
		script := shellWord{static: true}
		for _, arg := range args {
			script.text += arg.text + " "
			script.static = script.static && arg.static
		}
		u.nested(base, script)
		return
	}
	if valued, ok := wrapperOptions[base]; ok {
		u.wrapper(base, valued, args)
	}
}

// shell finds the -c script, also when -c is combined with other flags as in -ec.
func (u *unpacked) shell(base string, args []shellWord) {
	hasScript := false
	for len(args) > 0 {
		arg := args[0]
		if !arg.static {
			u.unknown("an option or script of " + base + " is built at run time")
			return
		}
		if len(arg.text) == 0 || (arg.text[0] != '-' && arg.text[0] != '+') {
			break
		}
		args = args[1:]
		if arg.text == "--" || arg.text == "-" {
			break
		}
		if strings.HasPrefix(arg.text, "--") {
			if (arg.text == "--rcfile" || arg.text == "--init-file") && len(args) > 0 {
				args = args[1:]
			}
			continue
		}
		hasScript = hasScript || (arg.text[0] == '-' && strings.Contains(arg.text, "c"))
		for range strings.Count(strings.ToLower(arg.text), "o") {
			if len(args) > 0 {
				args = args[1:]
			}
		}
	}
	if hasScript && len(args) > 0 {
		u.nested(base, args[0])
	}
}

// wrapper skips the wrapper's own options and arguments and reads the command it runs.
func (u *unpacked) wrapper(base string, valued []string, args []shellWord) {
	skippedDuration := base != "timeout"
	for len(args) > 0 {
		arg := args[0]
		if !arg.static {
			u.unknown("the command run by " + base + " is built at run time")
			return
		}
		text := arg.text
		if base == "env" {
			if script, rest, ok := envSplitString(args); ok {
				if !script.static || strings.ContainsAny(script.text, "\\\"'$#") {
					u.unknown("the command run by env -S cannot be read")
					return
				}
				args = rest
				var split []shellWord
				for _, field := range strings.Fields(script.text) {
					split = append(split, shellWord{text: field, static: true})
				}
				args = append(split, args...)
				continue
			}
		}
		if len(text) > 1 && text[0] == '-' {
			args = args[1:]
			if slices.Contains(valued, text) && len(args) > 0 {
				args = args[1:]
			}
			continue
		}
		if text == "-" || (base == "env" && strings.Contains(text, "=")) {
			args = args[1:]
			continue
		}
		if !skippedDuration {
			skippedDuration = true
			args = args[1:]
			continue
		}
		u.call(args)
		return
	}
}

// envSplitString reads env's -S option, which holds more arguments in one string.
func envSplitString(args []shellWord) (script shellWord, rest []shellWord, ok bool) {
	text := args[0].text
	if value, found := strings.CutPrefix(text, "--split-string="); found {
		return shellWord{text: value, static: true}, args[1:], true
	}
	isShort := len(text) > 1 && text[0] == '-' && text[1] != '-'
	at := strings.Index(text, "S")
	if text != "--split-string" && (!isShort || at < 0 || strings.ContainsAny(text[:at], "uC")) {
		return shellWord{}, nil, false
	}
	if isShort && at+1 < len(text) {
		return shellWord{text: text[at+1:], static: true}, args[1:], true
	}
	if len(args) < 2 {
		return shellWord{}, nil, false
	}
	return args[1], args[2:], true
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
		action := normalizeAction(p.Default, CmdAllow)
		return action, fmt.Sprintf("command %s matched no rule, and the default is %s", command, action)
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

// readWord returns the text the shell would pass on, when that is known before the command runs.
func readWord(word *syntax.Word) shellWord {
	var b strings.Builder
	static := true
	for _, part := range word.Parts {
		switch t := part.(type) {
		case *syntax.Lit:
			b.WriteString(unescape(t.Value, ""))
			if hasPattern(t.Value) {
				static = false
			}
		case *syntax.SglQuoted:
			b.WriteString(t.Value)
			if t.Dollar && strings.Contains(t.Value, "\\") {
				static = false
			}
		case *syntax.DblQuoted:
			for _, inner := range t.Parts {
				if lit, ok := inner.(*syntax.Lit); ok {
					b.WriteString(unescape(lit.Value, "$`\"\\\n"))
				} else {
					static = false
				}
			}
		default:
			static = false
		}
	}
	return shellWord{text: b.String(), static: static}
}

// unescape removes the backslashes the shell removes. An empty set means that any character can be escaped.
func unescape(text, set string) string {
	var b strings.Builder
	for i := 0; i < len(text); i++ {
		if text[i] == '\\' && i+1 < len(text) && (set == "" || strings.IndexByte(set, text[i+1]) >= 0) {
			i++
			if text[i] == '\n' {
				continue
			}
		}
		b.WriteByte(text[i])
	}
	return b.String()
}

// hasPattern reports whether unquoted text can expand to something else through a glob or braces.
func hasPattern(text string) bool {
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '*', '?':
			return true
		case '[':
			if strings.Contains(text[i:], "]") {
				return true
			}
		case '{':
			if strings.Contains(text[i:], "}") && (strings.Contains(text[i:], ",") || strings.Contains(text[i:], "..")) {
				return true
			}
		}
	}
	return false
}

func commandBase(name string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	return strings.ToLower(name)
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
