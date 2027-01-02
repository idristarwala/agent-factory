package discovery

import (
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	// Who moved an idea from one state to the next.
	ActorEngine    = "engine_checks"
	ActorHoldout   = "holdout"
	ActorExplorer  = "explorer"
	ActorCritic    = "critic"
	ActorFalsifier = "falsifier"
	ActorArbiter   = "arbiter"

	// treeMaxNodes bounds what the engine's own rejections may add. Ideas that
	// passed the engine's checks are always kept.
	treeMaxNodes     = 400
	treeMaxStatement = 300
	treeMaxEvidence  = 24
)

// HypothesisTree is the memory the agents of one investigation share. It holds
// every idea once, where the idea came from, and what was found for and against it.
type HypothesisTree struct {
	Nodes []model.HypothesisNode
}

// SettledIdea is an idea that an agent should not investigate again.
type SettledIdea struct {
	ID         string
	Mechanism  string
	Measure    string
	Slice      map[string]any
	Basis      string
	LevelShift bool
}

// RepeatedIdea is a finding an agent came back with although it was settled.
type RepeatedIdea struct {
	ID      string
	Pattern Pattern
}

func sliceIdentity(slice map[string]any) string {
	keys := make([]string, 0, len(slice))
	for key := range slice {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, strings.ToLower(key)+"="+asString(slice[key]))
	}
	return strings.Join(parts, "\x00")
}

func ideaFingerprint(statement, mechanism, measure, basis string, slice map[string]any) string {
	if len(slice) == 0 {
		// An idea without a slice is known only by its words.
		return EvidenceHash(strings.ToLower(strings.Join(strings.Fields(statement), " ")), nil, "", "")
	}
	return EvidenceHash(sliceIdentity(slice)+"\x01"+basis, nil, strings.ToLower(strings.TrimSpace(mechanism)), strings.ToLower(strings.TrimSpace(measure)))
}

// PatternFingerprint identifies the idea behind a finding.
func PatternFingerprint(hit Pattern) string {
	return ideaFingerprint("", hit.Mechanism, hit.Measure, hit.Basis.identity(), hit.Slice)
}

func patternStatement(hit Pattern) string {
	return clipDiscoveryText(first(hit.Statement, hit.Mechanism+" "+fmt.Sprint(hit.Slice)), treeMaxStatement)
}

func (t *HypothesisTree) index(id string) int {
	for i := range t.Nodes {
		if t.Nodes[i].ID == id {
			return i
		}
	}
	return -1
}

func (t *HypothesisTree) byFingerprint(fp string) int {
	for i := range t.Nodes {
		if t.Nodes[i].Fingerprint == fp {
			return i
		}
	}
	return -1
}

// Node returns a copy of one idea.
func (t *HypothesisTree) Node(id string) (model.HypothesisNode, bool) {
	if i := t.index(id); i >= 0 {
		return t.Nodes[i], true
	}
	return model.HypothesisNode{}, false
}

// NodeFor returns the idea behind a finding.
func (t *HypothesisTree) NodeFor(hit Pattern) (model.HypothesisNode, bool) {
	if i := t.byFingerprint(PatternFingerprint(hit)); i >= 0 {
		return t.Nodes[i], true
	}
	return model.HypothesisNode{}, false
}

func (t *HypothesisTree) add(node model.HypothesisNode, reason string) int {
	node.ID = fmt.Sprintf("T%d", len(t.Nodes)+1)
	node.Lineage = []model.HypothesisStep{{State: model.HypothesisNodeProposed, Round: node.Round, Actor: node.Proposer, Reason: reason}}
	node.State = model.HypothesisNodeProposed
	t.Nodes = append(t.Nodes, node)
	return len(t.Nodes) - 1
}

// link records that child came from parent, or that parent explains child.
func (t *HypothesisTree) link(parent, child string) {
	p, c := t.index(parent), t.index(child)
	if p < 0 || c < 0 || p == c || t.descends(parent, child) {
		return
	}
	t.Nodes[p].ChildIDs = appendNew(t.Nodes[p].ChildIDs, child)
	t.Nodes[c].ParentIDs = appendNew(t.Nodes[c].ParentIDs, parent)
}

