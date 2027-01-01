package codemode

import (
	"fmt"
	"unsafe"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

const (
	codemodeMulName    = "__codemode_mul"
	codemodeAddName    = "__codemode_add"
	codemodeAppendName = "__codemode_append"
	codemodeExtendName = "__codemode_extend"
	codemodeIAddName   = "__codemode_iadd"
	codemodeModName    = "__codemode_mod"
	codemodeMethodName = "__codemode_method"
)

var guardedStringMethods = map[string]bool{
	"capitalize": true, "format": true, "join": true, "lower": true, "replace": true,
	"title": true, "upper": true, "removeprefix": true, "removesuffix": true,
}

func execGuardedStarlark(opts *syntax.FileOptions, thread *starlark.Thread, src string, predeclared starlark.StringDict) (starlark.StringDict, error) {
	file, err := opts.Parse("code_mode.star", src, 0)
	if err != nil {
		return nil, err
	}
	rewriteAllocOps(file)
	prog, err := starlark.FileProgram(file, predeclared.Has)
	if err != nil {
		return nil, err
	}
	globals, err := prog.Init(thread, predeclared)
	if globals != nil {
		globals.Freeze()
	}
	return globals, err
}

func rewriteAllocOps(file *syntax.File) {
	if file == nil {
		return
	}
	for i, stmt := range file.Stmts {
		file.Stmts[i] = rewriteStmt(stmt)
	}
}

func rewriteStmt(stmt syntax.Stmt) syntax.Stmt {
	switch s := stmt.(type) {
	case *syntax.AssignStmt:
		s.LHS = rewriteExpr(s.LHS)
		s.RHS = rewriteExpr(s.RHS)
		if s.Op == syntax.STAR_EQ {
			s.RHS = callBuiltin(codemodeMulName, s.LHS, s.RHS, s.OpPos)
			s.Op = syntax.EQ
		}
		if s.Op == syntax.PLUS_EQ {
			s.RHS = callBuiltin(codemodeIAddName, s.LHS, s.RHS, s.OpPos)
			s.Op = syntax.EQ
		}
	case *syntax.ExprStmt:
		s.X = rewriteExpr(s.X)
	case *syntax.DefStmt:
		for i, param := range s.Params {
			s.Params[i] = rewriteExpr(param)
		}
		for i, body := range s.Body {
			s.Body[i] = rewriteStmt(body)
		}
	case *syntax.ForStmt:
		s.Vars = rewriteExpr(s.Vars)
		s.X = rewriteExpr(s.X)
		for i, body := range s.Body {
			s.Body[i] = rewriteStmt(body)
		}
	case *syntax.WhileStmt:
		s.Cond = rewriteExpr(s.Cond)
		for i, body := range s.Body {
			s.Body[i] = rewriteStmt(body)
		}
	case *syntax.IfStmt:
		s.Cond = rewriteExpr(s.Cond)
		for i, body := range s.True {
			s.True[i] = rewriteStmt(body)
		}
		for i, body := range s.False {
			s.False[i] = rewriteStmt(body)
		}
	case *syntax.ReturnStmt:
		if s.Result != nil {
			s.Result = rewriteExpr(s.Result)
		}
	}
	return stmt
}

func rewriteExpr(expr syntax.Expr) syntax.Expr {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *syntax.BinaryExpr:
		e.X = rewriteExpr(e.X)
		e.Y = rewriteExpr(e.Y)
		if e.Op == syntax.STAR {
			return callBuiltin(codemodeMulName, e.X, e.Y, e.OpPos)
		}
		if e.Op == syntax.PLUS {
			return callBuiltin(codemodeAddName, e.X, e.Y, e.OpPos)
		}
		if e.Op == syntax.PERCENT {
			return callBuiltin(codemodeModName, e.X, e.Y, e.OpPos)
		}
		return e
	case *syntax.CallExpr:
		e.Fn = rewriteExpr(e.Fn)
		for i, arg := range e.Args {
			e.Args[i] = rewriteExpr(arg)
		}
		if dot, ok := e.Fn.(*syntax.DotExpr); ok && dot.Name != nil {
			switch dot.Name.Name {
			case "append":
				return callBuiltinArgs(codemodeAppendName, append([]syntax.Expr{dot.X}, e.Args...), e.Lparen)
			case "extend":
				return callBuiltinArgs(codemodeExtendName, append([]syntax.Expr{dot.X}, e.Args...), e.Lparen)
			}
			if guardedStringMethods[dot.Name.Name] {
				args := []syntax.Expr{dot.X, &syntax.Literal{Token: syntax.STRING, Raw: `"` + dot.Name.Name + `"`, Value: dot.Name.Name}}
				args = append(args, e.Args...)
				return callBuiltinArgs(codemodeMethodName, args, e.Lparen)
			}
		}
		return e
	case *syntax.ParenExpr:
		e.X = rewriteExpr(e.X)
	case *syntax.UnaryExpr:
		if e.X != nil {
			e.X = rewriteExpr(e.X)
		}
	case *syntax.DotExpr:
		e.X = rewriteExpr(e.X)
	case *syntax.IndexExpr:
		e.X = rewriteExpr(e.X)
		e.Y = rewriteExpr(e.Y)
	case *syntax.SliceExpr:
		e.X = rewriteExpr(e.X)
		e.Lo = rewriteExpr(e.Lo)
		e.Hi = rewriteExpr(e.Hi)
		e.Step = rewriteExpr(e.Step)
	case *syntax.ListExpr:
		for i, item := range e.List {
			e.List[i] = rewriteExpr(item)
		}
	case *syntax.TupleExpr:
		for i, item := range e.List {
			e.List[i] = rewriteExpr(item)
		}
	case *syntax.DictExpr:
		for i, item := range e.List {
			e.List[i] = rewriteExpr(item)
		}
	case *syntax.DictEntry:
		e.Key = rewriteExpr(e.Key)
		e.Value = rewriteExpr(e.Value)
	case *syntax.CondExpr:
		e.Cond = rewriteExpr(e.Cond)
		e.True = rewriteExpr(e.True)
		e.False = rewriteExpr(e.False)
	case *syntax.Comprehension:
		e.Body = rewriteExpr(e.Body)
		for _, clause := range e.Clauses {
			switch c := clause.(type) {
			case *syntax.ForClause:
				c.Vars = rewriteExpr(c.Vars)
				c.X = rewriteExpr(c.X)
			case *syntax.IfClause:
				c.Cond = rewriteExpr(c.Cond)
			}
		}
	case *syntax.LambdaExpr:
		for i, param := range e.Params {
			e.Params[i] = rewriteExpr(param)
		}
		e.Body = rewriteExpr(e.Body)
	}
	return expr
}

