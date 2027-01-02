package engine_test

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

// fuzzDatabases returns the databases that fuzz inputs run on. Every input uses
// records of its own, so they share a database and only the first one creates it.
func fuzzDatabases(t testing.TB) []string {
	out := []string{filepath.Join(t.TempDir(), "fuzz.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

// busyTarget does not recognize a repeated send, so a second send is a second
// effect. It runs another step while an action is being sent, at a chosen moment.
type busyTarget struct {
	*target.Fake
	afterRead, beforeSend, afterSend func()
	sends                            int
}

func once(step *func()) {
	if run := *step; run != nil {
		*step = nil
		run()
	}
}

func (b *busyTarget) ReadState() (map[string]any, error) {
	state, err := b.Fake.ReadState()
	once(&b.afterRead)
	return state, err
}

func (b *busyTarget) Send(key string, content, reliedOn map[string]any) target.SendResult {
	b.sends++
	once(&b.beforeSend)
	result := b.Fake.Send(key, content, reliedOn)
	once(&b.afterSend)
	return result
}

const (
	opAuthorize = iota
	opExecute
	opWithdraw
	opRecover
	opSettle
	opLoseReply
	opRefuse
	opWait
	opCrash
	opReplace // approve again, then withdraw
	opCount
)

const (
	duringRead = iota
	duringSend
	duringReply
	momentCount
)

// step packs one operation for a fuzz input. other is what happens in the second
// process while an execute runs, at the given moment.
func step(op, other, moment int) []byte { return []byte{byte(op), byte(other + opCount*moment)} }

func steps(all ...[]byte) []byte {
	var out []byte
	for _, one := range all {
		out = append(out, one...)
	}
	return out
}

// FuzzAuthorization runs any sequence of approvals, sends, withdrawals, lost
// replies, crashes, restarts and settlements in two processes that share one
// database. Whatever the order:
//
//   - the change reaches the target at most once;
//   - each send used up an approval of its own;
//   - an action that was reported as withdrawn is not sent afterwards;
//   - the record never says "not sent" about a change that happened.
func FuzzAuthorization(f *testing.F) {
	plain := func(op int) []byte { return step(op, opCrash, duringRead) }
	during := func(other, moment int) []byte { return step(opExecute, other, moment) }
	f.Add(steps(plain(opExecute), plain(opAuthorize), plain(opExecute), plain(opExecute), plain(opAuthorize), plain(opExecute)))
	// Withdrawn while the sender is still checking, also after a second approval.
	f.Add(steps(plain(opAuthorize), during(opWithdraw, duringRead), plain(opExecute)))
	f.Add(steps(plain(opAuthorize), during(opAuthorize, duringRead), plain(opExecute), plain(opWithdraw)))
	f.Add(steps(plain(opAuthorize), during(opReplace, duringRead), plain(opExecute)))
	// Two processes send the same approval.
	f.Add(steps(plain(opAuthorize), during(opExecute, duringRead), plain(opExecute)))
	// Withdrawn, approved again or recovered while the send is under way.
	f.Add(steps(plain(opAuthorize), during(opWithdraw, duringSend), plain(opAuthorize), plain(opExecute)))
	f.Add(steps(plain(opAuthorize), during(opAuthorize, duringSend), plain(opExecute)))
	f.Add(steps(plain(opAuthorize), during(opRecover, duringReply), plain(opAuthorize), plain(opExecute), plain(opSettle)))
	// The reply is lost, then recovery and settlement must not send again.
	f.Add(steps(plain(opAuthorize), plain(opLoseReply), plain(opExecute), plain(opRecover), plain(opAuthorize), plain(opExecute), plain(opWait), plain(opSettle), plain(opAuthorize), plain(opExecute)))
	// The process dies before and after the change reached the target.
	f.Add(steps(plain(opAuthorize), during(opCrash, duringReply), plain(opExecute), plain(opRecover), plain(opExecute), plain(opWait), plain(opSettle), plain(opAuthorize), plain(opExecute)))
	f.Add(steps(plain(opAuthorize), during(opCrash, duringSend), plain(opAuthorize), plain(opRecover), plain(opWait), plain(opSettle), plain(opAuthorize), plain(opExecute)))
	// The target refuses, which is proof, so a new approval may send.
	f.Add(steps(plain(opAuthorize), plain(opRefuse), plain(opExecute), plain(opExecute), plain(opAuthorize), plain(opExecute)))
	databases := fuzzDatabases(f)
	f.Fuzz(func(t *testing.T, input []byte) {
		if len(input) > 40 {
			input = input[:40]
		}
		for _, dsn := range databases {
			checkAuthorization(t, dsn, input)
		}
	})
}

type crash struct{}

func checkAuthorization(t *testing.T, dsn string, input []byte) {
	t.Helper()
	now := clock.NewFrozen()
	tgt := &busyTarget{Fake: target.NewFake()}
	tgt.Caps.RemembersKey = false
	var process [2]*engine.Factory
	for i := range process {
		f, err := engine.Open(dsn, offline(), now)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		f.RegisterTarget("busy", tgt)
		process[i] = f
	}
	action, preview := previewedAction(t, process[0], tgt.Fake, "busy")

	approvals, withdrawn := 0, false
	var run func(f *engine.Factory, op int)
	run = func(f *engine.Factory, op int) {
		switch op {
		case opAuthorize:
			if _, err := f.Authorize(preview.ID, owner().ID, 1, "", ""); err == nil {
				approvals++
				withdrawn = false
			}
		case opExecute:
			sends := tgt.sends
			_, _ = f.Execute(action.ID, nil)
			if withdrawn && tgt.sends > sends {
				t.Fatal("an action was sent after its withdrawal was confirmed")
			}
		case opWithdraw:
			if f.WithdrawAction(action.ID)["void"] == true {
				withdrawn = true
				if tgt.EffectCount() > 0 {
					t.Fatal("a change that already happened was reported as withdrawn")
				}
			}
		case opReplace:
			run(f, opAuthorize)
			run(f, opWithdraw)
		case opRecover:
			if err := f.Recover(); err != nil {
				t.Fatal(err)
			}
		case opSettle:
			_, _ = f.Settle(action.ID, nil)
		case opLoseReply:
			tgt.LoseNextReply = true
		case opRefuse:
			tgt.RefuseNext = true
		case opWait:
			now.Advance(10 * time.Second)
		}
	}
	for i := 0; i+1 < len(input); i += 2 {
		op, other, moment := int(input[i])%opCount, int(input[i+1])%opCount, int(input[i+1])/opCount%momentCount
		tgt.afterRead, tgt.beforeSend, tgt.afterSend = nil, nil, nil
		if op == opExecute {
			during := func() {
				switch other {
				case opCrash:
					panic(crash{})
				case opWait: // a target answers within its longest possible delay
				default:
					run(process[1], other)
				}
			}
			switch moment {
			case duringRead:
				if other != opCrash {
					tgt.afterRead = during
				}
			case duringSend:
				tgt.beforeSend = during
			case duringReply:
				tgt.afterSend = during
			}
		}
		func() {
			defer func() {
				if died := recover(); died != nil {
					if _, ok := died.(crash); !ok {
						panic(died)
					}
				}
			}()
			run(process[i/2%2], op)
		}()
		raw, err := process[0].Store.Get("action", action.ID)
		if err != nil {
			t.Fatal(err)
		}
		state, effects := model.ActionState(fmt.Sprint(raw["state"])), tgt.EffectCount()
		where := fmt.Sprintf("step %d of %v: state=%s effects=%d sends=%d approvals=%d", i/2, input, state, effects, tgt.sends, approvals)
		if effects > 1 {
			t.Fatal("the change was made twice: " + where)
		}
		if tgt.sends > approvals {
			t.Fatal("a send without an approval of its own: " + where)
		}
		switch state {
		case model.ActionConfirmed:
			if effects != 1 {
				t.Fatal("confirmed, but nothing happened: " + where)
			}
		case model.ActionSent, model.ActionUnknown:
		default:
			if effects != 0 {
				t.Fatal("the record says it was not sent: " + where)
			}
		}
	}
}

func previewedAction(t *testing.T, f *engine.Factory, fake *target.Fake, name string) (model.Action, model.Preview) {
	t.Helper()
	d := define(t, f)
	attach(f, d.ID)
	_, prop := proposeChecked(t, f, d, "parcel-1")
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	fake.State = map[string]any{"weight": 2}
	action, preview, err := f.Preview(prop.CaseID, name, map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	return action, preview
}

// Processes send, withdraw and recover the same action at the same time. Either
// it is withdrawn and nothing happens, or it happens once.
func TestConcurrentSendAndWithdraw(t *testing.T) {
	for _, dsn := range fuzzDatabases(t) {
		for round := 0; round < 3; round++ {
			fake := target.NewFake()
			fake.Caps.RemembersKey = false
			var process []*engine.Factory
			for i := 0; i < 6; i++ {
				f, err := engine.Open(dsn, offline(), clock.NewFrozen())
				if err != nil {
					t.Fatal(err)
				}
				f.RegisterTarget("fake", fake)
				process = append(process, f)
			}
			action, preview := previewedAction(t, process[0], fake, "fake")
			if _, err := process[0].Authorize(preview.ID, owner().ID, 1, "", ""); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			withdrawn := false
			var wg sync.WaitGroup
			for i, f := range process {
				wg.Add(1)
				go func() {
					defer wg.Done()
					switch i % 3 {
					case 0:
						_, _ = f.Execute(action.ID, nil)
					case 1:
						if f.WithdrawAction(action.ID)["void"] == true {
							mu.Lock()
							withdrawn = true
							mu.Unlock()
						}
					default:
						_ = f.Recover()
						_, _ = f.Execute(action.ID, nil)
					}
				}()
			}
			wg.Wait()
			raw, err := process[0].Store.Get("action", action.ID)
			for _, f := range process {
				_ = f.Close()
			}
			if err != nil {
				t.Fatal(err)
			}
			effects := fake.EffectCount()
			if effects > 1 || withdrawn == (effects == 1) || withdrawn != (raw["state"] == "void") {
				t.Fatalf("effects=%d withdrawn=%v state=%v", effects, withdrawn, raw["state"])
			}
		}
	}
}

// Several people decide one proposal at the same time, in different processes.
// One decision is stored, and it is the one whose author was told that it counts.
func TestOneDecisionPerProposal(t *testing.T) {
	for _, dsn := range fuzzDatabases(t) {
		var process []*engine.Factory
		for i := 0; i < 5; i++ {
			f, err := engine.Open(dsn, offline(), clock.NewFrozen())
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			process = append(process, f)
		}
		d := define(t, process[0])
		attach(process[0], d.ID)
		_, prop := proposeChecked(t, process[0], d, "parcel-1")
		var mu sync.Mutex
		var wins []string
		var wg sync.WaitGroup
		for i, f := range process {
			wg.Add(1)
			go func() {
				defer wg.Done()
				verdict := []string{"accept", "reject"}[i%2]
				if dec, err := f.Decide(prop.ID, owner().ID, verdict, "checked by hand", ""); err == nil {
					mu.Lock()
					wins = append(wins, dec.ID)
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		stored, err := process[0].Store.Find("decision", "proposal_id", prop.ID)
		if err != nil {
			t.Fatal(err)
		}
		if len(wins) != 1 || len(stored) != 1 || stored[0]["id"] != wins[0] {
			t.Fatalf("wins=%v stored=%v", wins, stored)
		}
		c, err := process[0].Store.Get("case", prop.CaseID)
		if err != nil || c["decision_id"] != wins[0] {
			t.Fatalf("case=%v win=%s err=%v", c, wins[0], err)
		}
	}
}
