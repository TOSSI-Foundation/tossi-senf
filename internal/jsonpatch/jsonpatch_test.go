// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package jsonpatch

import (
	"encoding/json"
	"reflect"
	"testing"
)

func decode(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return v
}

// The examples of RFC 6902 Appendix A; result "" means an error is expected.
func TestRFC6902AppendixA(t *testing.T) {
	cases := []struct{ name, doc, patch, result string }{
		{"A.1", `{ "foo": "bar"}`, `[{ "op": "add", "path": "/baz", "value": "qux" }]`, `{"baz": "qux", "foo": "bar"}`},
		{"A.2", `{ "foo": [ "bar", "baz" ] }`, `[{ "op": "add", "path": "/foo/1", "value": "qux" }]`, `{ "foo": [ "bar", "qux", "baz" ] }`},
		{"A.3", `{"baz": "qux", "foo": "bar"}`, `[{ "op": "remove", "path": "/baz" }]`, `{ "foo": "bar" }`},
		{"A.4", `{ "foo": [ "bar", "qux", "baz" ] }`, `[{ "op": "remove", "path": "/foo/1" }]`, `{ "foo": [ "bar", "baz" ] }`},
		{"A.5", `{"baz": "qux", "foo": "bar"}`, `[{ "op": "replace", "path": "/baz", "value": "boo" }]`, `{"baz": "boo", "foo": "bar"}`},
		{
			"A.6", `{"foo": {"bar": "baz", "waldo": "fred"}, "qux": {"corge": "grault"}}`,
			`[{ "op": "move", "from": "/foo/waldo", "path": "/qux/thud" }]`,
			`{"foo": {"bar": "baz"}, "qux": {"corge": "grault", "thud": "fred"}}`,
		},
		{
			"A.7", `{ "foo": [ "all", "grass", "cows", "eat" ] }`, `[{ "op": "move", "from": "/foo/1", "path": "/foo/3" }]`,
			`{ "foo": [ "all", "cows", "eat", "grass" ] }`,
		},
		{
			"A.8", `{"baz": "qux", "foo": [ "a", 2, "c" ]}`,
			`[{ "op": "test", "path": "/baz", "value": "qux" }, { "op": "test", "path": "/foo/1", "value": 2 }]`,
			`{"baz": "qux", "foo": [ "a", 2, "c" ]}`,
		},
		{"A.9", `{ "baz": "qux" }`, `[{ "op": "test", "path": "/baz", "value": "bar" }]`, ""},
		{
			"A.10", `{ "foo": "bar" }`, `[{ "op": "add", "path": "/child", "value": { "grandchild": { } } }]`,
			`{"foo": "bar", "child": {"grandchild": {}}}`,
		},
		{"A.11", `{ "foo": "bar" }`, `[{ "op": "add", "path": "/baz", "value": "qux", "xyz": 123 }]`, `{"foo": "bar", "baz": "qux"}`},
		{"A.12", `{ "foo": "bar" }`, `[{ "op": "add", "path": "/baz/bat", "value": "qux" }]`, ""},
		{"A.13", `{ "foo": "bar" }`, `[{ "op": "add", "path": "/baz", "value": "qux", "op": "remove" }]`, ""},
		{"A.14", `{"/": 9, "~1": 10}`, `[{"op": "test", "path": "/~01", "value": 10}]`, `{"/": 9, "~1": 10}`},
		{"A.15", `{"/": 9, "~1": 10}`, `[{"op": "test", "path": "/~01", "value": "10"}]`, ""},
		{"A.16", `{ "foo": ["bar"] }`, `[{ "op": "add", "path": "/foo/-", "value": ["abc", "def"] }]`, `{ "foo": ["bar", ["abc", "def"]] }`},
	}
	for _, c := range cases {
		var ops []Op
		if err := json.Unmarshal([]byte(c.patch), &ops); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		doc := decode(t, c.doc)
		before := decode(t, c.doc)
		got, err := Apply(doc, ops)
		if !reflect.DeepEqual(doc, before) {
			t.Fatalf("%s: input modified", c.name)
		}
		if c.result == "" {
			if err == nil {
				t.Fatalf("%s: no error, got %v", c.name, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if want := decode(t, c.result); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %v, want %v", c.name, got, want)
		}
	}
}

// RFC 6901 clause 5 examples.
func TestRFC6901Pointers(t *testing.T) {
	doc := decode(t, `{"foo": ["bar", "baz"], "": 0, "a/b": 1, "c%d": 2, "e^f": 3, "g|h": 4, "i\\j": 5, "k\"l": 6, " ": 7, "m~n": 8}`)
	cases := map[string]any{
		"/foo": []any{"bar", "baz"}, "/foo/0": "bar", "/": 0.0, "/a~1b": 1.0, "/c%d": 2.0, "/e^f": 3.0,
		"/g|h": 4.0, `/i\j`: 5.0, `/k"l`: 6.0, "/ ": 7.0, "/m~0n": 8.0,
	}
	for p, want := range cases {
		got, err := Get(doc, p)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %v %v, want %v", p, got, err, want)
		}
	}
	if got, err := Get(doc, ""); err != nil || !reflect.DeepEqual(got, doc) {
		t.Fatal("whole document")
	}
	for _, bad := range []string{"foo", "/foo/01", "/foo/2", "/foo/-", "/x~2"} {
		if _, err := Get(doc, bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestAllOrNothing(t *testing.T) {
	doc := decode(t, `{"a": 1}`)
	ops := []Op{{Op: "replace", Path: "/a", Value: json.RawMessage("2")}, {Op: "remove", Path: "/nope"}}
	if _, err := Apply(doc, ops); err == nil {
		t.Fatal("second op should fail")
	} else if e, ok := err.(*Error); !ok || e.Index != 1 {
		t.Fatalf("error %v", err)
	}
	if v, err := Get(doc, "/a"); err != nil || v != 1.0 {
		t.Fatal("document changed by a failed patch")
	}
}
