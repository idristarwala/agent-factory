package discovery

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func slow(slice map[string]any) Pattern {
	return Pattern{Mechanism: "slow", Measure: "delay", Slice: slice, PValue: 0.001, Effect: 4, Support: 20}
}

func states(node model.HypothesisNode) string {
	out := []string{}
	for _, step := range node.Lineage {
		out = append(out, step.State+":"+step.Actor)
	}
	return strings.Join(out, " ")
}

func TestTreeRecordsLineageAndKeepsTheEvidenceAgainstAnIdea(t *testing.T) {
	tree := &HypothesisTree{}
	broad, fresh := tree.Propose("suppliers are slow", "", "delay", map[string]any{"supplier": "s2"}, ActorCritic, "", 1)
	if !fresh {
		t.Fatal("the idea is new")
	}
	// Testing the proposal keeps its node and its history.
	if id, fresh := tree.Found(slow(map[string]any{"supplier": "s2"}), "region=west", []string{"orders"}, 1); id != broad || !fresh {
		t.Fatalf("the tested idea got a second node: %s", id)
	}
	narrow, _ := tree.Found(slow(map[string]any{"supplier": "s2", "lane": "l1"}), "region=west", nil, 2)
	parent, _ := tree.Node(broad)
	child, _ := tree.Node(narrow)
	if len(child.ParentIDs) != 1 || child.ParentIDs[0] != broad || len(parent.ChildIDs) != 1 || parent.ChildIDs[0] != narrow {
		t.Fatalf("parent %v child %v", parent.ChildIDs, child.ParentIDs)
	}
	tree.Falsify(narrow, model.HypothesisEvidence{Round: 2, Actor: ActorFalsifier, Model: "m", Reason: "one order causes it", Query: "SELECT 1", Result: "1 rows"})
	tree.Confirm(broad, "held later", 2)
	// What is settled stays settled.
	tree.Confirm(narrow, "no", 3)
	tree.Rule(narrow, model.RulingPromote, model.HypothesisEvidence{Reason: "no"})

	raw, _ := json.Marshal(tree.Nodes)
	var back []model.HypothesisNode
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	tree = &HypothesisTree{Nodes: back}
	parent, _ = tree.Node(broad)
	child, _ = tree.Node(narrow)
	if got := states(parent); got != "proposed:critic tested:engine_checks confirmed:holdout" {
		t.Fatal(got)
	}
	if got := states(child); got != "proposed:explorer tested:engine_checks falsified:falsifier" {
		t.Fatal(got)
	}
	if last := child.Evidence[len(child.Evidence)-1]; last.Kind != "falsification" || last.Query != "SELECT 1" || last.Result != "1 rows" || last.Model != "m" {
		t.Fatalf("the evidence is gone: %#v", child.Evidence)
	}
}

func TestTreeKeepsOneNodeForOneIdea(t *testing.T) {
	tree := &HypothesisTree{}
	id, _ := tree.Found(slow(map[string]any{"supplier": "s2", "n": 1}), "west", nil, 1)
	again, fresh := tree.Found(slow(map[string]any{"n": 1.0, "supplier": "s2"}), "east", nil, 2)
	node, _ := tree.Node(id)
	if fresh || again != id || len(tree.Nodes) != 1 || len(node.Repeats) != 1 || node.Repeats[0].Partition != "east" || len(node.Partitions) != 2 {
		t.Fatalf("%s %s %#v", id, again, tree.Nodes)
	}

	// The engine's rejection on one part of the data does not bind the others.
	lane := slow(map[string]any{"lane": "l1"})
	tree.Rejected(lane, "west", "west", []string{"chance"}, 1)
	has := func(scope string) bool {
		for _, idea := range tree.Settled(scope) {
			if idea.Slice["lane"] == "l1" {
				return true
			}
		}
		return false
	}
	if !has("west") || has("east") {
		t.Fatal("a rejection counts only where it was made")
	}
	id, fresh = tree.Found(lane, "east", nil, 2)
	node, _ = tree.Node(id)
	if !fresh || node.State != model.HypothesisNodeTested || !has("west") {
		t.Fatalf("%#v", node)
	}
	if got := states(node); got != "proposed:explorer tested:engine_checks falsified:engine_checks tested:engine_checks" {
		t.Fatal(got)
	}
}

