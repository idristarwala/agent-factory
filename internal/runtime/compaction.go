package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/untrusted"
)

func survivalMessage(payload map[string]any) model.ChatMessage {
	b, _ := json.Marshal(payload)
	return model.ChatMessage{Role: "system", Name: "compaction_survival", Content: "CompactionSurvival state that must be kept: " + string(b)}
}

const (
	defaultContextTokens          = 128000
	defaultCompactionTrigger      = 0.8
	defaultCompactionTarget       = 0.5
	defaultToolOutputMaxBytes     = 65536
	defaultToolOutputPreviewBytes = 512
	charsPerToken                 = 4
)

type CompactionOptions struct {
	ContextTokens int
	Trigger       float64
	Target        float64
	KeepRecent    int
	Survival      map[string]any
	EvidenceIDs   []string
}

type CompactionResult struct {
	Messages []model.ChatMessage
	Tier     int
	Tokens   int
	Notes    []string
}

func HarnessOf(d model.Domain) model.HarnessConfig {
	h := d.Harness
	if h.ContextTokens <= 0 {
		if v := strings.TrimSpace(os.Getenv("AGENT_FACTORY_CONTEXT_TOKENS")); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				h.ContextTokens = n
			}
		}
	}
	if h.ContextTokens <= 0 {
		h.ContextTokens = defaultContextTokens
	}
	if h.CompactionTrigger <= 0 {
		h.CompactionTrigger = defaultCompactionTrigger
	}
	if h.CompactionTarget <= 0 {
		h.CompactionTarget = defaultCompactionTarget
	}
	if h.ToolOutputMaxBytes <= 0 {
		h.ToolOutputMaxBytes = defaultToolOutputMaxBytes
	}
	if h.ToolOutputPreviewBytes <= 0 {
		h.ToolOutputPreviewBytes = defaultToolOutputPreviewBytes
	}
	if h.LoopWindow <= 0 {
		h.LoopWindow = 6
	}
	if h.LoopRepeats <= 0 {
		h.LoopRepeats = 3
	}
	if h.WrapUpRemainingSteps <= 0 {
		h.WrapUpRemainingSteps = 2
	}
	return h
}

func estimateTokens(messages []model.ChatMessage) int {
	n := 0
	for _, msg := range messages {
		n += (len(msg.Content) + len(msg.Name) + len(msg.Role) + 8) / charsPerToken
		for _, call := range msg.ToolCalls {
			n += (len(call.Function.Name) + len(call.Function.Arguments) + 8) / charsPerToken
		}
	}
	if n < 1 && len(messages) > 0 {
		return 1
	}
	return n
}

func fillRatio(messages []model.ChatMessage, contextTokens int) float64 {
	if contextTokens <= 0 {
		contextTokens = defaultContextTokens
	}
	return float64(estimateTokens(messages)) / float64(contextTokens)
}

// CompactContext escalates through the three lossless compaction tiers until the target fill is met.
func CompactContext(messages []model.ChatMessage, opt CompactionOptions) CompactionResult {
	if opt.ContextTokens <= 0 {
		opt.ContextTokens = defaultContextTokens
	}
	if opt.Trigger <= 0 {
		opt.Trigger = defaultCompactionTrigger
	}
	if opt.Target <= 0 {
		opt.Target = defaultCompactionTarget
	}
	if opt.KeepRecent <= 0 {
		opt.KeepRecent = 4
	}
	out := append([]model.ChatMessage{}, messages...)
	result := CompactionResult{Messages: out, Tokens: estimateTokens(out)}
	if fillRatio(out, opt.ContextTokens) < opt.Trigger {
		return result
	}
	out = clampOversizedMessages(out, opt.KeepRecent)
	out = deduplicateReads(out)
	out = clearStaleToolResults(out, opt.KeepRecent)
	result.Tier = 1
	result.Notes = append(result.Notes, "tier1_clamp_dedupe_clear")
	if fillRatio(out, opt.ContextTokens) > opt.Target {
		out = summarizingCompaction(out, opt)
		result.Tier = 2
		result.Notes = append(result.Notes, "tier2_summarizing_checkpoint")
	}
	if fillRatio(out, opt.ContextTokens) > opt.Target || estimateTokens(out) > opt.ContextTokens {
		out = enforceHardCeiling(out, opt)
		result.Tier = 3
		result.Notes = append(result.Notes, "tier3_hard_ceiling")
	}
	out = ReinjectSurvival(out, opt.Survival)
	result.Messages = out
	result.Tokens = estimateTokens(out)
	return result
}

