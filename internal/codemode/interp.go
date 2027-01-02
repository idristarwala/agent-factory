package codemode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"

	"github.com/idristarwala/agent-factory/internal/obs"
)

const (
	DefaultMaxSteps     = 250000
	DefaultMaxScript    = 8192
	DefaultMaxCallCount = 32
	DefaultMemoryMB     = 32
)

// Host executes one registered read-only tool for the sandbox.
type Host func(tool string, args map[string]any) (any, error)

// Result is the sandbox return value plus the tool calls it made.
type Result struct {
	Value any              `json:"value"`
	Calls []map[string]any `json:"calls,omitempty"`
	Steps int              `json:"steps"`
}

type evalState struct {
	ctx             context.Context
	allow           map[string]bool
	host            Host
	embedder        TextEmbedder
	calls           []map[string]any
	maxCalls        int
	maxAlloc        int
	allocated       int
	seenLists       map[uintptr]bool
	maxRows         int
	stepsCharged    int
	maxChargedSteps int
	regexes         map[string]compiledRegex
	outOfMemory     bool
	mu              sync.Mutex
}

// Eval runs a CodeMode script against a host. The interpreter exposes no
// filesystem, network, process, or eval APIs.
func Eval(script string, allowed []string, host Host, maxSteps int) (Result, error) {
	return EvalLimits(context.Background(), script, allowed, host, Limits{MaxSteps: maxSteps})
}