func callBuiltin(name string, x, y syntax.Expr, pos syntax.Position) syntax.Expr {
	return callBuiltinArgs(name, []syntax.Expr{x, y}, pos)
}

func callBuiltinArgs(name string, args []syntax.Expr, pos syntax.Position) syntax.Expr {
	return &syntax.CallExpr{
		Fn:     &syntax.Ident{NamePos: pos, Name: name},
		Lparen: pos,
		Args:   args,
		Rparen: pos,
	}
}

func (s *evalState) builtinMul(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x, y starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeMulName, args, kwargs, 2, &x, &y); err != nil {
		return nil, err
	}
	if err := s.reserveRepeat(x, y); err != nil {
		return nil, err
	}
	if err := s.reserveRepeat(y, x); err != nil {
		return nil, err
	}
	out, err := starlark.Binary(syntax.STAR, x, y)
	if err != nil {
		return nil, err
	}
	if growsMemory(out) {
		if err := s.charge(starlarkBytes(out)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *evalState) builtinAdd(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x, y starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeAddName, args, kwargs, 2, &x, &y); err != nil {
		return nil, err
	}
	if err := s.reserveAdd(x, y); err != nil {
		return nil, err
	}
	out, err := starlark.Binary(syntax.PLUS, x, y)
	if err != nil {
		return nil, err
	}
	if growsMemory(out) {
		growth := starlarkBytes(out) - starlarkBytes(x)
		if growth < 16 {
			growth = 16
		}
		if err := s.charge(growth); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *evalState) builtinIAdd(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x, y starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeIAddName, args, kwargs, 2, &x, &y); err != nil {
		return nil, err
	}
	if list, ok := x.(*starlark.List); ok {
		if err := s.charge(16 * max(1, iterableLen(y))); err != nil {
			return nil, err
		}
		method, err := list.Attr("extend")
		if err != nil {
			return nil, err
		}
		if _, err := starlark.Call(thread, method, starlark.Tuple{y}, nil); err != nil {
			return nil, err
		}
		return list, nil
	}
	return s.builtinAdd(thread, nil, args, kwargs)
}

