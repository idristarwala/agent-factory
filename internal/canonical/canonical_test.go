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
