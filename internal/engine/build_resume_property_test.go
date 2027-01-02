package engine_test

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const callUSD = 0.01

// interrupter stops a build at a chosen model call.
type interrupter struct {
	mu    sync.Mutex
	calls int
	at    int
	stop  func()
}

func (i *interrupter) arm(at int, stop func()) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.at, i.stop = i.calls+at, stop
}

func (i *interrupter) seen() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.calls
}

// onCall counts a request and stops the build when it is the chosen one. The
// call is still answered, because a model does not know that its caller is gone.
func (i *interrupter) onCall() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.calls++
	if i.stop != nil && i.calls == i.at {
		i.stop()
	}
}

// resumeModel answers the same request the same way every time, so an
// interrupted build can be compared with one that ran through. Its first design
// has the wrong limit, and its second one is right.
func resumeModel(calls *interrupter) *swarmModel {
	wrong := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	right := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)
	// A call that is cut off is counted at the most it can have used. At the price of
	// this model that is less than callUSD.
	m := &swarmModel{cost: callUSD, check: sizeCheck, model: "gpt-4.1-nano", onCall: calls.onCall}
	m.readRule = func(string) string { return reading("Weigh every parcel first.", "answers", "none") }
	m.whileDesigning = func() {
		// With a rule in force the model reads its limit from here, not from the design.
		m.designs, m.soloLimit, m.teamLimit = []string{wrong}, 80, 80
		if strings.Contains(m.briefs[len(m.briefs)-1], "previous_design") {
			m.designs, m.soloLimit, m.teamLimit = []string{right}, 50, 50
		}
	}
	return m
}

// resumeCases covers both sides of each limit. Three of the past answers are wrong.
func resumeCases(t *testing.T) []engine.LabeledCase {
	t.Helper()
	var cases []engine.LabeledCase
	for i, item := range parcels(t) {
		if i%2 == 0 {
			cases = append(cases, item)
		}
	}
	for i := range cases {
		if size := cases[i].Input["size"]; size == 5.0 || size == 45.0 || size == 93.0 {
			cases[i].Expected = map[any]any{"small": "big", "big": "small"}[cases[i].Expected]
		}
	}
	return cases
}

// buildOutcome is what has to be the same however often a build was stopped.
type buildOutcome struct {
	Status, Single, Team, Agents, Rules, Checks, Skill string
	TeamKept                                           bool
	Rounds, Domains                                    int
}

