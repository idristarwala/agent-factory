package answerkey

import (
	"strings"
	"testing"
)

func TestStripJSONRemovesAnswersAtAnyDepth(t *testing.T) {
	raw := `{"id":"p1","forecast":12345678901234567890,"Ground-Truth":1,"rows":[{"latent_demand":4,"demand":3},[{"truth":"x"}]]}`
	got, err := StripJSON([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"forecast":12345678901234567890,"id":"p1","rows":[{"demand":3},[{}]]}`; string(got) != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestStripJSONHandlesLinesAndRefusesOtherText(t *testing.T) {
	got, err := StripJSON([]byte("{\"id\":1,\"expected\":2}\n\n{\"id\":2,\"label\":\"a\"}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "{\"id\":1}\n{\"id\":2}\n" {
		t.Fatalf("got %q", got)
	}
	if _, err := StripJSON([]byte("id,truth\n1,yes\n")); err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Fatalf("text that is not JSON must be refused, got %v", err)
	}
}

func TestStripLeavesTheInputAlone(t *testing.T) {
	in := map[string]any{"truth": "x", "rows": []map[string]any{{"gold": 1, "id": "a"}}}
	out := Strip(in).(map[string]any)
	if _, ok := out["truth"]; ok {
		t.Fatal("truth kept")
	}
	if row := out["rows"].([]any)[0].(map[string]any); len(row) != 1 || row["id"] != "a" {
		t.Fatalf("row %#v", row)
	}
	if in["truth"] != "x" {
		t.Fatal("input changed")
	}
}

func TestFindNamesAnAnswerKeyOrHeldOutDataAtAnyDepth(t *testing.T) {
	for doc, want := range map[string]string{
		`{"pattern":"stockout","rows":[{"demand":3}]}`:   "",
		`{"rows":[[{"Ground-Truth":1}]]}`:                "Ground-Truth",
		`{"result":{"holdout_labels":[1]}}`:              "holdout_labels",
		`{"note":"{\"sealed label\":1}"}`:                "sealed label",
		`{"note":"the holdout was clean","n":["{oops"]}`: "",
	} {
		if got, err := Find([]byte(doc)); err != nil || got != want {
			t.Errorf("%s: %q, %v", doc, got, err)
		}
	}
	if _, err := Find([]byte("not json")); err == nil {
		t.Error("text that is not JSON passed")
	}
	// A dataset may have such a column, so an evaluated system still sees it.
	if Key("holdout") {
		t.Error("holdout is stripped from datasets")
	}
}