func clampOversizedMessages(messages []model.ChatMessage, keepRecent int) []model.ChatMessage {
	if keepRecent < 1 {
		keepRecent = 4
	}
	cutoff := len(messages) - keepRecent
	out := make([]model.ChatMessage, len(messages))
	copy(out, messages)
	for i := 0; i < cutoff; i++ {
		if out[i].Role != "tool" && out[i].Role != "assistant" {
			continue
		}
		if len([]rune(out[i].Content)) <= 800 {
			continue
		}
		runes := []rune(out[i].Content)
		out[i].Content = string(runes[:400]) + fmt.Sprintf(" …[clamped %d bytes]", len(messages[i].Content))
	}
	return out
}

func deduplicateReads(messages []model.ChatMessage) []model.ChatMessage {
	seen := map[string]int{}
	out := make([]model.ChatMessage, 0, len(messages))
	for _, msg := range messages {
		if msg.Role != "tool" {
			out = append(out, msg)
			continue
		}
		key := msg.Name + "\n" + msg.Content
		if prev, ok := seen[key]; ok {
			msg.Content = fmt.Sprintf("[duplicate of earlier %s result at message %d]", msg.Name, prev)
		} else {
			seen[key] = len(out)
		}
		out = append(out, msg)
	}
	return out
}

func clearStaleToolResults(messages []model.ChatMessage, keepRecent int) []model.ChatMessage {
	if keepRecent < 1 {
		keepRecent = 4
	}
	cutoff := len(messages) - keepRecent
	out := make([]model.ChatMessage, len(messages))
	copy(out, messages)
	for i := 0; i < cutoff; i++ {
		if out[i].Role != "tool" {
			continue
		}
		if len(out[i].Content) <= 240 {
			continue
		}
		ref := artifactRefFrom(out[i].Content)
		idHint := evidenceIDsIn(out[i].Content)
		note := fmt.Sprintf("[stale tool result cleared; tool=%s bytes=%d", out[i].Name, len(messages[i].Content))
		if ref != "" {
			note += " artifact_id=" + ref
		}
		if len(idHint) > 0 {
			note += " evidence_ids=" + strings.Join(idHint, ",")
		}
		note += "]"
		out[i].Content = note
	}
	return out
}

func summarizingCompaction(messages []model.ChatMessage, opt CompactionOptions) []model.ChatMessage {
	if len(messages) == 0 {
		return messages
	}
	keepRecent := opt.KeepRecent
	if keepRecent < 2 {
		keepRecent = 4
	}
	var prefix []model.ChatMessage
	start := 0
	if messages[0].Role == "system" {
		prefix = append(prefix, messages[0])
		start = 1
	}
	if len(messages)-start <= keepRecent {
		return messages
	}
	cut := alignTurnCut(messages, len(messages)-keepRecent)
	if cut < start {
		cut = start
	}
	older := messages[start:cut]
	recent := messages[cut:]
	checkpoint := map[string]any{
		"kind":          "lossless_checkpoint",
		"older_turns":   len(older),
		"evidence_ids":  uniqueStrings(append(opt.EvidenceIDs, collectEvidenceIDs(older)...)),
		"artifact_ids":  collectArtifactIDs(older),
		"tool_names":    collectToolNames(older),
		"survival_keys": survivalKeys(opt.Survival),
		"summary":       summarizeTurns(older),
	}
	body, _ := json.Marshal(checkpoint)
	out := append([]model.ChatMessage{}, prefix...)
	out = append(out, model.ChatMessage{Role: "system", Name: "compaction_checkpoint", Content: string(body)})
	out = append(out, recent...)
	return out
}

