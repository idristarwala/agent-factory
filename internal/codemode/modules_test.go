package codemode_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
)

func evalResult(t *testing.T, expr string) any {
	t.Helper()
	got, err := codemode.Run(context.Background(), "result = "+expr, nil, nil, codemode.Limits{})
	if err != nil {
		t.Fatalf("%s: %v", expr, err)
	}
	return got.Value
}

func TestPureModules(t *testing.T) {
	list := func(v ...any) []any { return v }
	cases := map[string]any{
		`math.log(math.e)`:     1.0,
		`math.log(8, 2)`:       3.0,
		`math.exp(0)`:          1.0,
		`math.sqrt(9)`:         3.0,
		`math.pow(2, 10)`:      1024.0,
		`math.floor(-1.5)`:     int64(-2),
		`math.ceil(1.2)`:       int64(2),
		`math.abs(-3)`:         int64(3),
		`math.abs(-2.5)`:       2.5,
		`math.round(2.5)`:      int64(2),
		`math.round(2.675, 2)`: 2.67,
		`time.days_between("2026-02-27", "2026-03-02")`:                     3.0,
		`time.days_between("2026-01-01T00:00:00Z", "2026-01-01T12:00:00Z")`: 0.5,
		`time.days_between("1500-01-01", "2026-01-01") > 192000`:            true,
		`time.add_days("2026-12-31", 1)`:                                    "2027-01-01",
		`time.day_of_week("2027-01-02")`:                                    int64(5),
		`time.week_of_year("2027-01-02")`:                                   int64(53),
		`time.parse_time("03/04/2026", "%d/%m/%Y")["date"]`:                 "2026-04-03",
		`time.day_of_week(time.parse_time("2027-01-02 08:30"))`:             int64(5),
		`json.decode("{\"a\": [1, 2.5, null, true]}")`:                      map[string]any{"a": list(int64(1), 2.5, nil, true)},
		`json.decode("9007199254740993")`:                                   int64(9007199254740993),
		`json.encode({"b": [1, None], "a": "x"})`:                           `{"a":"x","b":[1,null]}`,
		`re.match("([A-Z]+)-(\\d+)", "AB-12 x")["groups"]`:                  list("AB", "12"),
		`re.match("b", "ab")`:                                               nil,
		`re.match("a|b", "xb")`:                                             nil,
		`re.search("b", "ab")["start"]`:                                     int64(1),
		`re.findall("\\d+", "a1 b22")`:                                      list("1", "22"),
		`re.findall("(\\w)=(\\w)?", "a=b c=")`:                              list(list("a", "b"), list("c", nil)),
		`re.sub("(\\d+)", "<\\1$1>", "a1b2")`:                               "a<1$1>b<2$1>",
		`re.findall("^a", "aaa")`:                                           list("a"),
	}
	for expr, want := range cases {
		if got := evalResult(t, expr); !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v", expr, got, want)
		}
	}
}

func TestPureModulesReturnErrorsForBadInput(t *testing.T) {
	for _, expr := range []string{
		`math.log(0)`, `math.log(2, 1)`, `math.sqrt(-1)`, `math.exp(1e9)`, `math.pow(0, -1)`, `math.floor("x")`, `math.round(1.5, 99)`,
		`time.parse_time("not a date")`, `time.parse_time("2026-02-30")`, `time.parse_time("03/04/2026")`, `time.parse_time("2026", "%Q")`,
		`time.days_between("2026-01-01", None)`, `time.add_days("2026-01-01", 99999999)`, `time.now()`,
		`json.decode("{")`, `json.decode("1 2")`, `json.encode(float("nan"))`, `json.decode("[" * 5000 + "]" * 5000)`,
		`re.match("(", "a")`, `re.match("a)(b", "ab")`, `re.search("(?=a)", "a")`, `re.sub("a", "\\1", "a")`,
		`re.search("((a{100}){100}){100}", "a")`, `re.search("a" * 600, "a")`,
	} {
		if got, err := codemode.Run(context.Background(), "result = "+expr, nil, nil, codemode.Limits{}); err == nil {
			t.Errorf("%s returned %#v, want an error", expr, got.Value)
		}
	}
}

func TestPureModulesChargeBudgets(t *testing.T) {
	steps := codemode.Limits{MaxSteps: 2000, MemoryMB: 32}
	memory := codemode.Limits{MaxSteps: 5000000, MemoryMB: 1}
	cases := map[string]struct {
		script string
		limits codemode.Limits
		want   string
	}{
		"regex steps":    {`result = re.search("(a|b)*c", "ab" * 50000)`, steps, "steps"},
		"findall steps":  {`result = re.findall("a*b|a", "a" * 2000)`, steps, "steps"},
		"json steps":     {`result = json.decode("[" + "1," * 200000 + "1]")`, steps, "steps"},
		"sub memory":     {`result = len(re.sub("a", "b" * 2000, "a" * 1000))`, memory, "allocation cap"},
		"json memory":    {`result = len(json.decode("[" + "1," * 200000 + "1]"))`, memory, "allocation cap"},
		"encode memory":  {"row = 'abcdefgh' * 1000\nrows = []\nfor i in range(100):\n    rows += [row]\nresult = len(json.encode(rows + rows))", memory, "cap"},
		"oversized text": {`result = re.search("a", "b" * 1000000 + "b" * 1000000)`, codemode.Limits{MaxSteps: 5000000, MemoryMB: 32}, "exceeds"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := codemode.Run(context.Background(), tc.script, nil, nil, tc.limits)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err=%v, want %q", err, tc.want)
			}
		})
	}
}