// descends reports whether id is below of. A link that closes a circle is refused.
func (t *HypothesisTree) descends(id, of string) bool {
	seen, queue := map[string]bool{}, []string{of}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		if next == id {
			return true
		}
		if i := t.index(next); i >= 0 && !seen[next] {
			seen[next] = true
			queue = append(queue, t.Nodes[i].ChildIDs...)
		}
	}
	return false
}

func appendNew(in []string, v string) []string {
	if v == "" {
		return in
	}
	for _, item := range in {
		if item == v {
			return in
		}
	}
	return append(in, v)
}

func (t *HypothesisTree) move(i int, state string, step model.HypothesisStep) {
	step.State = state
	step.Reason = clipDiscoveryText(step.Reason, treeMaxStatement)
	t.Nodes[i].State = state
	t.Nodes[i].Lineage = append(t.Nodes[i].Lineage, step)
}

func (t *HypothesisTree) note(i int, item model.HypothesisEvidence) {
	item.Reason = clipDiscoveryText(item.Reason, 600)
	item.Query = clipDiscoveryText(item.Query, 1000)
	node := &t.Nodes[i]
	node.Evidence = append(node.Evidence, item)
	if extra := len(node.Evidence) - treeMaxEvidence; extra > 0 {
		node.Evidence = append([]model.HypothesisEvidence{}, node.Evidence[extra:]...)
	}
}

// Propose adds an idea nobody has tested yet. It returns the id, and false when the
// idea was already there.
func (t *HypothesisTree) Propose(statement, mechanism, measure string, slice map[string]any, proposer, parent string, round int) (string, bool) {
	statement = clipDiscoveryText(strings.TrimSpace(statement), treeMaxStatement)
	if statement == "" && !sliceHasValues(slice) {
		return "", false
	}
	if len(slice) > 0 && !sliceHasValues(slice) {
		slice = nil
	}
	if len(slice) > 0 {
		// Any idea about the same slice and measure is the same lead, whatever it
		// is called.
		for _, node := range t.Nodes {
			if sliceIdentity(node.Slice) == sliceIdentity(slice) && (measure == "" || node.Measure == "" || strings.EqualFold(node.Measure, measure)) {
				return node.ID, false
			}
		}
	}
	fp := ideaFingerprint(statement, mechanism, measure, "", slice)
	if i := t.byFingerprint(fp); i >= 0 {
		return t.Nodes[i].ID, false
	}
	i := t.add(model.HypothesisNode{
		Fingerprint: fp, Statement: first(statement, mechanism+" "+fmt.Sprint(slice)), Mechanism: mechanism, Measure: measure,
		Slice: slice, Proposer: proposer, Round: round,
	}, "")
	id := t.Nodes[i].ID
	if parent != "" {
		t.link(parent, id)
	} else {
		t.linkBroader(i)
	}
	return id, true
}

// linkBroader makes the narrowest idea that contains this one its parent.
func (t *HypothesisTree) linkBroader(i int) {
	node := t.Nodes[i]
	if len(node.ParentIDs) > 0 || !sliceHasValues(node.Slice) {
		return
	}
	best := -1
	for j, old := range t.Nodes {
		if j == i || old.Joined || !sliceHasValues(old.Slice) || len(old.Slice) >= len(node.Slice) || !sliceContains(node.Slice, old.Slice) {
			continue
		}
		if old.Measure != "" && node.Measure != "" && !strings.EqualFold(old.Measure, node.Measure) {
			continue
		}
		if best < 0 || len(old.Slice) > len(t.Nodes[best].Slice) {
			best = j
		}
	}
	if best >= 0 {
		t.link(t.Nodes[best].ID, node.ID)
	}
}

// claim finds the node a tested idea belongs to. An open proposal about the same
// slice becomes that node, so its history stays in one place.
func (t *HypothesisTree) claim(hit Pattern) int {
	fp := PatternFingerprint(hit)
	if i := t.byFingerprint(fp); i >= 0 {
		return i
	}
	for i := range t.Nodes {
		node := &t.Nodes[i]
		if node.State != model.HypothesisNodeProposed || node.Joined || len(node.Slice) == 0 || sliceIdentity(node.Slice) != sliceIdentity(hit.Slice) {
			continue
		}
		if node.Measure != "" && hit.Measure != "" && !strings.EqualFold(node.Measure, hit.Measure) {
			continue
		}
		node.Fingerprint = fp
		return i
	}
	return -1
}