func enforceHardCeiling(messages []model.ChatMessage, opt CompactionOptions) []model.ChatMessage {
	out := summarizingCompaction(messages, opt)
	limit := opt.ContextTokens * charsPerToken
	if limit < 256 {
		limit = 256
	}
	for estimateTokens(out) > opt.ContextTokens && len(out) > 2 {
		next, dropped := dropOldestMessageGroup(out)
		if !dropped {
			break
		}
		out = next
	}
	for i := range out {
		if out[i].Role == "system" {
			continue
		}
		runes := []rune(out[i].Content)
		if len(runes) > limit/2 && limit/2 > 64 {
			out[i].Content = string(runes[:limit/2]) + " …[ceiling]"
		}
	}
	return ReinjectSurvival(ensureSystemAndCitations(out, messages, opt), opt.Survival)
}

func ensureSystemAndCitations(compacted, original []model.ChatMessage, opt CompactionOptions) []model.ChatMessage {
	var out []model.ChatMessage
	if len(original) > 0 && original[0].Role == "system" {
		if len(compacted) == 0 || compacted[0].Role != "system" || compacted[0].Content != original[0].Content {
			out = append(out, original[0])
			for _, msg := range compacted {
				if msg.Role == "system" && msg.Name == "" && msg.Content == original[0].Content {
					continue
				}
				out = append(out, msg)
			}
		} else {
			out = compacted
		}
	} else {
		out = compacted
	}
	ids := uniqueStrings(append(opt.EvidenceIDs, collectEvidenceIDs(original)...))
	if len(ids) > 0 && !containsContent(out, "evidence_ids") {
		out = append(out, model.ChatMessage{
			Role: "system", Name: "evidence_ids",
			Content: "Preserved evidence IDs: " + strings.Join(ids, ","),
		})
	}
	return out
}

func ReinjectSurvival(messages []model.ChatMessage, survival map[string]any) []model.ChatMessage {
	if len(survival) == 0 {
		return messages
	}
	msg := survivalMessage(survival)
	filtered := make([]model.ChatMessage, 0, len(messages)+1)
	inserted := false
	for _, item := range messages {
		if item.Name == "compaction_survival" {
			continue
		}
		filtered = append(filtered, item)
		if !inserted && item.Role == "system" && item.Name == "" {
			filtered = append(filtered, msg)
			inserted = true
		}
	}
	if !inserted {
		filtered = append([]model.ChatMessage{msg}, filtered...)
	}
	return filtered
}

func summarizeTurns(messages []model.ChatMessage) string {
	var parts []string
	for _, msg := range messages {
		role := msg.Role
		text := strings.TrimSpace(msg.Content)
		runes := []rune(text)
		if len(runes) > 160 {
			text = string(runes[:160]) + "…"
		}
		if msg.Untrusted {
			text = untrusted.Fence(text)
		}
		if text == "" && len(msg.ToolCalls) > 0 {
			text = "tool_calls:" + strings.Join(toolCallNames(msg.ToolCalls), ",")
		}
		parts = append(parts, role+": "+text)
		if len(parts) >= 12 {
			parts = append(parts, "…")
			break
		}
	}
	return strings.Join(parts, " | ")
}

func collectEvidenceIDs(messages []model.ChatMessage) []string {
	var ids []string
	for _, msg := range messages {
		ids = append(ids, evidenceIDsIn(msg.Content)...)
	}
	return uniqueStrings(ids)
}