func TestCallIsAvailableWithVars(t *testing.T) {
	host := func(_ string, args map[string]any) (any, error) { return args["id"], nil }
	vars := map[string]any{"records": []any{map[string]any{"id": "r1"}}}
	script := `result = call("lookup", {"id": records[0]["id"]})`
	got, err := codemode.RunWithVars(context.Background(), script, vars, []string{"lookup"}, host, codemode.Limits{})
	if err != nil || got.Value != "r1" || len(got.Calls) != 1 {
		t.Fatalf("got=%#v err=%v", got, err)
	}
	if _, err := codemode.RunWithVars(context.Background(), script, vars, nil, host, codemode.Limits{}); err == nil {
		t.Fatal("call must be missing when no tool is allowed")
	}
	if _, err := codemode.RunWithVars(context.Background(), script, vars, []string{"lookup"}, nil, codemode.Limits{}); err == nil {
		t.Fatal("call must be missing without a host")
	}
}

func TestSelfContainingAndExpandingValuesAreRefused(t *testing.T) {
	host := func(string, map[string]any) (any, error) { return nil, nil }
	nested := "a = []\nfor i in range(1000):\n    a = [a]\n"
	doubled := "a = [1]\nfor i in range(60):\n    a = [a, a]\n"
	for name, script := range map[string]string{
		"list":       "a = []\na.append(a)\nresult = a",
		"dict":       "d = {}\nd[\"d\"] = d\nresult = d",
		"indirect":   "a = []\nb = {\"a\": a}\na.append((b,))\nresult = a",
		"not result": "a = []\na.append(a)\nb = 1",
		"call args":  "a = {}\na[\"a\"] = a\nresult = call(\"lookup\", a)",
		"group_by":   "a = []\na.append(a)\nresult = stats.group_by([{\"k\": a}], \"k\")",
		"json":       "a = []\na.append(a)\nresult = json.encode(a)",
		"deep":       nested + "result = a",
		"doubled":    doubled + "result = a",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := codemode.Run(context.Background(), script, []string{"lookup"}, host, codemode.Limits{}); err == nil {
				t.Fatal("want an error")
			}
		})
	}
	if _, err := codemode.EvalPure(context.Background(), "a = []\na.append(a)\nresult = 1", nil, codemode.Limits{}); err == nil {
		t.Fatal("EvalPure must refuse a cyclic global")
	}
	got, err := codemode.Run(context.Background(), "a = [1]\nresult = [a, a]", nil, nil, codemode.Limits{})
	if err != nil || !reflect.DeepEqual(got.Value, []any{[]any{int64(1)}, []any{int64(1)}}) {
		t.Fatalf("a shared list is not a cycle: %#v %v", got.Value, err)
	}
}

func TestJSONBatchHonorsTimeoutAndMemory(t *testing.T) {
	batch := `[{"tool":"t"},{"tool":"t"},{"tool":"t"},{"tool":"t"}]`
	calls := 0
	slow := func(string, map[string]any) (any, error) {
		calls++
		time.Sleep(30 * time.Millisecond)
		return 1, nil
	}
	_, err := codemode.Run(context.Background(), batch, []string{"t"}, slow, codemode.Limits{Timeout: 20 * time.Millisecond})
	if !errors.Is(err, context.DeadlineExceeded) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
	calls = 0
	big := func(string, map[string]any) (any, error) {
		calls++
		return strings.Repeat("x", 600<<10), nil
	}
	_, err = codemode.Run(context.Background(), batch, []string{"t"}, big, codemode.Limits{MemoryMB: 1})
	if err == nil || !strings.Contains(err.Error(), "allocation cap") || calls != 2 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}

func TestHelperReturnsDoNotHideTheResult(t *testing.T) {
	helper := "def double(x):\n    return x * 2\n"
	for name, script := range map[string]string{
		"result":      helper + "result = double(21)",
		"one global":  helper + "answer = double(21)",
		"returned":    helper + "return double(21)",
		"conditional": helper + "if double(1) == 2:\n    return 42\nreturn 0",
	} {
		t.Run(name, func(t *testing.T) {
			got, err := codemode.Run(context.Background(), script, nil, nil, codemode.Limits{})
			if err != nil || got.Value != int64(42) {
				t.Fatalf("value=%#v err=%v", got.Value, err)
			}
		})
	}
}