// EvalLimits runs a CodeMode script with explicit gas, allocation, and timeout caps.
func EvalLimits(ctx context.Context, script string, allowed []string, host Host, limits Limits) (Result, error) {
	limits = limits.withDefaults()
	script = strings.TrimSpace(script)
	if script == "" {
		return Result{}, fmt.Errorf("code_mode script is required")
	}
	if len(script) > limits.MaxScript {
		return Result{}, fmt.Errorf("code_mode script exceeds %d bytes", limits.MaxScript)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if looksLikeJSONBatch(script) {
		return evalJSONBatch(ctx, script, allowed, host, limits)
	}
	return evalStarlark(ctx, script, allowed, host, limits, nil)
}

// Parse checks that a Starlark script is syntactically valid under the sandbox options.
func Parse(script string) error {
	script = strings.TrimSpace(script)
	if script == "" {
		return fmt.Errorf("starlark script is required")
	}
	opts := syntax.FileOptions{
		Set:             true,
		While:           true,
		TopLevelControl: true,
		GlobalReassign:  true,
		Recursion:       false,
	}
	_, err := opts.Parse("starlark.star", prepareStarlark(script), 0)
	return err
}

// EvalPure runs a Starlark script with caller-supplied globals and no tool host.
// The interpreter exposes no filesystem, network, process, eval, or call APIs.
// Every global the script set is returned, except functions it defined. When the
// script sets result, a helper variable that is too large to copy out is left out.
func EvalPure(ctx context.Context, script string, vars map[string]any, limits Limits) (Result, error) {
	return EvalGlobals(ctx, script, vars, nil, nil, limits)
}

// EvalGlobals is EvalPure for a script that may also use call() to reach the named
// read-only tools of a host. What a tool returns counts against the memory cap.
func EvalGlobals(ctx context.Context, script string, vars map[string]any, tools []string, host Host, limits Limits) (Result, error) {
	limits = limits.withDefaults()
	script = strings.TrimSpace(script)
	if script == "" {
		return Result{}, fmt.Errorf("starlark script is required")
	}
	if len(script) > limits.MaxScript {
		return Result{}, fmt.Errorf("starlark script exceeds %d bytes", limits.MaxScript)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	got, state, globals, err := evalStarlarkGlobals(ctx, script, tools, host, limits, vars)
	if err != nil {
		return Result{}, err
	}
	if _, ok := globals["__result__"]; ok {
		return got, nil
	}
	// One converter for all globals, so many names for one large value cannot
	// multiply past the memory cap.
	conv := newConverter(state.maxAlloc)
	exported := map[string]any{}
	names := globals.Keys()
	if _, ok := globals["result"]; ok {
		names = append([]string{"result"}, names...)
	}
	for _, name := range names {
		item := globals[name]
		if _, done := exported[name]; done || hiddenGlobal(name, item) {
			continue
		}
		value, err := conv.convert(item, 0)
		if _, answered := exported["result"]; answered && errors.Is(err, errValueTooLarge) {
			continue
		}
		if err != nil {
			return Result{}, err
		}
		exported[name] = value
	}
	got.Value = exported
	return got, nil
}

// RunWithVars is Run for a script that also receives caller-supplied globals.
func RunWithVars(ctx context.Context, script string, vars map[string]any, tools []string, host Host, limits Limits) (Result, error) {
	limits = limits.withDefaults()
	script = strings.TrimSpace(script)
	if script == "" {
		return Result{}, fmt.Errorf("starlark script is required")
	}
	if len(script) > limits.MaxScript {
		return Result{}, fmt.Errorf("starlark script exceeds %d bytes", limits.MaxScript)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	return evalStarlark(ctx, script, tools, host, limits, vars)
}

// KnownModules returns the built-in CodeMode module names that can be granted
// or withheld via Limits.GrantedModules.
func KnownModules() []string {
	return []string{"stats", "pattern", "retail", "text"}
}

// IsKnownModule reports whether name is a built-in grantable CodeMode module.
func IsKnownModule(name string) bool {
	switch strings.TrimSpace(name) {
	case "stats", "pattern", "retail", "text":
		return true
	default:
		return false
	}
}

// ResolveGrantedModules chooses the built-in CodeMode modules for a domain.
// An explicit CodeMode.GrantedModules list (including empty []string{}) always
// wins so callers can withhold every module. Otherwise PatternVocab.Tools acts
// as a module grant only when it names at least one built-in module; domains
// whose PatternVocab.Tools lists only forecasting or investigation tools keep
// the default (nil = all built-in modules).
func ResolveGrantedModules(codeModeGranted, vocabTools []string) []string {
	if codeModeGranted != nil {
		return codeModeGranted
	}
	var out []string
	for _, name := range vocabTools {
		if IsKnownModule(name) {
			out = append(out, strings.TrimSpace(name))
		}
	}
	if len(out) > 0 {
		return out
	}
	return nil
}

func looksLikeJSONBatch(script string) bool {
	s := strings.TrimSpace(script)
	return strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")
}

func evalJSONBatch(ctx context.Context, script string, allowed []string, host Host, limits Limits) (Result, error) {
	state := &evalState{maxAlloc: limits.MemoryMB * 1024 * 1024}
	allow := map[string]bool{}
	for _, name := range allowed {
		allow[name] = true
	}
	var callsIn []map[string]any
	if strings.HasPrefix(strings.TrimSpace(script), "[") {
		if err := json.Unmarshal([]byte(script), &callsIn); err != nil {
			return Result{}, fmt.Errorf("code_mode json: %w", err)
		}
	} else {
		var wrap struct {
			Calls []map[string]any `json:"calls"`
		}
		if err := json.Unmarshal([]byte(script), &wrap); err != nil {
			return Result{}, fmt.Errorf("code_mode json: %w", err)
		}
		callsIn = wrap.Calls
	}
	if len(callsIn) > DefaultMaxCallCount {
		return Result{}, fmt.Errorf("code_mode exceeded %d tool calls", DefaultMaxCallCount)
	}
	out := map[string]any{}
	var calls []map[string]any
	for i, item := range callsIn {
		if len(calls) >= DefaultMaxCallCount {
			return Result{}, fmt.Errorf("code_mode exceeded %d tool calls", DefaultMaxCallCount)
		}
		tool := strings.TrimSpace(fmt.Sprint(item["tool"]))
		if tool == "" || tool == "<nil>" {
			return Result{}, fmt.Errorf("code_mode call %d needs a tool", i)
		}
		if !allow[tool] {
			return Result{}, fmt.Errorf("code_mode tool %s is not a registered read-only tool", tool)
		}
		args, _ := item["args"].(map[string]any)
		if args == nil {
			args = map[string]any{}
		}
		if host == nil {
			return Result{}, fmt.Errorf("code_mode host is required")
		}
		if ctx.Err() != nil {
			return Result{}, fmt.Errorf("code_mode timeout: %w", ctx.Err())
		}
		value, err := host(tool, args)
		if err != nil {
			return Result{}, err
		}
		if ctx.Err() != nil {
			return Result{}, fmt.Errorf("code_mode timeout: %w", ctx.Err())
		}
		if err := state.account(value); err != nil {
			return Result{}, err
		}
		id := strings.TrimSpace(fmt.Sprint(item["id"]))
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("call_%d", i)
		}
		out[id] = value
		calls = append(calls, map[string]any{"tool": tool, "args": args, "id": id})
	}
	return Result{Value: out, Calls: calls, Steps: len(callsIn)}, nil
}

func evalStarlark(ctx context.Context, script string, allowed []string, host Host, limits Limits, vars map[string]any) (Result, error) {
	got, _, _, err := evalStarlarkGlobals(ctx, script, allowed, host, limits, vars)
	return got, err
}

func evalStarlarkGlobals(ctx context.Context, script string, allowed []string, host Host, limits Limits, vars map[string]any) (result Result, final *evalState, raw starlark.StringDict, err error) {
	allow := map[string]bool{}
	for _, name := range allowed {
		allow[name] = true
	}
	state := &evalState{
		ctx:             ctx,
		allow:           allow,
		host:            host,
		embedder:        limits.Embedder,
		maxCalls:        DefaultMaxCallCount,
		maxAlloc:        limits.MemoryMB * 1024 * 1024,
		maxRows:         limits.MaxRows,
		maxChargedSteps: limits.MaxSteps,
	}
	defer func() {
		if err != nil {
			state.countLimit(ctx, err)
		}
	}()
	src := prepareStarlark(script)
	if err := guardStarlarkAlloc(src); err != nil {
		state.outOfMemory = true
		return Result{}, nil, nil, fmt.Errorf("code_mode: %w", err)
	}
	thread := &starlark.Thread{
		Name: "code_mode",
		Print: func(*starlark.Thread, string) {
			// Zero ambient I/O: print is a no-op.
		},
		Load: func(*starlark.Thread, string) (starlark.StringDict, error) {
			return nil, fmt.Errorf("code_mode refuses load: sandbox has zero network and filesystem access")
		},
	}
	thread.SetMaxExecutionSteps(uint64(limits.MaxSteps))
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			thread.Cancel("code_mode timeout")
		case <-done:
		}
	}()

	predeclared := starlark.StringDict{
		"range": starlark.NewBuiltin("range", boundedRange(DefaultMaxRange)),
	}
	allModules := map[string]starlark.Value{
		"stats":   statsModule(state),
		"pattern": patternModule(state),
		"retail":  retailModule(state),
		"text":    textModule(state),
	}
	if limits.GrantedModules == nil {
		for name, mod := range allModules {
			predeclared[name] = mod
		}
	} else {
		for _, rawName := range limits.GrantedModules {
			name := strings.TrimSpace(rawName)
			mod, ok := allModules[name]
			if !ok {
				return Result{}, nil, nil, fmt.Errorf("code_mode: unknown granted module %q", rawName)
			}
			predeclared[name] = mod
		}
	}
	predeclared["sum"] = starlark.NewBuiltin("sum", state.statSum)
	for name, module := range pureModules(state) {
		predeclared[name] = module
	}
	predeclared[codemodeMulName] = starlark.NewBuiltin(codemodeMulName, state.builtinMul)
	predeclared[codemodeAddName] = starlark.NewBuiltin(codemodeAddName, state.builtinAdd)
	predeclared[codemodeAppendName] = starlark.NewBuiltin(codemodeAppendName, state.builtinAppend)
	predeclared[codemodeExtendName] = starlark.NewBuiltin(codemodeExtendName, state.builtinExtend)
	predeclared[codemodeIAddName] = starlark.NewBuiltin(codemodeIAddName, state.builtinIAdd)
	predeclared[codemodeModName] = starlark.NewBuiltin(codemodeModName, state.builtinMod)
	predeclared[codemodeMethodName] = starlark.NewBuiltin(codemodeMethodName, state.builtinMethod)
	predeclared[codemodeGetattrName] = starlark.NewBuiltin(codemodeGetattrName, state.builtinGetattr)
	predeclared[codemodeStrName] = starlark.NewBuiltin(codemodeStrName, state.builtinStr)
	predeclared[codemodeReprName] = starlark.NewBuiltin(codemodeReprName, state.builtinRepr)
	predeclared[codemodeListName] = starlark.NewBuiltin(codemodeListName, state.builtinList)
	predeclared[codemodeTupleName] = starlark.NewBuiltin(codemodeTupleName, state.builtinTuple)
	predeclared[codemodeSortedName] = starlark.NewBuiltin(codemodeSortedName, state.builtinSorted)
	predeclared[codemodeInvokeName] = starlark.NewBuiltin(codemodeInvokeName, state.builtinInvoke)
	predeclared[codemodeSliceName] = starlark.NewBuiltin(codemodeSliceName, state.builtinSlice)
	predeclared[codemodeSetName] = starlark.NewBuiltin(codemodeSetName, state.builtinSet)
	predeclared[codemodeStoredName] = starlark.NewBuiltin(codemodeStoredName, state.builtinStored)
	predeclared[codemodeIndexName] = starlark.NewBuiltin(codemodeIndexName, state.builtinIndexUpdate)
	predeclared["getattr"] = starlark.NewBuiltin("getattr", state.builtinGetattr)
	predeclared["str"] = starlark.NewBuiltin("str", state.builtinStr)
	predeclared["repr"] = starlark.NewBuiltin("repr", state.builtinRepr)
	predeclared["list"] = starlark.NewBuiltin("list", state.builtinList)
	predeclared["tuple"] = starlark.NewBuiltin("tuple", state.builtinTuple)
	predeclared["sorted"] = starlark.NewBuiltin("sorted", state.builtinSorted)
	if host != nil && len(allowed) > 0 {
		predeclared["call"] = starlark.NewBuiltin("call", state.builtinCall)
	}
	for name, value := range vars {
		converted, err := toStarlark(value)
		if err != nil {
			return Result{}, nil, nil, fmt.Errorf("starlark global %s: %w", name, err)
		}
		predeclared[name] = converted
		if err := state.account(value); err != nil {
			return Result{}, nil, nil, err
		}
	}
	opts := starlarkFileOptions()
	globals, err := execGuardedStarlark(opts, thread, src, predeclared)
	if err != nil {
		if ctx.Err() != nil {
			return Result{}, nil, nil, fmt.Errorf("code_mode timeout: %w", ctx.Err())
		}
		if strings.Contains(err.Error(), "too many steps") || strings.Contains(err.Error(), "code_mode timeout") {
			return Result{}, nil, nil, fmt.Errorf("code_mode exceeded %d steps", limits.MaxSteps)
		}
		return Result{}, nil, nil, fmt.Errorf("code_mode: %w", err)
	}
	value, err := state.starlarkResult(globals)
	if err != nil {
		return Result{}, nil, nil, err
	}
	if err := state.account(value); err != nil {
		return Result{}, nil, nil, err
	}
	return Result{Value: value, Calls: state.calls, Steps: int(thread.ExecutionSteps())}, state, globals, nil
}