func evidenceIDsIn(text string) []string {
	var out []string
	for _, field := range strings.FieldsFunc(text, func(r rune) bool {
		return r == '"' || r == '\'' || r == ' ' || r == ',' || r == '[' || r == ']' || r == '{' || r == '}' || r == ':'
	}) {
		if strings.HasPrefix(field, "ev_") || strings.HasPrefix(field, "evi_") {
			out = append(out, field)
		}
	}
	return uniqueStrings(out)
}

func collectArtifactIDs(messages []model.ChatMessage) []string {
	var out []string
	for _, msg := range messages {
		if id := artifactRefFrom(msg.Content); id != "" {
			out = append(out, id)
		}
	}
	return uniqueStrings(out)
}

func artifactRefFrom(text string) string {
	const key = `"artifact_id":"`
	if i := strings.Index(text, key); i >= 0 {
		rest := text[i+len(key):]
		if j := strings.Index(rest, `"`); j > 0 {
			return rest[:j]
		}
	}
	const key2 = "artifact_id="
	if i := strings.Index(text, key2); i >= 0 {
		rest := text[i+len(key2):]
		end := strings.IndexAny(rest, " ,]\n")
		if end < 0 {
			return rest
		}
		return rest[:end]
	}
	return ""
}

func collectToolNames(messages []model.ChatMessage) []string {
	var out []string
	for _, msg := range messages {
		if msg.Role == "tool" && msg.Name != "" {
			out = append(out, msg.Name)
		}
		out = append(out, toolCallNames(msg.ToolCalls)...)
	}
	return uniqueStrings(out)
}

func toolCallNames(calls []model.ChatToolCall) []string {
	var out []string
	for _, call := range calls {
		out = append(out, call.Function.Name)
	}
	return out
}

func survivalKeys(survival map[string]any) []string {
	var out []string
	for k := range survival {
		out = append(out, k)
	}
	return uniqueStrings(out)
}

func containsContent(messages []model.ChatMessage, needle string) bool {
	for _, msg := range messages {
		if strings.Contains(msg.Content, needle) {
			return true
		}
	}
	return false
}

func CachePrefix(messages []model.ChatMessage) string {
	if len(messages) == 0 {
		return ""
	}
	if messages[0].Role == "system" {
		return messages[0].Content
	}
	return ""
}

func PrefixHash(prefix string) string {
	sum := sha256.Sum256([]byte(prefix))
	return hex.EncodeToString(sum[:])
}

// WarnOnCacheBust reports whether the stable system prefix changed between turns.
func WarnOnCacheBust(previous, current string) bool {
	if previous == "" || current == "" {
		return false
	}
	return previous != current
}

func (r *Runner) MaybeSpill(caseID, toolName, content string, h model.HarnessConfig) string {
	if len(content) <= h.ToolOutputMaxBytes {
		return content
	}
	sum := sha256.Sum256([]byte(content))
	art := model.ToolArtifact{
		ID: ids.New("art"), CaseID: caseID, ToolName: toolName, Bytes: len(content),
		SHA256: hex.EncodeToString(sum[:]), Body: content, CreatedAt: r.host.NowISO(),
	}
	_ = r.host.Save("artifact", art.ID, art)
	preview := content
	runes := []rune(preview)
	if len(runes) > h.ToolOutputPreviewBytes {
		preview = string(runes[:h.ToolOutputPreviewBytes])
	}
	payload := map[string]any{
		"spilled": true, "artifact_id": art.ID, "bytes": art.Bytes, "sha256": art.SHA256,
		"preview": preview, "next_offset": h.ToolOutputPreviewBytes, "tool": toolName,
		"hint": "Call read_artifact with artifact_id, offset, and length to inspect slices.",
	}
	b, _ := json.Marshal(payload)
	r.host.Event("tool_output_spill", map[string]any{"case_id": caseID, "artifact_id": art.ID, "bytes": art.Bytes, "tool": toolName})
	return string(b)
}