func (t *HypothesisTree) fill(i int, hit Pattern, partition string, tables []string) {
	node := &t.Nodes[i]
	node.Mechanism, node.Measure = first(hit.Mechanism, node.Mechanism), first(hit.Measure, node.Measure)
	node.Basis, node.LevelShift = hit.Basis.identity(), hit.LevelShift
	node.PValue, node.Effect, node.Support = hit.PValue, hit.Effect, hit.Support
	node.Partitions = appendNew(node.Partitions, partition)
	for _, table := range tables {
		node.Tables = appendNew(node.Tables, table)
	}
}

// Found records a finding that passed the engine's checks in one partition.
// It returns the id, and false when another agent had already found it.
func (t *HypothesisTree) Found(hit Pattern, partition string, tables []string, round int) (string, bool) {
	i := t.claim(hit)
	if i >= 0 && t.Nodes[i].State != model.HypothesisNodeProposed && t.Nodes[i].RejectedIn == nil {
		t.Repeat(t.Nodes[i].ID, partition, round)
		t.Nodes[i].Partitions = appendNew(t.Nodes[i].Partitions, partition)
		return t.Nodes[i].ID, false
	}
	if i < 0 {
		i = t.add(model.HypothesisNode{
			Fingerprint: PatternFingerprint(hit), Statement: patternStatement(hit), Slice: hit.Slice, Proposer: ActorExplorer, Round: round,
		}, "")
	}
	// A rejection in one part of the data does not bind the others.
	t.Nodes[i].RejectedIn = nil
	t.fill(i, hit, partition, tables)
	t.linkBroader(i)
	t.move(i, model.HypothesisNodeTested, model.HypothesisStep{Round: round, Actor: ActorEngine, Reason: "passed the engine's checks in " + first(partition, "all")})
	return t.Nodes[i].ID, true
}

// Rejected records an idea that failed the engine's checks. It stays open for
// agents that look at other data.
func (t *HypothesisTree) Rejected(hit Pattern, partition, scope string, reasons []string, round int) {
	if !sliceHasValues(hit.Slice) {
		return
	}
	i := t.claim(hit)
	if i < 0 {
		if len(t.Nodes) >= treeMaxNodes {
			return
		}
		i = t.add(model.HypothesisNode{Fingerprint: PatternFingerprint(hit), Statement: patternStatement(hit), Slice: hit.Slice, Proposer: ActorExplorer, Round: round}, "")
		t.linkBroader(i)
	}
	if node := t.Nodes[i]; node.State != model.HypothesisNodeProposed && len(node.RejectedIn) == 0 {
		// It passed elsewhere, or the debate settled it.
		return
	}
	reason := strings.Join(reasons, "; ")
	if t.Nodes[i].State == model.HypothesisNodeProposed {
		t.fill(i, hit, partition, nil)
		t.move(i, model.HypothesisNodeTested, model.HypothesisStep{Round: round, Actor: ActorEngine})
		t.move(i, model.HypothesisNodeFalsified, model.HypothesisStep{Round: round, Actor: ActorEngine, Reason: reason})
	}
	t.Nodes[i].RejectedIn = appendNew(t.Nodes[i].RejectedIn, scope)
	t.note(i, model.HypothesisEvidence{Kind: "falsification", Round: round, Actor: ActorEngine, Reason: reason})
}

// Repeat records that an agent proposed a settled idea again.
func (t *HypothesisTree) Repeat(id, partition string, round int) {
	if i := t.index(id); i >= 0 {
		t.Nodes[i].Repeats = append(t.Nodes[i].Repeats, model.HypothesisRepeat{Round: round, Partition: partition})
	}
}

// Challenge adds an objection. It does not change where the idea stands.
func (t *HypothesisTree) Challenge(id string, item model.HypothesisEvidence) {
	if i := t.index(id); i >= 0 {
		t.note(i, item)
	}
}

