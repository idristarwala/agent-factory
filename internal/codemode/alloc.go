package codemode

import (
	"fmt"
	"strings"
	"unsafe"

	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

const (
	codemodeMulName     = "__codemode_mul"
	codemodeAddName     = "__codemode_add"
	codemodeAppendName  = "__codemode_append"
	codemodeExtendName  = "__codemode_extend"
	codemodeIAddName    = "__codemode_iadd"
	codemodeModName     = "__codemode_mod"
	codemodeMethodName  = "__codemode_method"
	codemodeGetattrName = "__codemode_getattr"
	codemodeStrName     = "__codemode_str"
	codemodeReprName    = "__codemode_repr"
	codemodeListName    = "__codemode_list"
	codemodeTupleName   = "__codemode_tuple"
	codemodeSortedName  = "__codemode_sorted"
	codemodeInvokeName  = "__codemode_invoke"
	codemodeSliceName   = "__codemode_slice"
	codemodeSetName     = "__codemode_set"
	codemodeStoredName  = "__codemode_stored"
	codemodeIndexName   = "__codemode_index"
)

var guardedStringMethods = map[string]bool{
	"capitalize": true, "format": true, "join": true, "lower": true, "replace": true,
	"title": true, "upper": true, "removeprefix": true, "removesuffix": true,
	"split": true, "rsplit": true, "splitlines": true,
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
		if index, ok := s.LHS.(*syntax.IndexExpr); ok {
			if s.Op == syntax.EQ {
				s.RHS = callBuiltinArgs(codemodeStoredName, []syntax.Expr{s.RHS}, s.OpPos)
				return stmt
			}
			if s.Op == syntax.PLUS_EQ || s.Op == syntax.STAR_EQ {
				op := &syntax.Literal{Token: syntax.STRING, Raw: `"+"`, Value: "+"}
				if s.Op == syntax.STAR_EQ {
					op = &syntax.Literal{Token: syntax.STRING, Raw: `"*"`, Value: "*"}
				}
				return &syntax.ExprStmt{X: callBuiltinArgs(codemodeIndexName, []syntax.Expr{index.X, index.Y, s.RHS, op}, s.OpPos)}
			}
		}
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
				return wrapInvoke(callBuiltinArgs(codemodeAppendName, append([]syntax.Expr{dot.X}, e.Args...), e.Lparen), e.Lparen)
			case "extend":
				return wrapInvoke(callBuiltinArgs(codemodeExtendName, append([]syntax.Expr{dot.X}, e.Args...), e.Lparen), e.Lparen)
			}
			if guardedStringMethods[dot.Name.Name] {
				args := []syntax.Expr{dot.X, stringLiteral(dot.Name.Name)}
				args = append(args, e.Args...)
				return wrapInvoke(callBuiltinArgs(codemodeMethodName, args, e.Lparen), e.Lparen)
			}
		}
		return wrapInvoke(e, e.Lparen)
	case *syntax.ParenExpr:
		e.X = rewriteExpr(e.X)
	case *syntax.UnaryExpr:
		if e.X != nil {
			e.X = rewriteExpr(e.X)
		}
	case *syntax.DotExpr:
		e.X = rewriteExpr(e.X)
		if e.Name != nil && guardedAttr(e.Name.Name) {
			return callBuiltinArgs(codemodeGetattrName, []syntax.Expr{e.X, stringLiteral(e.Name.Name)}, e.Dot)
		}
		return e
	case *syntax.IndexExpr:
		e.X = rewriteExpr(e.X)
		e.Y = rewriteExpr(e.Y)
	case *syntax.SliceExpr:
		e.X = rewriteExpr(e.X)
		e.Lo = rewriteExpr(e.Lo)
		e.Hi = rewriteExpr(e.Hi)
		e.Step = rewriteExpr(e.Step)
		return callBuiltinArgs(codemodeSliceName, []syntax.Expr{e.X, sliceBound(e.Lo), sliceBound(e.Hi), sliceBound(e.Step)}, e.Lbrack)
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

