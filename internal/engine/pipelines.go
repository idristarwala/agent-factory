package engine

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/codemode"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

const defaultMaxHopDepth = 8

func domainLinks(d model.Domain) []model.PipelineLink {
	out := append([]model.PipelineLink{}, d.PipelineLinks...)
	seen := map[string]bool{}
	for _, link := range out {
		if link.ID != "" {
			seen[link.ID] = true
		}
	}
	for _, link := range d.DownstreamDomains {
		if link.ID != "" && seen[link.ID] {
			continue
		}
		out = append(out, link)
	}
	return out
}

func normalizePipelineLinks(links []model.PipelineLink) ([]model.PipelineLink, error) {
	seen := map[string]bool{}
	out := make([]model.PipelineLink, 0, len(links))
	for i, link := range links {
		link.ID = strings.TrimSpace(link.ID)
		link.DomainID = strings.TrimSpace(link.DomainID)
		link.When = strings.ToLower(strings.TrimSpace(link.When))
		if link.DomainID == "" {
			return nil, fmt.Errorf("pipeline link needs domain_id")
		}
		if link.ID == "" {
			link.ID = fmt.Sprintf("link-%d-%s", i+1, link.DomainID)
		}
		if seen[link.ID] {
			return nil, fmt.Errorf("duplicate pipeline link %s", link.ID)
		}
		seen[link.ID] = true
		switch link.When {
		case "", "approved", "accept", "accepted":
			link.When = "approved"
		case "delivered", "confirmed":
			link.When = "delivered"
		default:
			return nil, fmt.Errorf("pipeline link %s: when must be approved or delivered", link.ID)
		}
		if link.MaxHopDepth < 0 {
			return nil, fmt.Errorf("pipeline link %s: max_hop_depth must be zero or positive", link.ID)
		}
		link.Transform = strings.TrimSpace(link.Transform)
		if link.TransformMaxSteps < 0 || link.TransformTimeoutMS < 0 || link.TransformMemoryMB < 0 {
			return nil, fmt.Errorf("pipeline link %s: transform limits must be zero or positive", link.ID)
		}
		routes := make([]string, 0, len(link.AllowedRoutes))
		seenRoute := map[string]bool{}
		for _, route := range link.AllowedRoutes {
			route = strings.TrimSpace(route)
			if route == "" || seenRoute[route] {
				continue
			}
			seenRoute[route] = true
			routes = append(routes, route)
		}
		link.AllowedRoutes = routes
		if link.Transform != "" {
			if err := validatePipelineTransform(link); err != nil {
				return nil, fmt.Errorf("pipeline link %s: %w", link.ID, err)
			}
		}
		out = append(out, link)
	}
	return out, nil
}

func (f *Factory) spawnDownstream(c model.Case, d model.Domain, prop model.Proposal, dec model.Decision, trigger string) error {
	if dec.Verdict != "accept" && trigger == "approved" {
		return nil
	}
	for _, link := range domainLinks(d) {
		when := link.When
		if when == "" {
			when = "approved"
		}
		if when != trigger {
			continue
		}
		if err := f.spawnOneDownstream(c, d, prop, dec, link, trigger); err != nil {
			f.event("pipeline_refused", map[string]any{"case_id": c.ID, "link_id": link.ID, "reason": err.Error()})
		}
	}
	return nil
}

