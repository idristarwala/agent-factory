package learning_test

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func TestUnorderedListIgnoresOrder(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{
		{Name: "tags", Type: "list", Unordered: true},
		{Name: "size", Type: "string"},
	}}
	got := map[string]any{"tags": []any{"red", "blue"}, "size": "M"}
	want := map[string]any{"tags": []any{"blue", "red"}, "size": "M"}
	if learning.MixOrExact(d, got, want) != 1 {
		t.Fatalf("unordered list order counted as a miss: %v", learning.MixOrExact(d, got, want))
	}
	ordered := d
	ordered.AnswerFields[0].Unordered = false
	if learning.MixOrExact(ordered, got, want) == 1 {
		t.Fatal("ordered list should still care about order")
	}
}

func TestFieldHarmFromReplayShowsOwnField(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{
		{Name: "tags", Type: "list", Unordered: true},
		{Name: "size", Type: "string"},
	}}
	replay := map[string]any{
		"c1": map[string]any{
			"ground_truth":      map[string]any{"tags": []any{"blue", "red"}, "size": "M"},
			"baseline_answers":  []any{map[string]any{"tags": []any{"red", "blue"}, "size": "S"}},
			"candidate_answers": []any{map[string]any{"tags": []any{"blue", "red"}, "size": "M"}},
		},
	}
	harm := learning.FieldHarmFromReplay(d, replay)
	size, _ := harm["size"].(map[string]any)
	tags, _ := harm["tags"].(map[string]any)
	if size["fixed"] != 1 || size["broken"] != 0 {
		t.Fatalf("size harm=%#v", size)
	}
	if tags["broken"] != 0 {
		t.Fatalf("unordered tags should not count as harm: %#v", tags)
	}
}