// Falsify rejects an idea and keeps the evidence against it.
func (t *HypothesisTree) Falsify(id string, item model.HypothesisEvidence) {
	i := t.index(id)
	if i < 0 || t.Nodes[i].State == model.HypothesisNodeFalsified {
		return
	}
	item.Kind = first(item.Kind, "falsification")
	t.note(i, item)
	t.move(i, model.HypothesisNodeFalsified, model.HypothesisStep{Round: item.Round, Actor: item.Actor, Model: item.Model, Reason: item.Reason})
}

// Rule records what the arbiter decided. A rejection falsifies the idea.
func (t *HypothesisTree) Rule(id, ruling string, item model.HypothesisEvidence) {
	i := t.index(id)
	if i < 0 || t.Nodes[i].State != model.HypothesisNodeTested {
		return
	}
	t.Nodes[i].Ruling = ruling
	item.Kind = "ruling"
	if ruling == model.RulingReject {
		t.Falsify(id, item)
		return
	}
	t.note(i, item)
}

// Confirm marks an idea that also held on the later data.
func (t *HypothesisTree) Confirm(id, reason string, round int) {
	if i := t.index(id); i >= 0 && t.Nodes[i].State == model.HypothesisNodeTested {
		t.move(i, model.HypothesisNodeConfirmed, model.HypothesisStep{Round: round, Actor: ActorHoldout, Reason: reason})
	}
}

// Join puts findings from different partitions or tables under one idea. Findings
// that were all made in the same place are refused, because nothing is joined.
func (t *HypothesisTree) Join(ids []string, statement, proposer string, round int) (string, error) {
	members, partitions, tables := []model.HypothesisNode{}, map[string]bool{}, map[string]bool{}
	picked := []string{}
	for _, id := range ids {
		node, ok := t.Node(id)
		if !ok {
			return "", fmt.Errorf("there is no idea %q", id)
		}
		if node.Joined {
			return "", fmt.Errorf("%s is already a joined idea", id)
		}
		if node.State != model.HypothesisNodeTested {
			return "", fmt.Errorf("%s is %s and cannot be joined", id, node.State)
		}
		if before := len(picked); len(appendNew(picked, id)) == before {
			continue
		}
		picked = append(picked, id)
		members = append(members, node)
		for _, name := range node.Partitions {
			partitions[name] = true
		}
		for _, name := range node.Tables {
			tables[name] = true
		}
	}
	if len(members) < 2 {
		return "", fmt.Errorf("a joined idea needs at least two findings")
	}
	if len(partitions) < 2 && len(tables) < 2 {
		return "", fmt.Errorf("the findings come from one partition and one table")
	}
	sort.Strings(picked)
	fp := EvidenceHash("join\x00"+strings.Join(picked, "\x00"), nil, "", "")
	if i := t.byFingerprint(fp); i >= 0 {
		return t.Nodes[i].ID, nil
	}
	shared, mechanism, measure := commonSlice(members)
	i := t.add(model.HypothesisNode{
		Fingerprint: fp, Statement: clipDiscoveryText(statement, treeMaxStatement), Slice: shared, Mechanism: mechanism, Measure: measure,
		Joined: true, Proposer: proposer, Round: round, Partitions: sortedKeys(partitions), Tables: sortedKeys(tables),
	}, "joins "+strings.Join(picked, ", "))
	id := t.Nodes[i].ID
	for _, member := range picked {
		t.link(id, member)
	}
	t.move(i, model.HypothesisNodeTested, model.HypothesisStep{Round: round, Actor: ActorEngine, Reason: "every finding it joins passed the engine's checks"})
	return id, nil
}

// commonSlice is what findings about the same measure have in common. It is empty
// when they measure different things or share no value.
func commonSlice(members []model.HypothesisNode) (map[string]any, string, string) {
	head := members[0]
	shared := map[string]any{}
	for key, value := range head.Slice {
		shared[key] = value
	}
	for _, node := range members[1:] {
		if node.Mechanism != head.Mechanism || node.Measure != head.Measure || node.Basis != head.Basis {
			return nil, "", ""
		}
		for key, value := range shared {
			if asString(node.Slice[key]) != asString(value) {
				delete(shared, key)
			}
		}
	}
	if len(shared) == 0 {
		return nil, "", ""
	}
	return shared, head.Mechanism, head.Measure
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}