func (f *Factory) spawnOneDownstream(c model.Case, d model.Domain, prop model.Proposal, dec model.Decision, link model.PipelineLink, trigger string) error {
	if existing, err := f.Store.LineageEdgeByParentLink(c.ID, link.ID); err != nil {
		return err
	} else if existing != nil {
		return nil
	}
	if !pipelineConditionHolds(link.Condition, c, dec) {
		return nil
	}
	transformed, skip, route, transformErr := applyPipelineTransform(c, dec, link)
	if transformErr != nil {
		f.event("pipeline_transform_failed", map[string]any{
			"case_id": c.ID, "link_id": link.ID, "reason": transformErr.Error(),
		})
		return f.refuse("pipeline", transformErr.Error())
	}
	if skip {
		f.event("pipeline_transform_skip", map[string]any{"case_id": c.ID, "link_id": link.ID})
		return nil
	}
	if transformed != nil {
		f.event("pipeline_transform", map[string]any{
			"case_id": c.ID, "link_id": link.ID, "keys": len(transformed), "route": route,
		})
	}
	if route != "" {
		link.DomainID = route
	}
	maxHop := link.MaxHopDepth
	if maxHop == 0 {
		maxHop = defaultMaxHopDepth
	}
	nextHop := c.HopDepth + 1
	if nextHop > maxHop {
		return f.refuse("pipeline", "max hop depth reached")
	}
	if link.DomainID == d.ID {
		return f.refuse("pipeline", "a domain cannot link to itself")
	}
	if f.lineageHasDomain(c, link.DomainID) {
		return f.refuse("pipeline", "pipeline cycle refused")
	}
	downstream, err := f.getDomain(link.DomainID)
	if err != nil {
		return err
	}
	root := c.RootCaseID
	if root == "" {
		root = c.ID
	}
	input := mapDownstreamInput(c, dec, link.FieldMap)
	if transformed != nil {
		input = transformed
		input["upstream_case_id"] = c.ID
	}
	itemID := c.ID + ":" + link.ID
	auto := true
	child, err := f.admitLinked(f.callContext(c.ID), "upstream_case", AdmitOptions{
		DomainID: downstream.ID, ItemID: itemID, Kind: downstream.CaseDefinition,
		Input: input, AutoAdvance: &auto, Unattended: true,
		Metadata: map[string]any{
			"root_case_id": root, "parent_case_id": c.ID, "parent_proposal_id": prop.ID,
			"pipeline_link_id": link.ID, "hop_depth": nextHop,
		},
	})
	if err != nil {
		return err
	}
	child.RootCaseID = root
	child.ParentCaseID = c.ID
	child.ParentProposalID = prop.ID
	child.HopDepth = nextHop
	if link.CopyImages {
		child.Images = append([]model.ImageEvidence{}, f.caseImages(c)...)
		for i := range child.Images {
			child.Images[i].CaseID = child.ID
			_ = f.Store.PutCaseImage(child.Images[i], "", f.Clock.NowISO())
		}
	}
	if err := f.save("case", child.ID, child); err != nil {
		return err
	}
	edge := model.LineageEdge{
		ID: ids.New("lin"), RootCaseID: root, ParentCaseID: c.ID, ParentProposalID: prop.ID,
		ChildCaseID: child.ID, LinkID: link.ID, FromDomainID: d.ID, ToDomainID: downstream.ID,
		HopDepth: nextHop, Trigger: trigger, Shadow: f.practiceDomain(d) || f.practiceDomain(downstream),
		CreatedAt: f.Clock.NowISO(),
	}
	stored, inserted, err := f.Store.PutLineageEdge(edge)
	if err != nil {
		return err
	}
	if !inserted {
		_, _ = f.Cancel(child.ID, "duplicate pipeline edge")
		return nil
	}
	f.event("pipeline_spawn", map[string]any{
		"edge_id": stored.ID, "parent_case_id": c.ID, "child_case_id": child.ID,
		"link_id": link.ID, "shadow": stored.Shadow, "transformed": transformed != nil, "routed_domain_id": link.DomainID,
	})
	return nil
}

func validatePipelineTransform(link model.PipelineLink) error {
	if err := codemode.Parse(link.Transform); err != nil {
		return err
	}
	if len(link.Transform) > 8192 {
		return fmt.Errorf("transform exceeds 8192 bytes")
	}
	return nil
}

func pipelineTransformLimits(link model.PipelineLink) codemode.Limits {
	limits := codemode.Limits{MaxScript: 8192, MaxSteps: 10000, MemoryMB: 8, Timeout: 2 * time.Second}
	if link.TransformMaxSteps > 0 {
		limits.MaxSteps = link.TransformMaxSteps
	}
	if link.TransformTimeoutMS > 0 {
		limits.Timeout = time.Duration(link.TransformTimeoutMS) * time.Millisecond
	}
	if link.TransformMemoryMB > 0 {
		limits.MemoryMB = link.TransformMemoryMB
	}
	return limits
}

