package steward

import (
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestABlankAnswerMatchesAMissingOne(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "code", Type: "string", Required: true}, {Name: "weight", Type: "number"}}}
	want := map[string]any{"code": "a", "weight": ""}
	for _, got := range []map[string]any{{"code": "a"}, {"code": "a", "weight": nil}} {
		near, exact := Closeness(d, got, want)
		if !PastAnswerMatches(d, got, want) || MatchingFields(got, want) != 2 || near != 1 || exact != 1 {
			t.Fatalf("%v: match %v, fields %d, near %v, exact %d", got, PastAnswerMatches(d, got, want), MatchingFields(got, want), near, exact)
		}
	}
	invented := map[string]any{"code": "a", "weight": 3.0}
	if near, _ := Closeness(d, invented, want); PastAnswerMatches(d, invented, want) || MatchingFields(invented, want) != 1 || near != 0 {
		t.Fatal("an invented number counted as right")
	}
	if near, _ := Closeness(d, nil, want); MatchingFields(nil, want) != 0 || near != 0 {
		t.Fatal("no answer counted as a blank one")
	}
}

func TestABlankNumberStaysAnOptionalNumber(t *testing.T) {
	for name, blank := range map[string]any{"empty": "", "null": nil, "spaces": " "} {
		_, fields, err := AnswerShape([]Case{
			{Expected: map[string]any{"count": 1.0, "weight": 2.5}},
			{Expected: map[string]any{"count": 2.0, "weight": blank}},
		})
		if err != nil || len(fields) != 2 || fields[0].Type != "number" || !fields[0].Required || fields[1].Type != "number" || fields[1].Required {
			t.Fatalf("%s: %+v err %v", name, fields, err)
		}
	}
}

func TestAddingScoresKeepsEveryCount(t *testing.T) {
	half := model.SwarmScore{Total: 5, Fields: 10, FieldsCorrect: 5, Numbers: 5, NumbersExact: 5, Closeness: 5}
	both := AddScores(half, half)
	if both.NumbersExact != 10 || both.Share() != 0.5 {
		t.Fatalf("share %v of %+v", both.Share(), both)
	}
}

func TestANumberWrittenAsTextIsNotCountedTwice(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "code", Type: "string"}, {Name: "weight", Type: "number"}}}
	got, want := map[string]any{"code": "x", "weight": "100.0"}, map[string]any{"code": "a", "weight": 100.0}
	near, exact := Closeness(d, got, want)
	score := model.SwarmScore{Total: 1, Fields: 2, FieldsCorrect: MatchingFields(got, want), Numbers: 1, NumbersExact: exact, Closeness: near}
	if score.Share() != 0.5 {
		t.Fatalf("share %v of %+v", score.Share(), score)
	}
}

func TestSpacingDoesNotMakeAnAnswerWrong(t *testing.T) {
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "groups", Type: "string"}, {Name: "size", Type: "string"}}}
	want := map[string]any{"groups": "L1+L2; L3+L4", "size": "12 oz"}
	near := map[string]any{"groups": "L1+L2;L3+L4", "size": "12 oz"}
	if !PastAnswerMatches(d, near, want) || MatchingFields(near, want) != 2 {
		t.Fatal("a missing space made a right answer wrong")
	}
	if wrong := map[string]any{"groups": "L1+L3; L2+L4", "size": "12 fl oz"}; PastAnswerMatches(d, wrong, want) || MatchingFields(wrong, want) != 0 {
		t.Fatal("a different answer was accepted")
	}
}

func TestAnswersComparedAsTextAndNumbers(t *testing.T) {
	for _, tt := range []struct {
		got, want string
		same      bool
	}{{"a+b;c", "a+b; c", true}, {" red  shoe ", "red shoe", true}, {"1 2", "12", false}, {"a b", "ab", false}} {
		if sameText(tt.got, tt.want) != tt.same {
			t.Errorf("%q and %q: want same %v", tt.got, tt.want, tt.same)
		}
	}
	d := model.Domain{AnswerFields: []model.AnswerField{{Name: "units", Type: "number"}}}
	for _, tt := range []struct {
		got, want any
		near      float64
	}{{90.0, 100.0, 0.9}, {"100", 100.0, 1}, {500.0, 100.0, 0}, {0.0, 0.0, 1}, {3.0, 0.0, 0}, {"NaN", 100.0, 0}, {"many", 100.0, 0}, {nil, 100.0, 0}} {
		if near, _ := Closeness(d, map[string]any{"units": tt.got}, tt.want); near != tt.near {
			t.Errorf("%v for %v: %v", tt.got, tt.want, near)
		}
	}
}

func TestDraftKeepsOnlyGrantedTools(t *testing.T) {
	_, err := parseStewardDraft(map[string]any{"tools": []any{"forecast_tsfm"}, "agents": []any{
		map[string]any{"id": "a", "role": "a", "prompt": "Forecast.", "tools": []any{"forecast_tsfm"}}}}, 3, []string{"forecast_series"})
	if err == nil {
		t.Fatal("a tool the steward may not grant should be refused")
	}
}

func TestDraftKeepsInvestigationGrants(t *testing.T) {
	grants := []string{"query_sql", "run_script", "compare_records", "score_anomalies", "detect_changepoints", "discover_causal_graph", "localize_multidim_rca"}
	draft, err := parseStewardDraft(map[string]any{
		"skill": "Investigate.", "tools": grants,
		"agents": []any{map[string]any{"id": "scout", "role": "scout", "prompt": "Look.", "tools": grants}},
	}, 3, grants)
	if err != nil {
		t.Fatal(err)
	}
	if len(draft.Tools) != len(grants) || len(draft.Agents) != 1 || len(draft.Agents[0].Tools) != len(grants) {
		t.Fatalf("investigation grants were lost: %+v", draft)
	}
}