func (s *evalState) builtinMod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x, y starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeModName, args, kwargs, 2, &x, &y); err != nil {
		return nil, err
	}
	if str, ok := x.(starlark.String); ok {
		if err := s.reserve(len(str) + starlarkBytes(y) + 64); err != nil {
			return nil, err
		}
	}
	out, err := starlark.Binary(syntax.PERCENT, x, y)
	if err != nil {
		return nil, err
	}
	if growsMemory(out) {
		if err := s.charge(starlarkBytes(out)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *evalState) builtinMethod(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("code_mode method needs a receiver and a name")
	}
	name, ok := starlark.AsString(args[1])
	if !ok {
		return nil, fmt.Errorf("code_mode method name must be a string")
	}
	if err := s.reserve(methodGrowth(args[0], name, args[2:])); err != nil {
		return nil, err
	}
	receiver, ok := args[0].(starlark.HasAttrs)
	if !ok {
		return nil, fmt.Errorf("code_mode method receiver has no attributes")
	}
	method, err := receiver.Attr(name)
	if err != nil {
		return nil, err
	}
	out, err := starlark.Call(thread, method, args[2:], kwargs)
	if err != nil {
		return nil, err
	}
	if growsMemory(out) {
		if err := s.charge(starlarkBytes(out)); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func methodGrowth(recv starlark.Value, name string, args starlark.Tuple) int {
	base := starlarkBytes(recv)
	switch name {
	case "replace":
		if len(args) >= 2 {
			old, new := starlarkBytes(args[0]), starlarkBytes(args[1])
			if old == 0 {
				return base + new
			}
			if new > old {
				return base / old * new
			}
		}
		return base
	case "join":
		return base + starlarkBytes(args)
	default:
		return base
	}
}

func iterableLen(v starlark.Value) int {
	switch t := v.(type) {
	case *starlark.List:
		return t.Len()
	case starlark.Tuple:
		return t.Len()
	default:
		return 1
	}
}

func (s *evalState) builtinAppend(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("code_mode append needs a list and a value")
	}
	list, ok := args[0].(*starlark.List)
	if !ok {
		return nil, fmt.Errorf("code_mode append needs a list")
	}
	if err := s.charge(16); err != nil {
		return nil, err
	}
	method, err := list.Attr("append")
	if err != nil {
		return nil, err
	}
	return starlark.Call(thread, method, args[1:], kwargs)
}

func (s *evalState) builtinExtend(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("code_mode extend needs a list and an iterable")
	}
	list, ok := args[0].(*starlark.List)
	if !ok {
		return nil, fmt.Errorf("code_mode extend needs a list")
	}
	if err := s.charge(16 * max(1, iterableLen(args[1]))); err != nil {
		return nil, err
	}
	method, err := list.Attr("extend")
	if err != nil {
		return nil, err
	}
	return starlark.Call(thread, method, args[1:], kwargs)
}

func (s *evalState) reserveRepeat(seq, count starlark.Value) error {
	n, err := starlark.AsInt32(count)
	if err != nil || n <= 1 {
		return nil
	}
	bytes := starlarkBytes(seq)
	if n > 0 && bytes > 0 && bytes > (int(^uint(0)>>1)/n) {
		return s.reserve(-1)
	}
	return s.reserve(bytes * n)
}

func starlarkBytes(v starlark.Value) int {
	return starlarkBytesSeen(v, map[uintptr]bool{}, 0)
}

func starlarkBytesSeen(v starlark.Value, seen map[uintptr]bool, depth int) int {
	if v == nil || depth > 32 {
		return 16
	}
	switch t := v.(type) {
	case starlark.String:
		return len(t)
	case starlark.Bytes:
		return len(t)
	case *starlark.List:
		ptr := listPointer(t)
		if seen[ptr] {
			return 16
		}
		seen[ptr] = true
		n := 16
		for i := 0; i < t.Len(); i++ {
			n += starlarkBytesSeen(t.Index(i), seen, depth+1)
			if n > 1<<30 {
				return n
			}
		}
		return n
	case starlark.Tuple:
		n := 16
		for i := 0; i < t.Len(); i++ {
			n += starlarkBytesSeen(t.Index(i), seen, depth+1)
			if n > 1<<30 {
				return n
			}
		}
		return n
	case *starlark.Dict:
		ptr := dictPointer(t)
		if seen[ptr] {
			return 16
		}
		seen[ptr] = true
		n := 16
		for _, item := range t.Items() {
			n += starlarkBytesSeen(item[0], seen, depth+1) + starlarkBytesSeen(item[1], seen, depth+1)
			if n > 1<<30 {
				return n
			}
		}
		return n
	default:
		return 16
	}
}

func listPointer(v *starlark.List) uintptr {
	return uintptr(unsafe.Pointer(v))
}

func dictPointer(v *starlark.Dict) uintptr {
	return uintptr(unsafe.Pointer(v))
}

func (s *evalState) reserveAdd(x, y starlark.Value) error {
	switch x.(type) {
	case starlark.String, starlark.Bytes, *starlark.List, starlark.Tuple:
		growth := starlarkBytes(y)
		if growth < 16 {
			growth = 16
		}
		return s.reserve(growth)
	}
	return nil
}

func (s *evalState) reserve(n int) error {
	if n < 0 {
		return fmt.Errorf("code_mode exceeded %d MB allocation cap", s.maxAlloc/(1024*1024))
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.maxAlloc > 0 && s.allocated+n > s.maxAlloc {
		return fmt.Errorf("code_mode exceeded %d MB allocation cap", s.maxAlloc/(1024*1024))
	}
	return nil
}

func (s *evalState) accountStarlark(value starlark.Value) error {
	return s.charge(starlarkBytes(value))
}

func (s *evalState) charge(n int) error {
	if n < 0 {
		n = 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.allocated += n
	if s.maxAlloc > 0 && s.allocated > s.maxAlloc {
		return fmt.Errorf("code_mode exceeded %d MB allocation cap", s.maxAlloc/(1024*1024))
	}
	return nil
}

func growsMemory(v starlark.Value) bool {
	switch v.(type) {
	case starlark.String, starlark.Bytes, *starlark.List, starlark.Tuple:
		return true
	default:
		return false
	}
}