func pipelineTransformVars(c model.Case, dec model.Decision, mapped map[string]any) map[string]any {
	input := c.Input
	if input == nil {
		input = map[string]any{}
	}
	listings := input["listings"]
	if listings == nil {
		listings = []any{}
	}
	return map[string]any{
		"input":    input,
		"answer":   dec.ConfirmedAnswer,
		"mapped":   mapped,
		"listings": listings,
		"case": map[string]any{
			"id": c.ID, "domain_id": c.DomainID, "input": input, "metadata": c.Metadata, "hop_depth": c.HopDepth,
		},
	}
}

func applyPipelineTransform(c model.Case, dec model.Decision, link model.PipelineLink) (map[string]any, bool, string, error) {
	if strings.TrimSpace(link.Transform) == "" {
		return nil, false, "", nil
	}
	mapped := mapDownstreamInput(c, dec, link.FieldMap)
	got, err := codemode.EvalPure(context.Background(), link.Transform, pipelineTransformVars(c, dec, mapped), pipelineTransformLimits(link))
	if err != nil {
		return nil, false, "", err
	}
	skip := false
	route := ""
	var result map[string]any
	value := pipelineTransformMap(got.Value)
	if value == nil {
		return nil, false, "", fmt.Errorf("pipeline transform must return an object")
	}
	if flag, ok := value["skip"].(bool); ok && flag {
		skip = true
	}
	if raw, ok := value["route"].(string); ok {
		route = strings.TrimSpace(raw)
	}
	if raw, ok := value["domain_id"].(string); ok && route == "" {
		route = strings.TrimSpace(raw)
	}
	if nested := pipelineTransformMap(value["__result__"]); nested != nil {
		result = nested
		if flag, ok := nested["skip"].(bool); ok && flag {
			skip = true
		}
		if raw, ok := nested["route"].(string); ok && route == "" {
			route = strings.TrimSpace(raw)
		}
	} else if nested, ok := value["result"].(map[string]any); ok {
		result = nested
	} else {
		result = map[string]any{}
		for key, item := range value {
			if key == "skip" || key == "route" || key == "domain_id" || key == "input" || key == "answer" || key == "mapped" || key == "listings" || key == "case" || key == "__result__" || key == "__codemode" {
				continue
			}
			result[key] = item
		}
	}
	if skip {
		return nil, true, "", nil
	}
	if route != "" && !pipelineRouteAllowed(link, route) {
		return nil, false, "", fmt.Errorf("pipeline route %s is not in allowed_routes", route)
	}
	if result == nil {
		result = map[string]any{}
	}
	return result, false, route, nil
}

func pipelineTransformMap(v any) map[string]any {
	value, _ := v.(map[string]any)
	return value
}

func pipelineRouteAllowed(link model.PipelineLink, route string) bool {
	route = strings.TrimSpace(route)
	if route == "" {
		return true
	}
	for _, allowed := range link.AllowedRoutes {
		if strings.TrimSpace(allowed) == route {
			return true
		}
	}
	return false
}

func (f *Factory) lineageHasDomain(c model.Case, domainID string) bool {
	seen := map[string]bool{c.DomainID: true}
	cur := c
	for i := 0; i < defaultMaxHopDepth+1; i++ {
		if cur.ParentCaseID == "" {
			break
		}
		parent, err := f.getCase(cur.ParentCaseID)
		if err != nil {
			break
		}
		if parent.DomainID == domainID || seen[parent.DomainID] {
			return parent.DomainID == domainID
		}
		seen[parent.DomainID] = true
		cur = parent
	}
	return false
}

func pipelineConditionHolds(cond map[string]any, c model.Case, dec model.Decision) bool {
	if len(cond) == 0 {
		return true
	}
	field, _ := cond["field"].(string)
	if field == "" {
		return true
	}
	want := cond["equals"]
	got := lookupMappedValue(c, dec, field)
	if want == nil {
		return got != nil && fmt.Sprint(got) != ""
	}
	return fmt.Sprint(got) == fmt.Sprint(want)
}