func TestTreeJoinsOnlyFindingsFromDifferentPlaces(t *testing.T) {
	tree := &HypothesisTree{}
	west, _ := tree.Found(slow(map[string]any{"region": "west", "supplier": "s2"}), "west", nil, 1)
	east, _ := tree.Found(slow(map[string]any{"region": "east", "supplier": "s2"}), "east", nil, 1)
	other, _ := tree.Found(slow(map[string]any{"region": "west", "supplier": "s3"}), "west", nil, 1)
	returns := Pattern{Mechanism: "more_returns", Measure: "returned", Slice: map[string]any{"item": "i9"}}
	table, _ := tree.Found(returns, "west", []string{"returns"}, 1)
	orders, _ := tree.Found(slow(map[string]any{"item": "i9"}), "west", []string{"orders"}, 1)

	for _, ids := range [][]string{{west}, {west, west}, {west, "T99"}, {west, other}} {
		if _, err := tree.Join(ids, "x", ActorCritic, 1); err == nil {
			t.Fatalf("joined %v", ids)
		}
	}
	id, err := tree.Join([]string{west, east}, "supplier s2 is late everywhere", ActorCritic, 1)
	node, _ := tree.Node(id)
	if err != nil || !node.Joined || fmt.Sprint(node.Slice) != "map[supplier:s2]" || len(node.ChildIDs) != 2 || len(node.Partitions) != 2 {
		t.Fatalf("%v %#v", err, node)
	}
	child, _ := tree.Node(west)
	if len(child.ParentIDs) != 1 || child.ParentIDs[0] != id {
		t.Fatalf("the finding does not know what explains it: %#v", child.ParentIDs)
	}
	if again, _ := tree.Join([]string{east, west}, "same", ActorCritic, 2); again != id {
		t.Fatal("joined twice")
	}
	across, err := tree.Join([]string{table, orders}, "item i9 arrives late and comes back", ActorCritic, 1)
	node, _ = tree.Node(across)
	if err != nil || len(node.Slice) != 0 || len(node.Tables) != 2 {
		t.Fatalf("%v %#v", err, node)
	}

	tree.Confirm(table, "", 2)
	tree.Confirm(orders, "", 2)
	tree.Confirm(west, "", 2)
	tree.Rule(across, model.RulingPromote, model.HypothesisEvidence{Reason: "one item"})
	tree.Rule(id, model.RulingPromote, model.HypothesisEvidence{Reason: "one supplier"})
	tree.ConfirmJoined(2)
	done, _ := tree.Node(across)
	open, _ := tree.Node(id)
	if done.State != model.HypothesisNodeConfirmed || open.State != model.HypothesisNodeTested {
		t.Fatalf("%s %s", done.State, open.State)
	}
}

func TestTreeSummaryStaysWithinItsLimit(t *testing.T) {
	tree := &HypothesisTree{}
	for i := 0; i < 300; i++ {
		hit := slow(map[string]any{"supplier": fmt.Sprint("s", i)})
		hit.Statement = strings.Repeat("é long words ", 40)
		if i%3 == 0 {
			tree.Rejected(hit, "west", "west", []string{"chance"}, i)
			continue
		}
		tree.Found(hit, "west", nil, i)
	}
	for _, limit := range []int{100, 500, 3000} {
		view := tree.Summary(limit)
		raw, _ := json.Marshal(view)
		if got := estimateTextTokens(string(raw)); got > limit {
			t.Fatalf("%d tokens for a limit of %d", got, limit)
		}
		if len(view["ideas"].([]string))+view["left_out"].(int) != 300 {
			t.Fatal("what was left out is not counted")
		}
	}
}
