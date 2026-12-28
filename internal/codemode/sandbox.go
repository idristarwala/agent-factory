package codemode

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Limits cap one sandboxed CodeMode run.
type Limits struct {
	Timeout    time.Duration
	CPUSeconds int
	MemoryMB   int
	MaxSteps   int
	MaxScript  int
}

func (l Limits) withDefaults() Limits {
	if l.Timeout <= 0 {
		l.Timeout = 2 * time.Second
	}
	if l.CPUSeconds <= 0 {
		l.CPUSeconds = 1
	}
	if l.MemoryMB <= 0 {
		l.MemoryMB = 2048
	}
	if l.MaxSteps <= 0 {
		l.MaxSteps = DefaultMaxSteps
	}
	if l.MaxScript <= 0 {
		l.MaxScript = DefaultMaxScript
	}
	return l
}

type childRequest struct {
	Script     string   `json:"script"`
	Tools      []string `json:"tools"`
	MaxSteps   int      `json:"max_steps"`
	CPUSeconds int      `json:"cpu_seconds"`
	MemoryMB   int      `json:"memory_mb"`
	Spin       bool     `json:"spin,omitempty"`
}

type childMessage struct {
	Op      string           `json:"op"`
	ID      string           `json:"id,omitempty"`
	Tool    string           `json:"tool,omitempty"`
	Args    map[string]any   `json:"args,omitempty"`
	Value   any              `json:"value,omitempty"`
	Calls   []map[string]any `json:"calls,omitempty"`
	Message string           `json:"message,omitempty"`
	Steps   int              `json:"steps,omitempty"`
}

type hostReply struct {
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// Run executes the script in an isolated subprocess when possible.
func Run(ctx context.Context, script string, tools []string, host Host, limits Limits) (Result, error) {
	limits = limits.withDefaults()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, limits.Timeout)
	defer cancel()
	if os.Getenv("AGENT_FACTORY_CODEMODE_INPROCESS") == "1" {
		return Eval(script, tools, host, limits.MaxSteps)
	}
	result, err := runSubprocess(ctx, script, tools, host, limits)
	if err != nil && shouldFallbackInProcess(err) {
		return Eval(script, tools, host, limits.MaxSteps)
	}
	return result, err
}

func shouldFallbackInProcess(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	return strings.Contains(text, "executable file not found") || strings.Contains(text, "no such file")
}

func runSubprocess(ctx context.Context, script string, tools []string, host Host, limits Limits) (Result, error) {
	exe, err := os.Executable()
	if err != nil {
		return Result{}, err
	}
	cmd := exec.CommandContext(ctx, exe, "__codemode")
	cmd.Env = []string{
		"AGENT_FACTORY_CODEMODE_CHILD=1",
		"PATH=/usr/bin:/bin",
	}
	cmd.Dir = os.TempDir()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return Result{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	applyProcAttr(cmd)
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	enc := json.NewEncoder(stdin)
	if err := enc.Encode(childRequest{
		Script: script, Tools: tools, MaxSteps: limits.MaxSteps,
		CPUSeconds: limits.CPUSeconds, MemoryMB: limits.MemoryMB,
		Spin: os.Getenv("AGENT_FACTORY_CODEMODE_SPIN") == "1",
	}); err != nil {
		return Result{}, err
	}
	reader := bufio.NewReader(stdout)
	for {
		if err := ctx.Err(); err != nil {
			_ = cmd.Process.Kill()
			return Result{}, fmt.Errorf("code_mode timeout: %w", err)
		}
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if ctx.Err() != nil {
				return Result{}, fmt.Errorf("code_mode timeout: %w", ctx.Err())
			}
			if stderrBuf.Len() > 0 {
				return Result{}, fmt.Errorf("code_mode sandbox exited: %w: %s", err, strings.TrimSpace(stderrBuf.String()))
			}
			return Result{}, fmt.Errorf("code_mode sandbox exited: %w", err)
		}
		var msg childMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			return Result{}, fmt.Errorf("code_mode sandbox protocol: %w", err)
		}
		switch msg.Op {
		case "call":
			reply := hostReply{OK: true}
			if host == nil {
				reply = hostReply{OK: false, Error: "code_mode host is required"}
			} else {
				value, callErr := host(msg.Tool, msg.Args)
				if callErr != nil {
					reply = hostReply{OK: false, Error: callErr.Error()}
				} else {
					reply.Result = value
				}
			}
			if err := enc.Encode(reply); err != nil {
				return Result{}, err
			}
		case "done":
			_ = stdin.Close()
			return Result{Value: msg.Value, Calls: msg.Calls, Steps: msg.Steps}, nil
		case "error":
			_ = stdin.Close()
			return Result{}, fmt.Errorf("%s", msg.Message)
		default:
			return Result{}, fmt.Errorf("code_mode unknown sandbox op %q", msg.Op)
		}
	}
}

// ChildMain is the isolated sandbox entrypoint.
func ChildMain() int {
	applyChildLimits(1, 2048)
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	var req childRequest
	if err := dec.Decode(&req); err != nil {
		_ = enc.Encode(childMessage{Op: "error", Message: err.Error()})
		return 1
	}
	applyChildLimits(req.CPUSeconds, req.MemoryMB)
	if req.Spin {
		for {
			time.Sleep(10 * time.Millisecond)
		}
	}
	host := func(tool string, args map[string]any) (any, error) {
		if err := enc.Encode(childMessage{Op: "call", Tool: tool, Args: args}); err != nil {
			return nil, err
		}
		var reply hostReply
		if err := dec.Decode(&reply); err != nil {
			return nil, err
		}
		if !reply.OK {
			return nil, fmt.Errorf("%s", reply.Error)
		}
		return reply.Result, nil
	}
	result, err := Eval(req.Script, req.Tools, host, req.MaxSteps)
	if err != nil {
		_ = enc.Encode(childMessage{Op: "error", Message: err.Error()})
		return 1
	}
	_ = enc.Encode(childMessage{Op: "done", Value: result.Value, Calls: result.Calls, Steps: result.Steps})
	return 0
}

// MaybeChild reports whether this process was started as the sandbox child.
func MaybeChild(args []string) bool {
	if os.Getenv("AGENT_FACTORY_CODEMODE_CHILD") == "1" {
		return true
	}
	return len(args) > 0 && args[0] == "__codemode"
}