func mapDownstreamInput(c model.Case, dec model.Decision, fieldMap map[string]string) map[string]any {
	out := map[string]any{}
	for k, v := range c.Input {
		out[k] = v
	}
	if len(fieldMap) == 0 {
		if dec.ConfirmedAnswer != nil {
			out["upstream_answer"] = dec.ConfirmedAnswer
		}
		out["upstream_case_id"] = c.ID
		return out
	}
	mapped := map[string]any{}
	for dest, src := range fieldMap {
		mapped[dest] = lookupMappedValue(c, dec, src)
	}
	mapped["upstream_case_id"] = c.ID
	return mapped
}

func lookupMappedValue(c model.Case, dec model.Decision, path string) any {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if path == "answer" || path == "confirmed_answer" {
		return dec.ConfirmedAnswer
	}
	if strings.HasPrefix(path, "input.") {
		return nestedValue(c.Input, strings.TrimPrefix(path, "input."))
	}
	if strings.HasPrefix(path, "answer.") {
		if m, ok := dec.ConfirmedAnswer.(map[string]any); ok {
			return nestedValue(m, strings.TrimPrefix(path, "answer."))
		}
		return dec.ConfirmedAnswer
	}
	if c.Input != nil {
		if v, ok := c.Input[path]; ok {
			return v
		}
	}
	if m, ok := dec.ConfirmedAnswer.(map[string]any); ok {
		if v, ok := m[path]; ok {
			return v
		}
	}
	return nil
}

func nestedValue(doc map[string]any, path string) any {
	if doc == nil {
		return nil
	}
	cur := any(doc)
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[part]
	}
	return cur
}

// CaseLineage returns the end-to-end graph for a case.
func (f *Factory) CaseLineage(caseID string) (map[string]any, error) {
	c, err := f.getCase(caseID)
	if err != nil {
		return nil, err
	}
	root := c.RootCaseID
	if root == "" {
		root = c.ID
	}
	edges, err := f.Store.ListLineageByRoot(root)
	if err != nil {
		return nil, err
	}
	if len(edges) == 0 {
		edges, err = f.Store.ListLineageByCase(caseID)
		if err != nil {
			return nil, err
		}
	}
	nodes := []map[string]any{}
	seen := map[string]bool{}
	addNode := func(id string) {
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		raw, _ := f.Store.Get("case", id)
		if raw == nil {
			return
		}
		nodes = append(nodes, map[string]any{
			"id": raw["id"], "domain_id": raw["domain_id"], "condition": raw["condition"],
			"parent_case_id": raw["parent_case_id"], "hop_depth": raw["hop_depth"],
			"proposal_id": raw["proposal_id"], "decision_id": raw["decision_id"],
		})
	}
	addNode(root)
	addNode(c.ID)
	for _, edge := range edges {
		addNode(edge.ParentCaseID)
		addNode(edge.ChildCaseID)
	}
	return map[string]any{
		"case_id": caseID, "root_case_id": root, "parent_case_id": c.ParentCaseID,
		"parent_proposal_id": c.ParentProposalID, "hop_depth": c.HopDepth,
		"nodes": nodes, "edges": edges,
	}, nil
}

func (f *Factory) SetPipelineLinks(domainID, actorID string, links []model.PipelineLink) (model.Domain, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return d, err
	}
	person, err := f.person(actorID)
	if err != nil {
		return d, err
	}
	if !hasAuthority(person, d, "policy") && !contains(person.Authorities, "owner") && !contains(person.Authorities, "policy") {
		return d, f.refuse("pipeline", "only an owner or policy actor can change pipeline links")
	}
	normalized, err := normalizePipelineLinks(links)
	if err != nil {
		return d, f.refuse("pipeline", err.Error())
	}
	d.PipelineLinks = normalized
	d.DownstreamDomains = normalized
	if err := f.save("domain", d.ID, d); err != nil {
		return d, err
	}
	f.event("pipeline_links", map[string]any{"domain_id": d.ID, "count": len(normalized), "actor_id": actorID})
	return d, nil
}
