package canonical_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/canonical"
)

func TestJSONNormalizesStructsAndMapsIdentically(t *testing.T) {
	type sample struct {
		B int    `json:"b"`
		A string `json:"a"`
	}
	fromStruct, err := canonical.JSON(sample{B: 2, A: "x"})
	if err != nil {
		t.Fatal(err)
	}
	fromMap, err := canonical.JSON(map[string]any{"b": 2, "a": "x"})
	if err != nil {
		t.Fatal(err)
	}
	if string(fromStruct) != string(fromMap) {
		t.Fatalf("struct=%s map=%s", fromStruct, fromMap)
	}
	if string(fromStruct) != `{"a":"x","b":2}` {
		t.Fatalf("jcs=%s", fromStruct)
	}
}

func TestJSONSortsNestedKeys(t *testing.T) {
	got, err := canonical.JSON(map[string]any{"z": map[string]any{"b": 1, "a": 2}, "m": []any{3, 1}})
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"m":[3,1],"z":{"a":2,"b":1}}` {
		t.Fatalf("got %s", got)
	}
}

func TestJSONRFC8785FloatBoundaries(t *testing.T) {
	cases := []struct {
		in   float64
		want string
	}{
		{0, "0"},
		{1e-6, "0.000001"},
		{1e-7, "1e-7"},
		{1e20, "100000000000000000000"},
		{1e21, "1e+21"},
		{0.000001, "0.000001"},
		{123.456, "123.456"},
	}
	for _, tc := range cases {
		got, err := canonical.JSON(tc.in)
		if err != nil {
			t.Fatalf("%v: %v", tc.in, err)
		}
		if string(got) != tc.want {
			t.Fatalf("%v: got %s want %s", tc.in, got, tc.want)
		}
	}
}