// ConfirmJoined confirms a promoted joined idea once everything it joins is
// confirmed.
func (t *HypothesisTree) ConfirmJoined(round int) {
	for i := range t.Nodes {
		node := t.Nodes[i]
		if !node.Joined || node.State != model.HypothesisNodeTested || node.Ruling != model.RulingPromote {
			continue
		}
		all := len(node.ChildIDs) > 0
		for _, id := range node.ChildIDs {
			child, ok := t.Node(id)
			all = all && ok && child.State == model.HypothesisNodeConfirmed
		}
		if all {
			t.Confirm(node.ID, "every finding it joins was confirmed", round)
		}
	}
}

// Settled lists the ideas that an agent on this scope should not test again:
// those another agent has found or the debate has settled, and those the engine
// rejected on the same rows.
func (t *HypothesisTree) Settled(scope string) []SettledIdea {
	out := []SettledIdea{}
	for _, node := range t.Nodes {
		if node.State == model.HypothesisNodeProposed || node.Joined || len(node.Slice) == 0 {
			continue
		}
		if len(node.RejectedIn) > 0 && len(appendNew(node.RejectedIn, scope)) != len(node.RejectedIn) {
			continue
		}
		out = append(out, SettledIdea{ID: node.ID, Mechanism: node.Mechanism, Measure: node.Measure, Slice: node.Slice, Basis: node.Basis, LevelShift: node.LevelShift})
	}
	return out
}

// OpenIdeas returns the newest ideas that nobody has tested.
func (t *HypothesisTree) OpenIdeas(limit int) []model.HypothesisNode {
	out := []model.HypothesisNode{}
	for i := len(t.Nodes) - 1; i >= 0 && len(out) < limit; i-- {
		if t.Nodes[i].State == model.HypothesisNodeProposed {
			out = append(out, t.Nodes[i])
		}
	}
	return out
}

// Summary describes the tree in at most maxTokens. Findings come first, then open
// ideas, then what was ruled out, newest first. What does not fit is counted.
func (t *HypothesisTree) Summary(maxTokens int, skip ...string) map[string]any {
	if t == nil || len(t.Nodes) == 0 || maxTokens <= 0 {
		return nil
	}
	hidden := map[string]bool{}
	for _, id := range skip {
		hidden[id] = true
	}
	rank := map[string]int{model.HypothesisNodeConfirmed: 0, model.HypothesisNodeTested: 0, model.HypothesisNodeProposed: 1, model.HypothesisNodeFalsified: 2}
	order := make([]int, 0, len(t.Nodes))
	for i := len(t.Nodes) - 1; i >= 0; i-- {
		if !hidden[t.Nodes[i].ID] {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return rank[t.Nodes[order[a]].State] < rank[t.Nodes[order[b]].State] })
	lines, used, left := []string{}, 24, 0
	for _, i := range order {
		line := summaryLine(t.Nodes[i])
		// Quotes and commas around a line cost about two tokens.
		if size := estimateTextTokens(line) + 2; used+size <= maxTokens {
			lines, used = append(lines, line), used+size
			continue
		}
		left++
	}
	return map[string]any{"ideas": lines, "left_out": left}
}

func summaryLine(node model.HypothesisNode) string {
	parts := []string{node.ID, node.State}
	if node.Ruling == model.RulingPromote && node.State == model.HypothesisNodeTested {
		parts = append(parts, "promoted")
	}
	parts = append(parts, clipDiscoveryText(node.Statement, 110))
	if len(node.Slice) > 0 && !strings.Contains(node.Statement, fmt.Sprint(node.Slice)) {
		parts = append(parts, clipDiscoveryText(fmt.Sprint(node.Slice), 80))
	}
	if node.Measure != "" {
		parts = append(parts, "measure "+clipDiscoveryText(node.Measure, 40))
	}
	if len(node.ParentIDs) > 0 {
		parts = append(parts, "under "+node.ParentIDs[0])
	}
	if node.State == model.HypothesisNodeFalsified {
		last := node.Lineage[len(node.Lineage)-1]
		parts = append(parts, "by "+last.Actor+": "+clipDiscoveryText(last.Reason, 110))
	}
	return strings.Join(parts, " | ")
}