func alignTurnCut(messages []model.ChatMessage, cut int) int {
	if cut <= 0 || cut >= len(messages) {
		return cut
	}
	for cut > 0 && messages[cut].Role == "tool" {
		cut--
	}
	if cut > 0 && messages[cut-1].Role == "assistant" && cut < len(messages) && messages[cut].Role == "tool" {
		cut--
	}
	return cut
}

func dropOldestMessageGroup(messages []model.ChatMessage) ([]model.ChatMessage, bool) {
	for i := 0; i < len(messages)-1; i++ {
		if messages[i].Role == "system" {
			continue
		}
		end := i + 1
		if messages[i].Role == "assistant" && len(messages[i].ToolCalls) > 0 {
			for end < len(messages) && messages[end].Role == "tool" {
				end++
			}
		}
		if messages[i].Role == "tool" {
			start := i
			for start > 0 && messages[start-1].Role == "tool" {
				start--
			}
			if start > 0 && messages[start-1].Role == "assistant" && len(messages[start-1].ToolCalls) > 0 {
				i = start - 1
			}
			end = i + 1
			if messages[i].Role == "assistant" && len(messages[i].ToolCalls) > 0 {
				for end < len(messages) && messages[end].Role == "tool" {
					end++
				}
			}
		}
		return append(messages[:i], messages[end:]...), true
	}
	return messages, false
}

// ReadArtifactSlice returns a byte range of a spilled tool artifact.
func (r *Runner) ReadArtifactSlice(artifactID string, offset, length int) (map[string]any, error) {
	return r.ReadArtifactSliceForCase("", artifactID, offset, length)
}

// ReadArtifactSliceForCase returns a slice only when the artifact belongs to the case.
func (r *Runner) ReadArtifactSliceForCase(caseID, artifactID string, offset, length int) (map[string]any, error) {
	raw, err := r.host.Get("artifact", artifactID)
	if err != nil {
		return nil, err
	}
	if raw == nil {
		return nil, fmt.Errorf("unknown artifact %s", artifactID)
	}
	art, err := decodeArtifact(raw)
	if err != nil {
		return nil, err
	}
	if caseID != "" && art.CaseID != caseID {
		return nil, fmt.Errorf("artifact %s does not belong to case %s", artifactID, caseID)
	}
	body := art.Body
	if offset < 0 {
		offset = 0
	}
	if offset > len(body) {
		offset = len(body)
	}
	if length <= 0 {
		length = 512
	}
	end := offset + length
	if end > len(body) {
		end = len(body)
	}
	return map[string]any{
		"artifact_id": art.ID, "offset": offset, "length": end - offset, "bytes": art.Bytes,
		"slice": body[offset:end], "eof": end >= len(body), "sha256": art.SHA256,
	}, nil
}

func (r *Runner) CompactIfNeeded(c model.Case, d model.Domain, messages []model.ChatMessage, survival map[string]any, evidenceIDs []string) ([]model.ChatMessage, CompactionResult) {
	h := HarnessOf(d)
	opt := CompactionOptions{
		ContextTokens: h.ContextTokens, Trigger: h.CompactionTrigger, Target: h.CompactionTarget,
		KeepRecent: 4, Survival: survival, EvidenceIDs: evidenceIDs,
	}
	if fillRatio(messages, h.ContextTokens) < h.CompactionTrigger {
		return messages, CompactionResult{Messages: messages, Tokens: estimateTokens(messages)}
	}
	result := CompactContext(messages, opt)
	result.Messages = r.host.RepairChatToolPairing(result.Messages)
	result.Tokens = estimateTokens(result.Messages)
	r.host.Event("context_compaction", map[string]any{"case_id": c.ID, "tier": result.Tier, "tokens": result.Tokens, "notes": result.Notes})
	return result.Messages, result
}

func redactMessages(messages []model.ChatMessage) []model.ChatMessage {
	out := make([]model.ChatMessage, len(messages))
	for i, msg := range messages {
		msg.Content = redact.Text(msg.Content)
		out[i] = msg
	}
	return out
}