func prepareStarlark(script string) string {
	lines := strings.Split(script, "\n")
	rewritten := make([]string, 0, len(lines)+3)
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "let ") {
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			trim = strings.TrimSpace(strings.TrimPrefix(trim, "let "))
			line = indent + trim
		}
		rewritten = append(rewritten, line)
	}
	src := strings.Join(rewritten, "\n")
	if !hasScriptReturn(src) {
		return src
	}
	var b strings.Builder
	b.WriteString("def __codemode():\n")
	for _, line := range rewritten {
		if strings.TrimSpace(line) == "" {
			b.WriteByte('\n')
			continue
		}
		b.WriteString("    ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteString("__result__ = __codemode()\n")
	return b.String()
}

// hasScriptReturn reports whether a return belongs to the script itself. A
// return inside a helper function does not count, while one inside a top-level
// if or for block does.
func hasScriptReturn(src string) bool {
	file, err := starlarkFileOptions().Parse("code_mode.star", src, 0)
	if err != nil {
		// The same error is reported when the script runs.
		return false
	}
	found := false
	syntax.Walk(file, func(n syntax.Node) bool {
		switch n.(type) {
		case *syntax.DefStmt:
			return false
		case *syntax.ReturnStmt:
			found = true
		}
		return !found
	})
	return found
}

// hiddenGlobal skips private names and helper functions, which are not results.
func hiddenGlobal(name string, value starlark.Value) bool {
	_, isFunc := value.(*starlark.Function)
	return isFunc || strings.HasPrefix(name, "_")
}

func (s *evalState) starlarkResult(globals starlark.StringDict) (any, error) {
	for _, name := range []string{"__result__", "result"} {
		if v, ok := globals[name]; ok {
			return s.fromStarlark(v)
		}
	}
	conv := newConverter(s.maxAlloc)
	out := map[string]any{}
	for name, item := range globals {
		if hiddenGlobal(name, item) {
			continue
		}
		value, err := conv.convert(item, 0)
		if err != nil {
			return nil, err
		}
		out[name] = value
	}
	if len(out) == 1 {
		for _, v := range out {
			return v, nil
		}
	}
	return out, nil
}

func (s *evalState) builtinCall(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var tool string
	var rawArgs starlark.Value = starlark.None
	if err := starlark.UnpackArgs("call", args, kwargs, "tool", &tool, "args?", &rawArgs); err != nil {
		return nil, err
	}
	tool = strings.TrimSpace(tool)
	if tool == "" {
		return nil, fmt.Errorf("code_mode call needs a tool name")
	}
	if !s.allow[tool] {
		return nil, fmt.Errorf("code_mode tool %s is not a registered read-only tool", tool)
	}
	parsed := map[string]any{}
	if rawArgs != nil && rawArgs != starlark.None {
		converted, err := s.fromStarlark(rawArgs)
		if err != nil {
			return nil, err
		}
		m, ok := converted.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("code_mode call args must be an object")
		}
		parsed = m
	}
	s.mu.Lock()
	if len(s.calls) >= s.maxCalls {
		s.mu.Unlock()
		return nil, fmt.Errorf("code_mode exceeded %d tool calls", s.maxCalls)
	}
	s.mu.Unlock()
	if s.host == nil {
		return nil, fmt.Errorf("code_mode host is required")
	}
	value, err := s.host(tool, parsed)
	if err != nil {
		return nil, err
	}
	if err := s.account(value); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.calls = append(s.calls, map[string]any{"tool": tool, "args": parsed})
	s.mu.Unlock()
	return toStarlark(value)
}

