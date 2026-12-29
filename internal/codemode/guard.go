package codemode

import (
	"fmt"
	"math"
	"math/big"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

const (
	// DefaultMaxRepeat rejects sequence/string repetition counts that can
	// allocate far more than the CodeMode memory cap in a few bytecode steps.
	DefaultMaxRepeat = 1_000_000
	// DefaultMaxRange keeps ordinary analytics loops working while rejecting
	// range(1e9) before the interpreter materializes a huge sequence.
	DefaultMaxRange = 100_000_000
	rowByteCharge   = 64
)

func starlarkFileOptions() *syntax.FileOptions {
	return &syntax.FileOptions{
		Set:             true,
		While:           true,
		TopLevelControl: true,
		GlobalReassign:  true,
		Recursion:       false,
	}
}

func guardStarlarkAlloc(src string) error {
	file, err := starlarkFileOptions().Parse("code_mode.star", src, 0)
	if err != nil {
		// Leave syntax errors to ExecFileOptions so callers keep the same parse diagnostics.
		return nil
	}
	var guardErr error
	syntax.Walk(file, func(n syntax.Node) bool {
		if guardErr != nil || n == nil {
			return false
		}
		switch node := n.(type) {
		case *syntax.BinaryExpr:
			if node.Op != syntax.STAR {
				return true
			}
			if count, ok := repeatCount(node); ok && count > int64(DefaultMaxRepeat) {
				guardErr = fmt.Errorf("code_mode refuses repeat count %d above %d", count, DefaultMaxRepeat)
				return false
			}
		case *syntax.CallExpr:
			ident, ok := node.Fn.(*syntax.Ident)
			if !ok || ident.Name != "range" {
				return true
			}
			if n, ok := rangeBound(node); ok && n > int64(DefaultMaxRange) {
				guardErr = fmt.Errorf("code_mode refuses range bound %d above %d", n, DefaultMaxRange)
				return false
			}
		}
		return true
	})
	return guardErr
}

func repeatCount(node *syntax.BinaryExpr) (int64, bool) {
	if n, ok := constInt(node.Y); ok {
		return abs64(n), true
	}
	if n, ok := constInt(node.X); ok {
		return abs64(n), true
	}
	return 0, false
}

func rangeBound(call *syntax.CallExpr) (int64, bool) {
	var max int64
	found := false
	for _, arg := range call.Args {
		expr := arg
		if bin, ok := arg.(*syntax.BinaryExpr); ok && bin.Op == syntax.EQ {
			expr = bin.Y
		}
		n, ok := constInt(expr)
		if !ok {
			continue
		}
		n = abs64(n)
		if !found || n > max {
			max = n
			found = true
		}
	}
	return max, found
}

func constInt(expr syntax.Expr) (int64, bool) {
	switch e := expr.(type) {
	case *syntax.Literal:
		if e.Token != syntax.INT {
			return 0, false
		}
		switch v := e.Value.(type) {
		case int64:
			return v, true
		case *big.Int:
			if !v.IsInt64() {
				if v.Sign() > 0 {
					return math.MaxInt64, true
				}
				return math.MinInt64, true
			}
			return v.Int64(), true
		default:
			return 0, false
		}
	case *syntax.ParenExpr:
		return constInt(e.X)
	case *syntax.UnaryExpr:
		n, ok := constInt(e.X)
		if !ok {
			return 0, false
		}
		switch e.Op {
		case syntax.MINUS:
			if n == math.MinInt64 {
				return 0, false
			}
			return -n, true
		case syntax.PLUS:
			return n, true
		default:
			return 0, false
		}
	case *syntax.BinaryExpr:
		x, ok := constInt(e.X)
		if !ok {
			return 0, false
		}
		y, ok := constInt(e.Y)
		if !ok {
			return 0, false
		}
		switch e.Op {
		case syntax.PLUS:
			return x + y, true
		case syntax.MINUS:
			return x - y, true
		case syntax.STAR:
			return x * y, true
		default:
			return 0, false
		}
	default:
		return 0, false
	}
}

func abs64(n int64) int64 {
	if n < 0 {
		if n == math.MinInt64 {
			return math.MaxInt64
		}
		return -n
	}
	return n
}

func boundedRange(maxRange int64) func(*starlark.Thread, *starlark.Builtin, starlark.Tuple, []starlark.Tuple) (starlark.Value, error) {
	return func(thread *starlark.Thread, b *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
		var start, stop, step starlark.Int
		step = starlark.MakeInt(1)
		if err := starlark.UnpackPositionalArgs("range", args, kwargs, 1, &start, &stop, &step); err != nil {
			return nil, err
		}
		startN, startOK := start.Int64()
		stopN, stopOK := stop.Int64()
		stepN, stepOK := step.Int64()
		if !startOK || !stopOK || !stepOK {
			return nil, fmt.Errorf("code_mode range bounds must fit in 64-bit integers")
		}
		if len(args) == 1 {
			startN, stopN = 0, startN
		}
		if stepN == 0 {
			return nil, fmt.Errorf("range step argument must not be zero")
		}
		n := rangeLen(startN, stopN, stepN)
		if n > maxRange {
			return nil, fmt.Errorf("code_mode refuses range length %d above %d", n, maxRange)
		}
		fn := starlark.Universe["range"]
		return starlark.Call(thread, fn, args, kwargs)
	}
}

func rangeLen(start, stop, step int64) int64 {
	switch {
	case step > 0:
		if stop > start {
			return (stop-1-start)/step + 1
		}
	case step < 0:
		if start > stop {
			return (start-1-stop)/(-step) + 1
		}
	}
	return 0
}
