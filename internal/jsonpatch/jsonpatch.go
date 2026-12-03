// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package jsonpatch applies JSON Patch documents (IETF RFC 6902) with JSON
// Pointer paths (IETF RFC 6901), as used by the PATCH method of the SBI
// (TS 29.500 5.2.7.2, TS 29.571 PatchItem). A patch is applied to a copy and
// either fully or not at all.
package jsonpatch

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// Op is one operation of a patch document.
type Op struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	From  string          `json:"from,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

// Error reports the failed operation.
type Error struct {
	Index int // position of the operation in the patch
	Path  string
	Msg   string
}

func (e *Error) Error() string { return fmt.Sprintf("operation %d (%s): %s", e.Index, e.Path, e.Msg) }

var errNotFound = errors.New("target not found")

// Apply applies the operations to doc (a decoded JSON value: map[string]any,
// []any, string, float64, bool or nil) and returns the new document. doc is
// not modified.
func Apply(doc any, ops []Op) (any, error) {
	cur := deepCopy(doc)
	for i, op := range ops {
		var err error
		cur, err = apply(cur, op)
		if err != nil {
			return nil, &Error{Index: i, Path: op.Path, Msg: err.Error()}
		}
	}
	return cur, nil
}

func value(op Op) (any, error) {
	if op.Value == nil {
		return nil, errors.New(`missing "value"`)
	}
	var v any
	if err := json.Unmarshal(op.Value, &v); err != nil {
		return nil, err
	}
	return v, nil
}

func apply(doc any, op Op) (any, error) {
	switch op.Op {
	case "add":
		v, err := value(op)
		if err != nil {
			return nil, err
		}
		return add(doc, op.Path, v)
	case "remove":
		d, _, err := remove(doc, op.Path)
		return d, err
	case "replace":
		v, err := value(op)
		if err != nil {
			return nil, err
		}
		d, _, err := remove(doc, op.Path)
		if err != nil {
			return nil, err
		}
		return add(d, op.Path, v)
	case "move":
		if op.Path == op.From || strings.HasPrefix(op.Path, op.From+"/") {
			if op.Path == op.From {
				return doc, nil
			}
			return nil, errors.New("cannot move a value into one of its children")
		}
		d, v, err := remove(doc, op.From)
		if err != nil {
			return nil, err
		}
		return add(d, op.Path, v)
	case "copy":
		v, err := get(doc, op.From)
		if err != nil {
			return nil, err
		}
		return add(doc, op.Path, deepCopy(v))
	case "test":
		want, err := value(op)
		if err != nil {
			return nil, err
		}
		got, err := get(doc, op.Path)
		if err != nil {
			return nil, err
		}
		if !reflect.DeepEqual(got, want) {
			return nil, errors.New("test failed")
		}
		return doc, nil
	default:
		return nil, fmt.Errorf("unknown op %q", op.Op)
	}
}

// Tokens splits a JSON Pointer into its unescaped reference tokens
// (RFC 6901 clause 3 and 4: ~1 becomes /, then ~0 becomes ~).
func Tokens(ptr string) ([]string, error) {
	if ptr == "" {
		return nil, nil
	}
	if ptr[0] != '/' {
		return nil, fmt.Errorf("pointer %q does not start with /", ptr)
	}
	parts := strings.Split(ptr[1:], "/")
	for i, p := range parts {
		for j := 0; j < len(p); j++ {
			if p[j] == '~' && (j+1 == len(p) || (p[j+1] != '0' && p[j+1] != '1')) {
				return nil, fmt.Errorf("bad escape in %q", ptr)
			}
		}
		parts[i] = strings.ReplaceAll(strings.ReplaceAll(p, "~1", "/"), "~0", "~")
	}
	return parts, nil
}

func index(tok string, n int, allowEnd bool) (int, error) {
	if tok == "-" && allowEnd {
		return n, nil
	}
	if tok == "" || (len(tok) > 1 && tok[0] == '0') {
		return 0, fmt.Errorf("bad array index %q", tok)
	}
	i, err := strconv.Atoi(tok)
	if err != nil || i < 0 {
		return 0, fmt.Errorf("bad array index %q", tok)
	}
	limit := n - 1
	if allowEnd {
		limit = n
	}
	if i > limit {
		return 0, fmt.Errorf("array index %d out of range", i)
	}
	return i, nil
}

// Get returns the value at ptr.
func Get(doc any, ptr string) (any, error) { return get(doc, ptr) }

func get(doc any, ptr string) (any, error) {
	toks, err := Tokens(ptr)
	if err != nil {
		return nil, err
	}
	cur := doc
	for _, t := range toks {
		switch c := cur.(type) {
		case map[string]any:
			v, ok := c[t]
			if !ok {
				return nil, errNotFound
			}
			cur = v
		case []any:
			i, err := index(t, len(c), false)
			if err != nil {
				return nil, err
			}
			cur = c[i]
		default:
			return nil, errNotFound
		}
	}
	return cur, nil
}

// add inserts v at ptr (RFC 6902 4.1): replaces the root, adds or replaces
// an object member, or inserts into an array (index or "-").
func add(doc any, ptr string, v any) (any, error) {
	toks, err := Tokens(ptr)
	if err != nil {
		return nil, err
	}
	if len(toks) == 0 {
		return v, nil
	}
	parent, err := get(doc, joinPtr(toks[:len(toks)-1]))
	if err != nil {
		return nil, err
	}
	last := toks[len(toks)-1]
	switch p := parent.(type) {
	case map[string]any:
		p[last] = v
		return doc, nil
	case []any:
		i, err := index(last, len(p), true)
		if err != nil {
			return nil, err
		}
		n := append(p[:i:i], append([]any{v}, p[i:]...)...)
		return setAt(doc, toks[:len(toks)-1], n)
	default:
		return nil, errNotFound
	}
}

// remove deletes the value at ptr and returns it (RFC 6902 4.2).
func remove(doc any, ptr string) (any, any, error) {
	toks, err := Tokens(ptr)
	if err != nil {
		return nil, nil, err
	}
	if len(toks) == 0 {
		return nil, doc, nil
	}
	parent, err := get(doc, joinPtr(toks[:len(toks)-1]))
	if err != nil {
		return nil, nil, err
	}
	last := toks[len(toks)-1]
	switch p := parent.(type) {
	case map[string]any:
		v, ok := p[last]
		if !ok {
			return nil, nil, errNotFound
		}
		delete(p, last)
		return doc, v, nil
	case []any:
		i, err := index(last, len(p), false)
		if err != nil {
			return nil, nil, err
		}
		v := p[i]
		n := append(p[:i:i], p[i+1:]...)
		d, err := setAt(doc, toks[:len(toks)-1], n)
		return d, v, err
	default:
		return nil, nil, errNotFound
	}
}

// setAt replaces the value at the location given by toks (arrays change
// length, so the parent must hold the new slice).
func setAt(doc any, toks []string, v any) (any, error) {
	if len(toks) == 0 {
		return v, nil
	}
	parent, err := get(doc, joinPtr(toks[:len(toks)-1]))
	if err != nil {
		return nil, err
	}
	last := toks[len(toks)-1]
	switch p := parent.(type) {
	case map[string]any:
		p[last] = v
	case []any:
		i, err := index(last, len(p), false)
		if err != nil {
			return nil, err
		}
		p[i] = v
	}
	return doc, nil
}

func joinPtr(toks []string) string {
	var b strings.Builder
	for _, t := range toks {
		b.WriteByte('/')
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(t, "~", "~0"), "/", "~1"))
	}
	return b.String()
}

func deepCopy(v any) any {
	switch c := v.(type) {
	case map[string]any:
		m := make(map[string]any, len(c))
		for k, x := range c {
			m[k] = deepCopy(x)
		}
		return m
	case []any:
		s := make([]any, len(c))
		for i, x := range c {
			s[i] = deepCopy(x)
		}
		return s
	default:
		return v
	}
}