func outcomeOf(t *testing.T, f *engine.Factory, build model.SwarmBuild) buildOutcome {
	t.Helper()
	score := func(s *model.SwarmScore) string {
		if s == nil {
			return "none"
		}
		return fmt.Sprintf("%d of %d", s.Correct, s.Total)
	}
	out := buildOutcome{Status: string(build.Status), Single: score(build.Single), Team: score(build.Team), TeamKept: build.TeamKept}
	for _, agent := range build.Agents {
		out.Agents += agent.ID + ": " + agent.Prompt + "\n"
	}
	for _, check := range build.AnswerChecks {
		out.Checks += fmt.Sprintf("%v is %v %s\n", check.Recorded, check.Answer, check.Status)
	}
	for _, round := range build.Rounds {
		if round.Practice != nil {
			out.Rounds++
		}
	}
	rules, err := f.ListRules(build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range rules {
		out.Rules += fmt.Sprintf("%s %s\n", rule.Statement, rule.State)
	}
	domains, err := f.ListDomains()
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range domains {
		if strings.HasPrefix(d.ID, build.DomainID) {
			out.Domains++
			out.Skill = d.Skill
		}
	}
	return out
}

// stop ends a run at a model call, counted from the start of that run. A
// cancelled run still saves its state, and a killed process does not.
type stop struct {
	call   int
	killed bool
}

// stoppedBuild runs one build and resumes it after each stop.
func stoppedBuild(t *testing.T, dsn string, stops []stop) (buildOutcome, float64, int) {
	t.Helper()
	calls := &interrupter{}
	m := resumeModel(calls)
	f := stewardFactoryAt(t, m, dsn)
	now := clock.NewFrozen()
	open := func() *engine.Factory {
		f, err := engine.Open(dsn, providers.SelectFromEnv(), now)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	_ = f.Close()
	f = open()
	defer func() { _ = f.Close() }()
	in := engine.BuildSwarmInput{
		Goal: "Sort parcels", DomainID: "resume-" + strings.ReplaceAll(strings.ToLower(ids.New("p")), "_", "-"), Cases: resumeCases(t),
		Rules: []string{"Weigh every parcel first."}, MaxRounds: 2, SpendingLimit: 50,
	}
	var build model.SwarmBuild
	spent := 0.0
	for n := 0; ; n++ {
		ctx, cancel := context.WithCancel(context.Background())
		killed := false
		if n < len(stops) {
			killed = stops[n].killed
			running := f
			calls.arm(stops[n].call, func() {
				if killed {
					_ = running.Close() // nothing is saved any more
				}
				cancel()
			})
		} else {
			calls.arm(math.MaxInt32, nil)
		}
		var err error
		if build.ID == "" {
			build, err = f.BuildSwarm(ctx, in)
		} else {
			build, err = f.ResumeSwarmBuild(ctx, build.ID, "local", 50)
		}
		stopped := ctx.Err() != nil
		cancel()
		if !stopped {
			if err != nil {
				t.Fatalf("run %d: %v", n+1, err)
			}
			break
		}
		if killed {
			f = open()
			now.Advance(time.Minute) // the dead process's lease runs out
			builds, err := f.ListSwarmBuilds("")
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, b := range builds {
				if b.ID == build.ID {
					build, found = b, true
				}
			}
			if !found {
				t.Fatalf("run %d: the killed build left no record", n+1)
			}
		} else if err != nil {
			t.Fatalf("run %d: %v", n+1, err)
		}
		if build.CostUSD < spent-1e-9 {
			t.Fatalf("run %d: the build forgot spending: %v, before %v", n+1, build.CostUSD, spent)
		}
		spent = build.CostUSD
		if !build.CanResume {
			t.Fatalf("run %d cannot be resumed: %s %s", n+1, build.Status, build.Reason)
		}
	}
	if build.Status != model.SwarmBuildReady || build.Single == nil {
		t.Fatalf("the build did not finish: %s: %s", build.Status, build.Reason)
	}
	if build.CostUSD > float64(calls.seen())*callUSD+1e-9 {
		t.Fatalf("the build cost %v for %d calls", build.CostUSD, calls.seen())
	}
	budget, err := f.BudgetSnapshot(build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(budget["committed"]-build.CostUSD) > 1e-6 {
		t.Fatalf("the domain was charged %v for a build that cost %v", budget["committed"], build.CostUSD)
	}
	return outcomeOf(t, f, build), build.CostUSD, calls.seen()
}

// FuzzBuildResume stops a build up to three times and resumes it, and compares
// the result with a build that ran through. Each stop takes three bytes: two
// for the model call, and one that says whether the process is killed.
func FuzzBuildResume(f *testing.F) {
	add := func(stops ...stop) {
		var input []byte
		for _, s := range stops {
			kind := byte(0)
			if s.killed {
				kind = 1
			}
			input = append(input, byte(s.call>>8), byte(s.call), kind)
		}
		f.Add(input)
	}
	// Stopped while past answers are checked, in practice and in the final test.
	// The resumed build used to skip those checks.
	add(stop{call: 72}, stop{call: 35, killed: true})
	add(stop{call: 189}, stop{call: 174}, stop{call: 152})
	add(stop{call: 121, killed: true}, stop{call: 113})
	type whole struct {
		outcome buildOutcome
		cost    float64
		calls   int
	}
	databases, through := fuzzDatabases(f), map[string]whole{}
	f.Fuzz(func(t *testing.T, input []byte) {
		for _, dsn := range databases {
			want, ok := through[dsn]
			if !ok {
				want.outcome, want.cost, want.calls = stoppedBuild(t, dsn, nil)
				if want.outcome.Rounds != 2 || want.outcome.Checks == "" {
					t.Fatalf("the model should need two designs and find wrong past answers: %+v", want.outcome)
				}
				through[dsn] = want
			}
			var stops []stop
			for i := 0; i+2 < len(input) && len(stops) < 3; i += 3 {
				call := int(input[i])<<8 | int(input[i+1])
				stops = append(stops, stop{1 + (call+want.calls-1)%want.calls, input[i+2]%2 == 1})
			}
			got, cost, _ := stoppedBuild(t, dsn, stops)
			if got != want.outcome {
				t.Fatalf("stopped at %+v\ngot  %+v\nwant %+v", stops, got, want.outcome)
			}
			// A call that is cut off can cost less than one that was answered.
			if cost < want.cost-float64(len(stops))*callUSD-1e-9 {
				t.Fatalf("stopped at %+v: cost %v, and %v without a stop", stops, cost, want.cost)
			}
		}
	})
}
