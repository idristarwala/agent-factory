package model

// Capability is a composable worker bundle: tools, instructions, hooks, and optional compaction survival.
type Capability struct {
	ID                 string                 `json:"id" yaml:"id"`
	Instructions       string                 `json:"instructions,omitempty" yaml:"instructions"`
	Tools              []string               `json:"tools,omitempty" yaml:"tools"`
	InlineTools        []CapabilityTool       `json:"inline_tools,omitempty" yaml:"inline_tools"`
	DeferLoading       bool                   `json:"defer_loading,omitempty" yaml:"defer_loading"`
	WithdrawAfterTools []string               `json:"withdraw_after_tools,omitempty" yaml:"withdraw_after_tools"`
	WithdrawWhenLoaded []string               `json:"withdraw_when_loaded,omitempty" yaml:"withdraw_when_loaded"`
	CompactionSurvival CompactionSurvivalSpec `json:"compaction_survival,omitempty" yaml:"compaction_survival"`
	ModelSettings      map[string]any         `json:"model_settings,omitempty" yaml:"model_settings"`
	Hooks              []string               `json:"hooks,omitempty" yaml:"hooks"`
}

// CapabilityTool is an in-process read-only tool declared on a capability.
type CapabilityTool struct {
	Name        string         `json:"name" yaml:"name"`
	Description string         `json:"description,omitempty" yaml:"description"`
	InputSchema map[string]any `json:"input_schema,omitempty" yaml:"input_schema"`
	ReadOnly    bool           `json:"read_only,omitempty" yaml:"read_only"`
	Result      any            `json:"result,omitempty" yaml:"result"`
}

// CompactionSurvivalSpec names the state keys that must be re-injected after compaction.
type CompactionSurvivalSpec struct {
	KeepLatestBy string   `json:"keep_latest_by,omitempty" yaml:"keep_latest_by"`
	Keys         []string `json:"keys,omitempty" yaml:"keys"`
}

// HarnessConfig holds optional Wave B loop, compaction, and fallback settings.
type HarnessConfig struct {
	ContextTokens          int     `json:"context_tokens,omitempty" yaml:"context_tokens"`
	CompactionTrigger      float64 `json:"compaction_trigger,omitempty" yaml:"compaction_trigger"`
	CompactionTarget       float64 `json:"compaction_target,omitempty" yaml:"compaction_target"`
	ToolOutputMaxBytes     int     `json:"tool_output_max_bytes,omitempty" yaml:"tool_output_max_bytes"`
	ToolOutputPreviewBytes int     `json:"tool_output_preview_bytes,omitempty" yaml:"tool_output_preview_bytes"`
	LoopWindow             int     `json:"loop_window,omitempty" yaml:"loop_window"`
	LoopRepeats            int     `json:"loop_repeats,omitempty" yaml:"loop_repeats"`
	WrapUpRemainingSteps   int     `json:"wrap_up_remaining_steps,omitempty" yaml:"wrap_up_remaining_steps"`
	FallbackProvider       string  `json:"fallback_provider,omitempty" yaml:"fallback_provider"`
	FallbackModel          string  `json:"fallback_model,omitempty" yaml:"fallback_model"`
}

// CaseHarnessState is durable per-case capability and cache state.
type CaseHarnessState struct {
	LoadedCapabilities    []string       `json:"loaded_capabilities,omitempty"`
	WithdrawnCapabilities []string       `json:"withdrawn_capabilities,omitempty"`
	WithdrawnTools        []string       `json:"withdrawn_tools,omitempty"`
	Survival              map[string]any `json:"survival,omitempty"`
	CachePrefix           string         `json:"cache_prefix,omitempty"`
	Compacted             bool           `json:"compacted,omitempty"`
	LoopNudged            bool           `json:"loop_nudged,omitempty"`
	WrapUpInjected        bool           `json:"wrap_up_injected,omitempty"`
}

// ToolArtifact is a spilled oversized tool payload stored outside the prompt.
type ToolArtifact struct {
	ID        string `json:"id"`
	CaseID    string `json:"case_id"`
	ToolName  string `json:"tool_name"`
	Bytes     int    `json:"bytes"`
	SHA256    string `json:"sha256"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
}

// ToolAvailabilityDelta records a mid-run tool list change.
type ToolAvailabilityDelta struct {
	Added     []string `json:"added,omitempty"`
	Withdrawn []string `json:"withdrawn,omitempty"`
	Reason    string   `json:"reason,omitempty"`
}