func guardedAttr(name string) bool {
	return name == "append" || name == "extend" || guardedStringMethods[name]
}

func wrapInvoke(call syntax.Expr, pos syntax.Position) syntax.Expr {
	if existing, ok := call.(*syntax.CallExpr); ok {
		if ident, ok := existing.Fn.(*syntax.Ident); ok && ident.Name == codemodeInvokeName {
			return existing
		}
		args := append([]syntax.Expr{existing.Fn}, existing.Args...)
		return callBuiltinArgs(codemodeInvokeName, args, pos)
	}
	return call
}

func sliceBound(expr syntax.Expr) syntax.Expr {
	if expr == nil {
		return &syntax.Ident{Name: "None"}
	}
	return expr
}

func stringLiteral(value string) syntax.Expr {
	return &syntax.Literal{Token: syntax.STRING, Raw: `"` + value + `"`, Value: value}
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
		if err := s.charge(starlarkBytes(out)); err != nil {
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
		if err := s.charge(storedItemsCharge(y)); err != nil {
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

func (s *evalState) builtinMod(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x, y starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeModName, args, kwargs, 2, &x, &y); err != nil {
		return nil, err
	}
	if str, ok := x.(starlark.String); ok {
		if err := s.reserve(percentGrowth(string(str), y)); err != nil {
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
	if err := s.reserve(methodGrowth(args[0], name, args[2:], kwargs)); err != nil {
		return nil, err
	}
	if err := s.reserveSplit(args[0], name, args[2:]); err != nil {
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

func methodGrowth(recv starlark.Value, name string, args starlark.Tuple, kwargs []starlark.Tuple) int {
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
		return joinGrowth(recv, args)
	case "format":
		format, _ := starlark.AsString(recv)
		return formatGrowth(format, args, kwargs)
	default:
		return base
	}
}

func joinGrowth(sep starlark.Value, args starlark.Tuple) int {
	if len(args) == 0 {
		return 0
	}
	sepLen := starlarkBytes(sep)
	n := 0
	total := 0
	eachItem(args[0], func(item starlark.Value) {
		n++
		total += starlarkBytes(item)
	})
	if n > 1 {
		extra := mulCap(sepLen, n-1)
		if extra < 0 || total > int(^uint(0)>>1)-extra {
			return -1
		}
		total += extra
	}
	return total
}

func formatGrowth(format string, args starlark.Tuple, kwargs []starlark.Tuple) int {
	n := countFormatFields(format)
	largest := largestArgBytes(args, kwargs)
	extra := mulCap(n, largest)
	if extra < 0 || len(format) > int(^uint(0)>>1)-extra {
		return -1
	}
	return len(format) + extra
}

func percentGrowth(format string, arg starlark.Value) int {
	n := countPercentFields(format)
	largest := starlarkBytes(arg)
	eachItem(arg, func(item starlark.Value) {
		if size := starlarkBytes(item); size > largest {
			largest = size
		}
	})
	if dict, ok := arg.(*starlark.Dict); ok {
		for _, item := range dict.Items() {
			if size := starlarkBytes(item[1]); size > largest {
				largest = size
			}
		}
	}
	extra := mulCap(n, largest)
	if extra < 0 || len(format) > int(^uint(0)>>1)-extra {
		return -1
	}
	return len(format) + extra
}

func countFormatFields(format string) int {
	n := 0
	for i := 0; i < len(format); i++ {
		if format[i] != '{' {
			continue
		}
		if i+1 < len(format) && format[i+1] == '{' {
			i++
			continue
		}
		n++
	}
	return n
}

func countPercentFields(format string) int {
	n := 0
	for i := 0; i < len(format); i++ {
		if format[i] != '%' {
			continue
		}
		if i+1 < len(format) && format[i+1] == '%' {
			i++
			continue
		}
		n++
	}
	return n
}

func largestArgBytes(args starlark.Tuple, kwargs []starlark.Tuple) int {
	largest := 0
	for _, arg := range args {
		if size := starlarkBytes(arg); size > largest {
			largest = size
		}
	}
	for _, pair := range kwargs {
		if len(pair) < 2 {
			continue
		}
		if size := starlarkBytes(pair[1]); size > largest {
			largest = size
		}
	}
	return largest
}

func eachItem(v starlark.Value, fn func(starlark.Value)) {
	switch t := v.(type) {
	case *starlark.List:
		for i := 0; i < t.Len(); i++ {
			fn(t.Index(i))
		}
	case starlark.Tuple:
		for i := 0; i < t.Len(); i++ {
			fn(t.Index(i))
		}
	case starlark.Iterable:
		iter := t.Iterate()
		defer iter.Done()
		var item starlark.Value
		for iter.Next(&item) {
			fn(item)
		}
	}
}

func mulCap(a, b int) int {
	if a <= 0 || b <= 0 {
		return 0
	}
	if a > int(^uint(0)>>1)/b {
		return -1
	}
	return a * b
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
	if err := s.charge(storedCharge(args[1])); err != nil {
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
	if err := s.charge(storedItemsCharge(args[1])); err != nil {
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
		if depth > 0 {
			return 32 + len(t)
		}
		return len(t)
	case starlark.Bytes:
		if depth > 0 {
			return 32 + len(t)
		}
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
		total := starlarkBytes(x) + starlarkBytes(y)
		if total < 16 {
			total = 16
		}
		return s.reserve(total)
	}
	return nil
}

func universeBuiltin(name string) starlark.Callable {
	fn, _ := starlark.Universe[name].(starlark.Callable)
	return fn
}

func (s *evalState) builtinStr(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return s.callCharged(thread, universeBuiltin("str"), args, kwargs)
}

func (s *evalState) builtinRepr(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	return s.callCharged(thread, universeBuiltin("repr"), args, kwargs)
}

func (s *evalState) builtinList(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) == 1 {
		if err := s.reserveLen(args[0]); err != nil {
			return nil, err
		}
	}
	return s.callCharged(thread, universeBuiltin("list"), args, kwargs)
}

func (s *evalState) builtinTuple(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) == 1 {
		if err := s.reserveLen(args[0]); err != nil {
			return nil, err
		}
	}
	return s.callCharged(thread, universeBuiltin("tuple"), args, kwargs)
}

func (s *evalState) builtinSorted(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) >= 1 {
		if err := s.reserveLen(args[0]); err != nil {
			return nil, err
		}
	}
	return s.callCharged(thread, universeBuiltin("sorted"), args, kwargs)
}

func (s *evalState) callCharged(thread *starlark.Thread, fn starlark.Callable, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if fn == nil {
		return nil, fmt.Errorf("code_mode missing builtin")
	}
	out, err := starlark.Call(thread, fn, args, kwargs)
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

func (s *evalState) reserveLen(v starlark.Value) error {
	if seq, ok := v.(interface{ Len() int }); ok {
		n := seq.Len()
		if n < 0 {
			return s.reserve(-1)
		}
		return s.reserve(mulCap(16, max(1, n)))
	}
	return nil
}

func (s *evalState) builtinGetattr(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var obj starlark.Value
	var name string
	var fallback starlark.Value
	if err := starlark.UnpackArgs(codemodeGetattrName, args, kwargs, "object", &obj, "name", &name, "default?", &fallback); err != nil {
		return nil, err
	}
	recv, ok := obj.(starlark.HasAttrs)
	if !ok {
		if fallback != nil {
			return fallback, nil
		}
		return nil, fmt.Errorf("code_mode getattr receiver has no attributes")
	}
	attr, err := recv.Attr(name)
	if err != nil || attr == nil {
		if fallback != nil {
			return fallback, nil
		}
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("code_mode getattr missing %s", name)
	}
	if !guardedAttr(name) {
		return attr, nil
	}
	return starlark.NewBuiltin(name, func(thread *starlark.Thread, _ *starlark.Builtin, callArgs starlark.Tuple, callKwargs []starlark.Tuple) (starlark.Value, error) {
		switch name {
		case "append":
			return s.builtinAppend(thread, nil, append(starlark.Tuple{obj}, callArgs...), callKwargs)
		case "extend":
			return s.builtinExtend(thread, nil, append(starlark.Tuple{obj}, callArgs...), callKwargs)
		default:
			full := append(starlark.Tuple{obj, starlark.String(name)}, callArgs...)
			return s.builtinMethod(thread, nil, full, callKwargs)
		}
	}), nil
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

func (s *evalState) chargeNew(v starlark.Value) error {
	if list, ok := v.(*starlark.List); ok {
		ptr := listPointer(list)
		s.mu.Lock()
		if s.seenLists == nil {
			s.seenLists = map[uintptr]bool{}
		}
		if s.seenLists[ptr] {
			s.mu.Unlock()
			return nil
		}
		s.seenLists[ptr] = true
		s.mu.Unlock()
	}
	return s.charge(starlarkBytes(v))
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

func storedCharge(v starlark.Value) int {
	switch v.(type) {
	case starlark.String, starlark.Bytes:
		n := starlarkBytes(v)
		if n < 16 {
			return 16
		}
		return n
	default:
		return 16
	}
}

func storedItemsCharge(v starlark.Value) int {
	total := 0
	n := 0
	eachItem(v, func(item starlark.Value) {
		n++
		total += storedCharge(item)
	})
	if n == 0 {
		return 16
	}
	return total
}

func alreadyChargedBuiltin(name string) bool {
	if strings.HasPrefix(name, "__codemode_") {
		return true
	}
	switch name {
	case "str", "repr", "list", "tuple", "sorted", "getattr":
		return true
	}
	return guardedAttr(name)
}

func (s *evalState) builtinInvoke(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	if len(args) < 1 {
		return nil, fmt.Errorf("code_mode invoke needs a function")
	}
	fn := args[0]
	out, err := starlark.Call(thread, fn, args[1:], kwargs)
	if err != nil {
		return nil, err
	}
	if builtin, ok := fn.(*starlark.Builtin); ok && !alreadyChargedBuiltin(builtin.Name()) && growsMemory(out) {
		if err := s.chargeNew(out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s *evalState) builtinSlice(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var x, lo, hi, step starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeSliceName, args, kwargs, 4, &x, &lo, &hi, &step); err != nil {
		return nil, err
	}
	out, err := sliceValue(x, lo, hi, step)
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

func (s *evalState) builtinStored(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var value starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeStoredName, args, kwargs, 1, &value); err != nil {
		return nil, err
	}
	if err := s.charge(storedCharge(value)); err != nil {
		return nil, err
	}
	return value, nil
}

func (s *evalState) builtinIndexUpdate(thread *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var obj, key, value, op starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeIndexName, args, kwargs, 4, &obj, &key, &value, &op); err != nil {
		return nil, err
	}
	current, err := indexValue(obj, key)
	if err != nil {
		return nil, err
	}
	if name, _ := starlark.AsString(op); name == "*" {
		if err := s.reserveRepeat(current, value); err != nil {
			return nil, err
		}
		if err := s.reserveRepeat(value, current); err != nil {
			return nil, err
		}
		out, err := starlark.Binary(syntax.STAR, current, value)
		if err != nil {
			return nil, err
		}
		if growsMemory(out) {
			if err := s.charge(starlarkBytes(out)); err != nil {
				return nil, err
			}
		}
		if err := s.storeIndex(obj, key, out); err != nil {
			return nil, err
		}
		return starlark.None, nil
	}
	out, err := s.builtinIAdd(thread, nil, starlark.Tuple{current, value}, nil)
	if err != nil {
		return nil, err
	}
	if err := s.storeIndex(obj, key, out); err != nil {
		return nil, err
	}
	return starlark.None, nil
}

func (s *evalState) builtinSet(_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple) (starlark.Value, error) {
	var obj, key, value starlark.Value
	if err := starlark.UnpackPositionalArgs(codemodeSetName, args, kwargs, 3, &obj, &key, &value); err != nil {
		return nil, err
	}
	if err := s.charge(storedCharge(value)); err != nil {
		return nil, err
	}
	if err := s.storeIndex(obj, key, value); err != nil {
		return nil, err
	}
	return value, nil
}

func (s *evalState) storeIndex(obj, key, value starlark.Value) error {
	switch target := obj.(type) {
	case starlark.HasSetKey:
		return target.SetKey(key, value)
	case starlark.HasSetIndex:
		i, err := starlark.AsInt32(key)
		if err != nil {
			return err
		}
		if i < 0 {
			if seq, ok := obj.(starlark.Indexable); ok {
				i += seq.Len()
			}
		}
		return target.SetIndex(i, value)
	default:
		return fmt.Errorf("code_mode cannot assign into %s", obj.Type())
	}
}

func indexValue(obj, key starlark.Value) (starlark.Value, error) {
	if mapping, ok := obj.(starlark.Mapping); ok {
		value, found, err := mapping.Get(key)
		if err != nil {
			return nil, err
		}
		if !found {
			return nil, fmt.Errorf("key %s not in %s", key.String(), obj.Type())
		}
		return value, nil
	}
	indexable, ok := obj.(starlark.Indexable)
	if !ok {
		return nil, fmt.Errorf("code_mode cannot index %s", obj.Type())
	}
	i, err := starlark.AsInt32(key)
	if err != nil {
		return nil, err
	}
	if i < 0 {
		i += indexable.Len()
	}
	if i < 0 || i >= indexable.Len() {
		return nil, fmt.Errorf("index %d out of range", i)
	}
	return indexable.Index(i), nil
}

func (s *evalState) reserveSplit(recv starlark.Value, name string, args starlark.Tuple) error {
	text, ok := starlark.AsString(recv)
	if !ok {
		return nil
	}
	parts := 1
	switch name {
	case "split", "rsplit":
		if len(args) == 0 || args[0] == starlark.None {
			parts = len(strings.Fields(text))
			if parts == 0 {
				parts = 1
			}
		} else if sep, ok := starlark.AsString(args[0]); ok && sep != "" {
			parts = strings.Count(text, sep) + 1
		}
	case "splitlines":
		parts = strings.Count(text, "\n") + 1
	default:
		return nil
	}
	extra := mulCap(parts, 32)
	if extra < 0 || len(text) > int(^uint(0)>>1)-extra {
		return s.reserve(-1)
	}
	return s.reserve(len(text) + extra)
}

func sliceValue(x, lo, hi, stepValue starlark.Value) (starlark.Value, error) {
	sliceable, ok := x.(starlark.Sliceable)
	if !ok {
		return nil, fmt.Errorf("invalid slice operand %s", x.Type())
	}
	n := sliceable.Len()
	step := 1
	if stepValue != starlark.None {
		var err error
		step, err = starlark.AsInt32(stepValue)
		if err != nil {
			return nil, fmt.Errorf("invalid slice step: %s", err)
		}
		if step == 0 {
			return nil, fmt.Errorf("zero is not a valid slice step")
		}
	}
	var start, end int
	if step > 0 {
		start, end = 0, n
		if err := sliceIndex(lo, n, &start); err != nil {
			return nil, err
		}
		if err := sliceIndex(hi, n, &end); err != nil {
			return nil, err
		}
		if start < 0 {
			start = 0
		} else if start > n {
			start = n
		}
		if end < 0 {
			end = 0
		} else if end > n {
			end = n
		}
		if end < start {
			end = start
		}
	} else {
		start, end = n-1, -1
		if err := sliceIndex(lo, n, &start); err != nil {
			return nil, err
		}
		if start >= n {
			start = n - 1
		}
		if err := sliceIndex(hi, n, &end); err != nil {
			return nil, err
		}
		if end < -1 {
			end = -1
		}
		if start < end {
			start = end
		}
	}
	return sliceable.Slice(start, end, step), nil
}

func sliceIndex(v starlark.Value, n int, result *int) error {
	if v == nil || v == starlark.None {
		return nil
	}
	i, err := starlark.AsInt32(v)
	if err != nil {
		return err
	}
	if i < 0 {
		i += n
	}
	*result = i
	return nil
}
