package engine

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const (
	toolSearchCapabilities = "search_capabilities"
	toolLoadCapability     = "load_capability"
	toolUnloadCapability   = "unload_capability"
	toolReadArtifact       = "read_artifact"
	toolRecallObservation  = "recall_observation"
	toolRecordSurvival     = "record_survival_state"
)

type capabilityRuntime struct {
	caps      []model.Capability
	loaded    map[string]bool
	withdrawn map[string]bool
	goneTools map[string]bool
	survival  map[string]any
	state     model.CaseHarnessState
}

func composeCapabilities(in []model.Capability) []model.Capability {
	byID := map[string]model.Capability{}
	order := []string{}
	for _, cap := range in {
		id := strings.TrimSpace(cap.ID)
		if id == "" {
			continue
		}
		cap.ID = id
		if _, exists := byID[id]; !exists {
			order = append(order, id)
		}
		byID[id] = mergeCapability(byID[id], cap)
	}
	out := make([]model.Capability, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

func mergeCapability(base, child model.Capability) model.Capability {
	if base.ID == "" {
		return child
	}
	out := base
	if child.Instructions != "" {
		if out.Instructions == "" {
			out.Instructions = child.Instructions
		} else if child.Instructions != out.Instructions {
			out.Instructions = strings.TrimSpace(out.Instructions + "\n" + child.Instructions)
		}
	}
	out.Tools = uniqueStrings(append(append([]string{}, out.Tools...), child.Tools...))
	out.InlineTools = mergeInlineTools(out.InlineTools, child.InlineTools)
	out.DeferLoading = out.DeferLoading || child.DeferLoading
	out.WithdrawAfterTools = uniqueStrings(append(append([]string{}, out.WithdrawAfterTools...), child.WithdrawAfterTools...))
	out.WithdrawWhenLoaded = uniqueStrings(append(append([]string{}, out.WithdrawWhenLoaded...), child.WithdrawWhenLoaded...))
	if child.CompactionSurvival.KeepLatestBy != "" {
		out.CompactionSurvival.KeepLatestBy = child.CompactionSurvival.KeepLatestBy
	}
	out.CompactionSurvival.Keys = uniqueStrings(append(append([]string{}, out.CompactionSurvival.Keys...), child.CompactionSurvival.Keys...))
	if len(child.ModelSettings) > 0 {
		if out.ModelSettings == nil {
			out.ModelSettings = map[string]any{}
		}
		for k, v := range child.ModelSettings {
			out.ModelSettings[k] = v
		}
	}
	out.Hooks = uniqueStrings(append(append([]string{}, out.Hooks...), child.Hooks...))
	return out
}

func mergeInlineTools(base, child []model.CapabilityTool) []model.CapabilityTool {
	byName := map[string]model.CapabilityTool{}
	order := []string{}
	for _, tool := range append(append([]model.CapabilityTool{}, base...), child...) {
		name := strings.TrimSpace(tool.Name)
		if name == "" {
			continue
		}
		if _, exists := byName[name]; !exists {
			order = append(order, name)
		}
		byName[name] = tool
	}
	out := make([]model.CapabilityTool, 0, len(order))
	for _, name := range order {
		out = append(out, byName[name])
	}
	return out
}

func uniqueStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, item := range in {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func newCapabilityRuntime(d model.Domain, c model.Case) *capabilityRuntime {
	rt := &capabilityRuntime{
		caps:      composeCapabilities(d.Capabilities),
		loaded:    map[string]bool{},
		withdrawn: map[string]bool{},
		goneTools: map[string]bool{},
		survival:  map[string]any{},
	}
	if c.Harness != nil {
		rt.state = *c.Harness
		for _, id := range c.Harness.LoadedCapabilities {
			rt.loaded[id] = true
		}
		for _, id := range c.Harness.WithdrawnCapabilities {
			rt.withdrawn[id] = true
		}
		for _, name := range c.Harness.WithdrawnTools {
			rt.goneTools[name] = true
		}
		for k, v := range c.Harness.Survival {
			rt.survival[k] = v
		}
	}
	for _, cap := range rt.caps {
		if !cap.DeferLoading && !rt.withdrawn[cap.ID] {
			rt.loaded[cap.ID] = true
		}
	}
	if len(rt.survival) == 0 {
		rt.survival["case_constraints"] = map[string]any{
			"case_id": c.ID, "domain_id": c.DomainID, "kind": c.Kind, "members": c.Members,
		}
	}
	return rt
}

func (rt *capabilityRuntime) snapshot() model.CaseHarnessState {
	state := rt.state
	state.LoadedCapabilities = keysTrue(rt.loaded)
	state.WithdrawnCapabilities = keysTrue(rt.withdrawn)
	state.WithdrawnTools = keysTrue(rt.goneTools)
	state.Survival = rt.survival
	return state
}

func keysTrue(in map[string]bool) []string {
	var out []string
	for k, ok := range in {
		if ok {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func (rt *capabilityRuntime) capability(id string) (model.Capability, bool) {
	for _, cap := range rt.caps {
		if cap.ID == id {
			return cap, true
		}
	}
	return model.Capability{}, false
}

func (rt *capabilityRuntime) search(query string) []map[string]any {
	query = strings.ToLower(strings.TrimSpace(query))
	var out []map[string]any
	for _, cap := range rt.caps {
		if rt.withdrawn[cap.ID] {
			continue
		}
		blob := strings.ToLower(cap.ID + " " + cap.Instructions + " " + strings.Join(cap.Tools, " "))
		if query != "" && !strings.Contains(blob, query) {
			continue
		}
		out = append(out, map[string]any{
			"id": cap.ID, "defer_loading": cap.DeferLoading, "loaded": rt.loaded[cap.ID],
			"tools": capabilityToolNames(cap), "instructions": cap.Instructions,
		})
	}
	return out
}

func capabilityToolNames(c model.Capability) []string {
	names := append([]string{}, c.Tools...)
	for _, tool := range c.InlineTools {
		names = append(names, tool.Name)
	}
	return uniqueStrings(names)
}

func (rt *capabilityRuntime) load(id string) (model.ToolAvailabilityDelta, error) {
	cap, ok := rt.capability(id)
	if !ok {
		return model.ToolAvailabilityDelta{}, fmt.Errorf("unknown capability %s", id)
	}
	if rt.withdrawn[id] {
		return model.ToolAvailabilityDelta{}, fmt.Errorf("capability %s was withdrawn", id)
	}
	delta := model.ToolAvailabilityDelta{Reason: "load_capability"}
	if !rt.loaded[id] {
		rt.loaded[id] = true
		delta.Added = capabilityToolNames(cap)
	}
	for _, other := range rt.caps {
		for _, trigger := range other.WithdrawWhenLoaded {
			if trigger == id && rt.loaded[other.ID] && !rt.withdrawn[other.ID] {
				withdrawn := rt.withdraw(other.ID, "withdraw_when_loaded:"+id)
				delta.Withdrawn = append(delta.Withdrawn, withdrawn.Withdrawn...)
			}
		}
	}
	return delta, nil
}

func (rt *capabilityRuntime) withdraw(id, reason string) model.ToolAvailabilityDelta {
	cap, ok := rt.capability(id)
	delta := model.ToolAvailabilityDelta{Reason: reason}
	if !ok {
		return delta
	}
	rt.withdrawn[id] = true
	rt.loaded[id] = false
	for _, name := range capabilityToolNames(cap) {
		rt.goneTools[name] = true
		delta.Withdrawn = append(delta.Withdrawn, name)
	}
	return delta
}

func (rt *capabilityRuntime) afterTool(name string) model.ToolAvailabilityDelta {
	delta := model.ToolAvailabilityDelta{Reason: "withdraw_after_tools"}
	for _, cap := range rt.caps {
		if !rt.loaded[cap.ID] || rt.withdrawn[cap.ID] {
			continue
		}
		for _, trigger := range cap.WithdrawAfterTools {
			if trigger == name {
				got := rt.withdraw(cap.ID, "withdraw_after_tools:"+name)
				delta.Withdrawn = append(delta.Withdrawn, got.Withdrawn...)
			}
		}
	}
	return delta
}

func (rt *capabilityRuntime) toolWithdrawn(name string) bool {
	return rt.goneTools[name]
}

func (rt *capabilityRuntime) visibleDomainTools(tools []registeredTool) []registeredTool {
	owned := map[string]string{}
	deferredHidden := map[string]bool{}
	for _, cap := range rt.caps {
		for _, name := range capabilityToolNames(cap) {
			owned[name] = cap.ID
			if cap.DeferLoading && !rt.loaded[cap.ID] {
				deferredHidden[name] = true
			}
			if rt.withdrawn[cap.ID] {
				deferredHidden[name] = true
			}
		}
	}
	var out []registeredTool
	for _, tool := range tools {
		name := tool.Name
		orig := tool.OriginalName
		if orig == "" {
			orig = name
		}
		if rt.goneTools[name] || rt.goneTools[orig] || deferredHidden[name] || deferredHidden[orig] {
			continue
		}
		out = append(out, tool)
	}
	return out
}

func (rt *capabilityRuntime) inlineTools() []registeredTool {
	var out []registeredTool
	for _, cap := range rt.caps {
		if !rt.loaded[cap.ID] || rt.withdrawn[cap.ID] {
			continue
		}
		for _, tool := range cap.InlineTools {
			if rt.goneTools[tool.Name] {
				continue
			}
			schema := tool.InputSchema
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			out = append(out, registeredTool{
				Server: "capability:" + cap.ID, Name: tool.Name, OriginalName: tool.Name,
				Description: tool.Description, InputSchema: schema, ReadOnly: true,
			})
		}
	}
	return out
}

func (rt *capabilityRuntime) builtinTools(includeArtifacts bool) []registeredTool {
	if len(rt.caps) == 0 && !includeArtifacts {
		return nil
	}
	var out []registeredTool
	if len(rt.caps) > 0 {
		out = append(out,
			builtinTool(toolSearchCapabilities, "Search deferred or loaded capabilities by keyword.", map[string]any{
				"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}},
			}),
			builtinTool(toolLoadCapability, "Load a deferred capability and reveal its tools.", map[string]any{
				"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"},
			}),
			builtinTool(toolUnloadCapability, "Withdraw a loaded capability and refuse later calls to its tools.", map[string]any{
				"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}, "required": []any{"id"},
			}),
			builtinTool(toolRecordSurvival, "Record critical state that must survive context compaction.", map[string]any{
				"type": "object", "properties": map[string]any{
					"key": map[string]any{"type": "string"}, "value": map[string]any{},
				}, "required": []any{"key", "value"},
			}),
		)
	}
	if includeArtifacts || len(rt.caps) > 0 {
		out = append(out, builtinTool(toolReadArtifact, "Read a byte slice of a spilled tool artifact.", map[string]any{
			"type": "object", "properties": map[string]any{
				"artifact_id": map[string]any{"type": "string"},
				"offset":      map[string]any{"type": "integer"},
				"length":      map[string]any{"type": "integer"},
			}, "required": []any{"artifact_id"},
		}))
		out = append(out, recallObservationTool())
	}
	return out
}

func builtinTool(name, desc string, schema map[string]any) registeredTool {
	return registeredTool{Server: "harness", Name: name, OriginalName: name, Description: desc, InputSchema: schema, ReadOnly: true}
}

func (rt *capabilityRuntime) instructions() string {
	var parts []string
	for _, cap := range rt.caps {
		if !rt.loaded[cap.ID] || rt.withdrawn[cap.ID] {
			continue
		}
		if strings.TrimSpace(cap.Instructions) != "" {
			parts = append(parts, cap.ID+": "+strings.TrimSpace(cap.Instructions))
		}
	}
	return strings.Join(parts, "\n")
}

func (rt *capabilityRuntime) survivalPayload() map[string]any {
	out := map[string]any{}
	for k, v := range rt.survival {
		out[k] = v
	}
	for _, cap := range rt.caps {
		if cap.CompactionSurvival.KeepLatestBy == "" && len(cap.CompactionSurvival.Keys) == 0 {
			continue
		}
		for _, key := range cap.CompactionSurvival.Keys {
			if v, ok := rt.survival[key]; ok {
				out[key] = v
			}
		}
		if cap.CompactionSurvival.KeepLatestBy != "" {
			if v, ok := rt.survival[cap.CompactionSurvival.KeepLatestBy]; ok {
				out[cap.CompactionSurvival.KeepLatestBy] = v
			}
		}
	}
	return out
}

func survivalMessage(payload map[string]any) model.ChatMessage {
	b, _ := json.Marshal(payload)
	return model.ChatMessage{Role: "system", Name: "compaction_survival", Content: "CompactionSurvival state that must be kept: " + string(b)}
}

func deltaMessage(delta model.ToolAvailabilityDelta) model.ChatMessage {
	b, _ := json.Marshal(delta)
	return model.ChatMessage{Role: "system", Name: "tool_availability_delta", Content: "ToolAvailabilityDelta: " + string(b)}
}

func (rt *capabilityRuntime) recordSurvival(key string, value any) {
	if rt.survival == nil {
		rt.survival = map[string]any{}
	}
	rt.survival[key] = value
}

func (f *Factory) handleBuiltinTool(c model.Case, rt *capabilityRuntime, name string, args map[string]any) (any, bool, error) {
	switch name {
	case toolSearchCapabilities:
		query, _ := args["query"].(string)
		return rt.search(query), true, nil
	case toolLoadCapability:
		id := strings.TrimSpace(fmt.Sprint(args["id"]))
		delta, err := rt.load(id)
		if err != nil {
			return nil, true, err
		}
		return map[string]any{"loaded": id, "delta": delta, "instructions": mustCapInstructions(rt, id)}, true, nil
	case toolUnloadCapability:
		id := strings.TrimSpace(fmt.Sprint(args["id"]))
		if _, ok := rt.capability(id); !ok {
			return nil, true, fmt.Errorf("unknown capability %s", id)
		}
		delta := rt.withdraw(id, "unload_capability")
		return map[string]any{"withdrawn": id, "delta": delta}, true, nil
	case toolRecordSurvival:
		key := strings.TrimSpace(fmt.Sprint(args["key"]))
		if key == "" {
			return nil, true, fmt.Errorf("key is required")
		}
		rt.recordSurvival(key, args["value"])
		return map[string]any{"stored": key}, true, nil
	case toolReadArtifact:
		id := strings.TrimSpace(fmt.Sprint(args["artifact_id"]))
		offset := intFrom(args["offset"])
		length := intFrom(args["length"])
		slice, err := f.ReadArtifactSliceForCase(c.ID, id, offset, length)
		if err != nil {
			return nil, true, err
		}
		return slice, true, nil
	case toolRecallObservation:
		id := strings.TrimSpace(fmt.Sprint(args["id"]))
		page, err := f.recallObservation(c, id, intFrom(args["offset"]), intFrom(args["limit"]))
		if err != nil {
			return nil, true, err
		}
		return page, true, nil
	case toolAwaitApproval:
		kind := strings.TrimSpace(fmt.Sprint(args["kind"]))
		if kind == "" || kind == "<nil>" {
			kind = model.DeferredKindHumanApproval
		}
		payload := map[string]any{"deferred": true, "kind": kind, "reason": args["reason"], "prompt": args["prompt"]}
		return payload, true, nil
	default:
		if result, ok := inlineResult(rt, name); ok {
			return result, true, nil
		}
		return nil, false, nil
	}
}

func mustCapInstructions(rt *capabilityRuntime, id string) string {
	cap, ok := rt.capability(id)
	if !ok {
		return ""
	}
	return cap.Instructions
}

func inlineResult(rt *capabilityRuntime, name string) (any, bool) {
	for _, cap := range rt.caps {
		if !rt.loaded[cap.ID] || rt.withdrawn[cap.ID] {
			continue
		}
		for _, tool := range cap.InlineTools {
			if tool.Name == name {
				if tool.Result != nil {
					return tool.Result, true
				}
				return map[string]any{"ok": true, "tool": name}, true
			}
		}
	}
	return nil, false
}

func intFrom(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	case string:
		var i int
		fmt.Sscanf(n, "%d", &i)
		return i
	default:
		return 0
	}
}

func isBuiltinTool(name string) bool {
	switch name {
	case toolSearchCapabilities, toolLoadCapability, toolUnloadCapability, toolReadArtifact, toolRecallObservation, toolRecordSurvival, toolMemory, toolMemorySearch, toolCompareRecords, toolWikiIngest, toolWikiGetSrc, toolWikiPut, toolWikiGet, toolWikiList, toolWikiLint, toolWikiAnswer, toolDecomposeSeries, toolScoreAnomalies, toolSliceDrilldown, toolCorrelateLogs, toolDetectChangepoint, toolScoreSubsequence, toolLocalizeRCA, toolDiscoverCausal, toolEstimateCausal:
		return true
	default:
		return false
	}
}

func sortedToolDefs(tools []registeredTool) []providers.ToolDef {
	defs := toolDefs(tools)
	sort.SliceStable(defs, func(i, j int) bool {
		return defs[i].Function.Name < defs[j].Function.Name
	})
	return defs
}

func (f *Factory) persistHarness(caseID string, state model.CaseHarnessState) error {
	c, err := f.getCase(caseID)
	if err != nil {
		return err
	}
	copied := state
	c.Harness = &copied
	c.UpdatedAt = f.Clock.NowISO()
	return f.save("case", c.ID, c)
}

func validateCapabilities(caps []model.Capability) error {
	seen := map[string]bool{}
	for _, cap := range caps {
		id := strings.TrimSpace(cap.ID)
		if id == "" {
			return fmt.Errorf("capabilities entries need an id")
		}
		if seen[id] {
			return fmt.Errorf("duplicate capability %q", id)
		}
		seen[id] = true
		for _, tool := range cap.InlineTools {
			if strings.TrimSpace(tool.Name) == "" {
				return fmt.Errorf("capability %s inline_tools need a name", id)
			}
		}
	}
	return nil
}