// countLimit records which sandbox limit ended a script, if one did.
func (s *evalState) countLimit(ctx context.Context, err error) {
	s.mu.Lock()
	outOfMemory := s.outOfMemory
	s.mu.Unlock()
	switch {
	case outOfMemory:
		obs.IncSandboxLimit(obs.SandboxStarlark, obs.SandboxMemory)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		obs.IncSandboxLimit(obs.SandboxStarlark, obs.SandboxTimeout)
	case strings.HasSuffix(err.Error(), fmt.Sprintf("exceeded %d steps", s.maxChargedSteps)), strings.Contains(err.Error(), "exceeded analytics step budget"):
		obs.IncSandboxLimit(obs.SandboxStarlark, obs.SandboxSteps)
	}
}

func (s *evalState) account(value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		raw = []byte(fmt.Sprint(value))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allocated += len(raw)
	if s.maxAlloc > 0 && s.allocated > s.maxAlloc {
		s.outOfMemory = true
		return fmt.Errorf("code_mode exceeded %d MB allocation cap", s.maxAlloc/(1024*1024))
	}
	return nil
}

func toStarlark(v any) (starlark.Value, error) {
	switch t := v.(type) {
	case nil:
		return starlark.None, nil
	case starlark.Value:
		return t, nil
	case bool:
		return starlark.Bool(t), nil
	case string:
		return starlark.String(t), nil
	case int:
		return starlark.MakeInt(t), nil
	case int64:
		return starlark.MakeInt64(t), nil
	case float64:
		return starlark.Float(t), nil
	case float32:
		return starlark.Float(t), nil
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return starlark.MakeInt64(i), nil
		}
		f, err := t.Float64()
		if err != nil {
			return starlark.String(t.String()), nil
		}
		return starlark.Float(f), nil
	case []any:
		list := make([]starlark.Value, 0, len(t))
		for _, item := range t {
			sv, err := toStarlark(item)
			if err != nil {
				return nil, err
			}
			list = append(list, sv)
		}
		return starlark.NewList(list), nil
	case map[string]any:
		dict := starlark.NewDict(len(t))
		for key, item := range t {
			sv, err := toStarlark(item)
			if err != nil {
				return nil, err
			}
			if err := dict.SetKey(starlark.String(key), sv); err != nil {
				return nil, err
			}
		}
		return dict, nil
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return starlark.String(fmt.Sprint(v)), nil
		}
		var decoded any
		if err := json.Unmarshal(raw, &decoded); err != nil {
			return starlark.String(string(raw)), nil
		}
		return toStarlark(decoded)
	}
}
