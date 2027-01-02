package codemode

import (
	"errors"
	"fmt"
	"reflect"

	"go.starlark.net/starlark"
)

const (
	// maxValueDepth bounds nesting in values that leave the sandbox. A cyclic
	// value would otherwise recurse until the Go stack overflows, which no
	// recover can catch.
	maxValueDepth = 200
	// valueNodeCharge is the smallest size one converted value is billed for.
	valueNodeCharge = 16
)

// converter turns Starlark values into Go values under a depth and size cap.
// The size cap matters as well as the cycle check: a list that holds the same
// list twice, repeated forty times, is acyclic but expands to 2^40 values.
type converter struct {
	remaining int
	active    map[uintptr]bool
}

// errValueTooLarge means that a value needs more than the memory cap once every
// shared part of it is copied out.
var errValueTooLarge = errors.New("code_mode value exceeds the memory cap")

func newConverter(maxBytes int) *converter {
	if maxBytes <= 0 {
		maxBytes = DefaultMemoryMB * 1024 * 1024
	}
	return &converter{remaining: maxBytes}
}

// fromStarlark converts a value that came from a script, refusing cyclic,
// over-deep, and oversized values.
func (s *evalState) fromStarlark(v starlark.Value) (any, error) {
	return newConverter(s.maxAlloc).convert(v, 0)
}

func (c *converter) charge(n int) error {
	c.remaining -= n
	if c.remaining < 0 {
		return errValueTooLarge
	}
	return nil
}

// enter marks a mutable container as being converted. Only lists, dicts, and
// sets can be part of a cycle.
func (c *converter) enter(v starlark.Value) (func(), error) {
	ptr := reflect.ValueOf(v).Pointer()
	if c.active[ptr] {
		return nil, fmt.Errorf("code_mode refuses a value that contains itself")
	}
	if c.active == nil {
		c.active = map[uintptr]bool{}
	}
	c.active[ptr] = true
	return func() { delete(c.active, ptr) }, nil
}

func (c *converter) convert(v starlark.Value, depth int) (any, error) {
	if depth > maxValueDepth {
		return nil, fmt.Errorf("code_mode refuses a value nested more than %d levels deep", maxValueDepth)
	}
	if err := c.charge(valueNodeCharge); err != nil {
		return nil, err
	}
	if v == nil || v == starlark.None {
		return nil, nil
	}
	switch t := v.(type) {
	case starlark.Bool:
		return bool(t), nil
	case starlark.String:
		return string(t), c.charge(len(t))
	case starlark.Int:
		if i, ok := t.Int64(); ok {
			return i, nil
		}
		return t.String(), nil
	case starlark.Float:
		return float64(t), nil
	case *starlark.List:
		leave, err := c.enter(t)
		if err != nil {
			return nil, err
		}
		defer leave()
		return c.sequence(t, depth)
	case starlark.Tuple:
		return c.sequence(t, depth)
	case *starlark.Dict:
		leave, err := c.enter(t)
		if err != nil {
			return nil, err
		}
		defer leave()
		out := map[string]any{}
		for _, item := range t.Items() {
			key, err := c.convert(item[0], depth+1)
			if err != nil {
				return nil, err
			}
			value, err := c.convert(item[1], depth+1)
			if err != nil {
				return nil, err
			}
			out[fmt.Sprint(key)] = value
		}
		return out, nil
	case *starlark.Set:
		// Sets keep their printed form. Walking the items first bounds its size.
		iter := t.Iterate()
		defer iter.Done()
		var item starlark.Value
		for iter.Next(&item) {
			if _, err := c.convert(item, depth+1); err != nil {
				return nil, err
			}
		}
		return t.String(), nil
	default:
		return v.String(), nil
	}
}

func (c *converter) sequence(seq starlark.Indexable, depth int) (any, error) {
	out := []any{}
	for i := 0; i < seq.Len(); i++ {
		item, err := c.convert(seq.Index(i), depth+1)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, nil
}
