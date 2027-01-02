package discovery

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// causeTurns is how many turns an agent gets to explain what it found.
const causeTurns = 3

// maxCause is how long a finding may be once it also says why.
const maxCause = 600

// explain gives the agent a few turns to find out why each supported finding
// happens. While it tests, it is busy proving that something is wrong, and tends to
// stop at the symptom. A cause often lies in another table. New findings go through
// the same tests as all others, and why the run stopped does not change.
func (x *exploration) explain(ctx context.Context) {
	if x.plan.StopReason == StopProviderError || !x.numberFindings() {
		return
	}
	x.testing, x.explaining, x.lastErr = true, true, nil
	x.turnsEnd = x.plan.Turns + causeTurns
	for turn := x.plan.Turns + 1; turn <= x.turnsEnd; turn++ {
		if stopped, _ := x.req.Budget.Stopped(); stopped || ctx.Err() != nil {
			return
		}
		resp, spend, err := x.ask(ctx, turn)
		if err != nil {
			return
		}
		x.plan.Turns = turn
		did := x.turn(ctx, turn, resp, spend)
		x.numberFindings()
		if did.looked == 0 && did.tested == 0 && did.err == nil {
			return
		}
	}
}

// numberFindings gives every supported finding with a statement an id, so that the
// agent can name it. It reports whether there is one.
func (x *exploration) numberFindings() bool {
	named := false
	for i := range x.ledger.entries {
		entry := &x.ledger.entries[i]
		if entry.Status != ledgerSupported || x.supportedBy(*entry) < 0 {
			continue
		}
		named = true
		if entry.ID == "" {
			x.ledger.opened++
			entry.ID = fmt.Sprintf("H%d", x.ledger.opened)
		}
	}
	return named
}

func (x *exploration) supportedBy(entry discoveryLedgerEntry) int {
	for i, hit := range x.supported {
		if hit.Statement != "" && sameSlice(hit.Slice, entry.Slice) && hit.Mechanism == entry.Mechanism && hit.Measure == entry.Measure && hit.PValue == entry.PValue {
			return i
		}
	}
	return -1
}

// addCauses takes over what the agent says about the cause of a finding, when it
// names the query that shows it. The tested numbers stay as they are.
func (x *exploration) addCauses(raw any, turn int) (int, error) {
	taken, errs := 0, []error{}
	for _, row := range hypothesisRows(raw) {
		id, statement := asString(row["id"]), clipDiscoveryText(asString(row["statement"]), maxCause)
		for i := range x.ledger.entries {
			entry := &x.ledger.entries[i]
			if entry.Status != ledgerSupported || !strings.EqualFold(entry.ID, id) || statement == "" {
				continue
			}
			at := x.supportedBy(*entry)
			if at < 0 {
				continue
			}
			if !x.ranQuery(asString(row["query"])) {
				errs = append(errs, fmt.Errorf("the cause of %s was not taken over: give the query that shows it, exactly as you ran it", entry.ID))
				continue
			}
			x.supported[at].Statement, entry.Hypothesis, entry.Round = statement, statement, turn
			taken++
		}
	}
	return taken, errors.Join(errs...)
}
