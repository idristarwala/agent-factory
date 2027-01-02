// Package model holds the system-model concepts. Names follow the design paper.
package model

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/checks"
)

type EvidenceStatus string

const (
	EvidencePresent EvidenceStatus = "present"
	EvidenceAbsent  EvidenceStatus = "absent"
	EvidenceUnknown EvidenceStatus = "unknown"
	EvidenceFailed  EvidenceStatus = "failed"
)

func (s EvidenceStatus) Valid() bool {
	switch s {
	case EvidencePresent, EvidenceAbsent, EvidenceUnknown, EvidenceFailed:
		return true
	default:
		return false
	}
}

// Known is true only when the source supplied a value. Missing knowledge is not knowledge.
func (s EvidenceStatus) Known() bool { return s == EvidencePresent }

// CollapseMissing is forbidden. Tests use it to prove the four states stay distinct.
func CollapseMissing(status EvidenceStatus) error {
	return fmt.Errorf("evidence state %s must stay distinct; missing knowledge is not knowledge", status)
}

type CaseCondition string

const (
	CaseInProgress        CaseCondition = "in_progress"
	CaseWaitingForPerson  CaseCondition = "waiting_for_person"
	CaseWaitingForOutside CaseCondition = "waiting_for_outside"
	CaseCompleted         CaseCondition = "completed"
	CaseFailed            CaseCondition = "failed"
	CaseCancelled         CaseCondition = "cancelled"
)

func (c CaseCondition) Open() bool {
	return c == CaseInProgress || c == CaseWaitingForPerson || c == CaseWaitingForOutside
}

type LessonKind string

const (
	LessonPolicy   LessonKind = "policy"
	LessonJudgment LessonKind = "judgment"
)

type LessonState string

const (
	LessonCaptured        LessonState = "captured"
	LessonUnderstood      LessonState = "understood"
	LessonUnderAssessment LessonState = "under_assessment"
	LessonOnTrial         LessonState = "on_trial"
	LessonHeld            LessonState = "held"
	LessonActive          LessonState = "active"
	LessonPaused          LessonState = "paused"
	LessonClosed          LessonState = "closed"
)

type Reversibility string

const (
	RestoredExactly Reversibility = "restored_exactly"
	OffsetOnly      Reversibility = "offset_only"
	Irreversible    Reversibility = "irreversible"
)

type ActionState string

const (
	ActionProposed              ActionState = "proposed"
	ActionPendingSecondApproval ActionState = "pending_second_approval"
	ActionAuthorized            ActionState = "authorized"
	ActionVoid                  ActionState = "void"
	ActionSent                  ActionState = "sent"
	ActionConfirmed             ActionState = "confirmed"
	ActionDidNotHappen          ActionState = "did_not_happen"
	ActionUnknown               ActionState = "unknown"
	ActionUndone                ActionState = "undone"
	ActionShadowed              ActionState = "shadowed"
)

// Unsent reports whether the action still waits, so it can be withdrawn.
func (s ActionState) Unsent() bool {
	return s == ActionProposed || s == ActionPendingSecondApproval || s == ActionAuthorized
}

const (
	ModeLive     = "live"
	ModePractice = "practice"
	ModeShadow   = "shadow"

	TeamSingle      = "single"
	TeamSpecialists = "specialists"

	GatePassed       = "passed"
	GateFailed       = "failed"
	GateInconclusive = "inconclusive"
	GateOverridden   = "overridden"
)

func NormalizeExecutionMode(mode string) string {
	switch mode {
	case "", ModeLive:
		return ModeLive
	case ModePractice, ModeShadow:
		return ModePractice
	default:
		return mode
	}
}

func ValidExecutionMode(mode string) bool {
	switch NormalizeExecutionMode(mode) {
	case ModeLive, ModePractice:
		return true
	default:
		return false
	}
}

func PracticeMode(mode string) bool {
	return NormalizeExecutionMode(mode) == ModePractice
}

type ReceiptOutcome string

const (
	ReceiptConfirmed    ReceiptOutcome = "confirmed"
	ReceiptDidNotHappen ReceiptOutcome = "did_not_happen"
	ReceiptUnknown      ReceiptOutcome = "unknown"
)

type CheckFinding string

const (
	CheckPassed       CheckFinding = "passed"
	CheckFailed       CheckFinding = "failed"
	CheckCouldNotTell CheckFinding = "could_not_tell"
)

type Sensitivity string

const (
	SensitivityPublic   Sensitivity = "public"
	SensitivityInternal Sensitivity = "internal"
	SensitivityPrivate  Sensitivity = "private"
	SensitivitySecret   Sensitivity = "secret"
)

type FeedbackOutcome string

const (
	FeedbackApplied  FeedbackOutcome = "applied"
	FeedbackAsked    FeedbackOutcome = "asked"
	FeedbackHeld     FeedbackOutcome = "held"
	FeedbackDeclined FeedbackOutcome = "declined"
)

type AnswerKind string

const (
	AnswerGiven        AnswerKind = "answer"
	AnswerCannotAnswer AnswerKind = "cannot_answer"
)

type Person struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Authorities       []string `json:"authorities"`
	DomainIDs         []string `json:"domain_ids,omitempty"`
	Skills            []string `json:"skills,omitempty"`
	Email             string   `json:"email,omitempty"`
	OIDCSubject       string   `json:"oidc_subject,omitempty"`
	OIDCAuthorities   []string `json:"oidc_authorities,omitempty"`
	OIDCRolesRecorded bool     `json:"oidc_roles_recorded"`
}

// ScoringConfig selects exact or numeric forecast scoring for a domain or field.
type ScoringConfig struct {
	Mode          string   `json:"mode,omitempty" yaml:"mode"`
	Metric        string   `json:"metric,omitempty" yaml:"metric"`
	AbsTolerance  *float64 `json:"abs_tolerance,omitempty" yaml:"abs_tolerance"`
	RelTolerance  *float64 `json:"rel_tolerance,omitempty" yaml:"rel_tolerance"`
	Scale         *float64 `json:"scale,omitempty" yaml:"scale"`
	Quantile      *float64 `json:"quantile,omitempty" yaml:"quantile"`
	CensorPolicy  string   `json:"censor_policy,omitempty" yaml:"censor_policy"`
	MissingPolicy string   `json:"missing_policy,omitempty" yaml:"missing_policy"`
	// MinSkill is how much lower a numeric design's error must be than repeating
	// today's value. Empty means the default of 10%.
	MinSkill *float64 `json:"min_skill,omitempty" yaml:"min_skill"`
}

// AnswerField declares one named output on a multi-field domain.
type AnswerField struct {
	Name        string         `json:"name" yaml:"name"`
	Type        string         `json:"type" yaml:"type"`
	Required    bool           `json:"required" yaml:"required"`
	Description string         `json:"description,omitempty" yaml:"description"`
	Enum        []string       `json:"enum,omitempty" yaml:"enum"`
	Min         *float64       `json:"min,omitempty" yaml:"min"`
	Max         *float64       `json:"max,omitempty" yaml:"max"`
	Pattern     string         `json:"pattern,omitempty" yaml:"pattern"`
	Scoring     *ScoringConfig `json:"scoring,omitempty" yaml:"scoring"`
	Unordered   bool           `json:"unordered,omitempty" yaml:"unordered"`
}

// FieldProposal is one named value on a multi-field proposal.
type FieldProposal struct {
	Name          string   `json:"name"`
	Value         any      `json:"value"`
	Reason        string   `json:"reason"`
	CitedEvidence []string `json:"cited_evidence"`
}

// FieldDecision is a reviewer's independent verdict on one proposed field.
type FieldDecision struct {
	Field          string `json:"field"`
	Verdict        string `json:"verdict"`
	ProposedValue  any    `json:"proposed_value,omitempty"`
	CorrectedValue any    `json:"corrected_value,omitempty"`
	ReviewerID     string `json:"reviewer_id"`
	Rationale      string `json:"rationale,omitempty"`
	DecidedAt      string `json:"decided_at"`
}

type Domain struct {
	ID             string              `json:"id"`
	Goal           string              `json:"goal"`
	CaseDefinition string              `json:"case_definition"`
	AllowedAnswers []string            `json:"allowed_answers"`
	AnswerFields   []AnswerField       `json:"answer_fields,omitempty"`
	AllowedActions []string            `json:"allowed_actions"`
	Authorities    map[string][]string `json:"authorities"`
	Risk           string              `json:"risk"`
	SpendingLimit  float64             `json:"spending_limit"`
	// UnlimitedSpending means an owner chose to have no spending limit. A limit
	// of zero never means that.
	UnlimitedSpending            bool                   `json:"unlimited_spending,omitempty"`
	HMax                         float64                `json:"h_max"`
	ExpertTimeLimit              float64                `json:"expert_time_limit"`
	CannotAnswerScore            float64                `json:"cannot_answer_score"`
	PersonMustDecideScore        float64                `json:"person_must_decide_score"`
	PersonRequired               *PersonRequired        `json:"person_required,omitempty"`
	PackID                       string                 `json:"pack_id"`
	PackVersion                  string                 `json:"pack_version"`
	CurrentConfigurationID       string                 `json:"current_configuration_id,omitempty"`
	MaxAttempts                  int                    `json:"max_attempts"`
	DecisionChangeRuns           int                    `json:"decision_change_runs"`
	RandomReviewRate             float64                `json:"random_review_rate"`
	RequireTargetStateForPreview bool                   `json:"require_target_state_for_preview"`
	HighRiskRequiresTwoPeople    bool                   `json:"high_risk_requires_two_people"`
	Words                        map[string]string      `json:"words,omitempty"`
	Examples                     []map[string]any       `json:"examples,omitempty"`
	Sources                      []map[string]any       `json:"sources,omitempty"`
	Checks                       []map[string]any       `json:"checks,omitempty"`
	UnitCosts                    map[string]float64     `json:"unit_costs,omitempty"`
	HourlyReviewCost             float64                `json:"hourly_review_cost"`
	Disabled                     bool                   `json:"disabled"`
	DomainVersion                string                 `json:"domain_version,omitempty"`
	Skill                        string                 `json:"skill,omitempty"`
	OfflineRules                 []map[string]any       `json:"offline_rules,omitempty"`
	MCP                          []MCPServer            `json:"mcp,omitempty"`
	MaxToolSteps                 int                    `json:"max_tool_steps,omitempty"`
	MaxTurns                     int                    `json:"max_turns,omitempty"`
	MaxTokens                    int                    `json:"max_tokens,omitempty"`
	MCPReadOnly                  bool                   `json:"mcp_read_only,omitempty"`
	MutatingTools                []string               `json:"mutating_tools,omitempty"`
	ReadOnlyTools                []string               `json:"read_only_tools,omitempty"`
	ToolTimeoutSeconds           float64                `json:"tool_timeout_seconds,omitempty"`
	DomainDir                    string                 `json:"domain_dir,omitempty"`
	ExecutionMode                string                 `json:"execution_mode,omitempty"`
	TeamMode                     string                 `json:"team_mode,omitempty"`
	RequestedTeamMode            string                 `json:"requested_team_mode,omitempty"`
	Specialists                  []SpecialistTemplate   `json:"specialists,omitempty"`
	SpecialistPolicy             SpecialistPolicy       `json:"specialist_policy,omitempty"`
	AdversarialVerifier          AdversarialVerifier    `json:"adversarial_verifier,omitempty"`
	Escalation                   EscalationConfig       `json:"escalation,omitempty"`
	SwarmPolicy                  SwarmPolicy            `json:"swarm_policy,omitempty"`
	BaselineGate                 *BaselineGate          `json:"baseline_gate,omitempty"`
	TeamOverrideReason           string                 `json:"team_override_reason,omitempty"`
	TeamOverriddenBy             string                 `json:"team_overridden_by,omitempty"`
	DecisionMemory               DecisionMemoryConfig   `json:"decision_memory,omitempty"`
	Memory                       MemoryConfig           `json:"memory,omitempty"`
	Triggers                     []TriggerSpec          `json:"triggers,omitempty"`
	DownstreamDomains            []PipelineLink         `json:"downstream_domains,omitempty"`
	PipelineLinks                []PipelineLink         `json:"pipeline_links,omitempty"`
	PinnedAddons                 []string               `json:"pinned_addons,omitempty"`
	Extends                      []string               `json:"extends,omitempty"`
	Provenance                   *DomainProvenance      `json:"provenance,omitempty"`
	Capabilities                 []Capability           `json:"capabilities,omitempty"`
	Harness                      HarnessConfig          `json:"harness,omitempty"`
	TaintPolicy                  TaintPolicy            `json:"taint_policy,omitempty"`
	ReviewOps                    ReviewOpsConfig        `json:"review_ops,omitempty"`
	Arbiter                      ArbiterConfig          `json:"arbiter,omitempty"`
	CodeMode                     CodeModeConfig         `json:"code_mode,omitempty"`
	FallbackChain                []FallbackHop          `json:"fallback_chain,omitempty"`
	RolePrompts                  map[string]string      `json:"role_prompts,omitempty"`
	ActionTargets                []ActionTarget         `json:"action_targets,omitempty"`
	Scoring                      *ScoringConfig         `json:"scoring,omitempty"`
	OutcomePull                  *OutcomePullConfig     `json:"outcome_pull,omitempty"`
	UnknownAvailability          string                 `json:"unknown_availability,omitempty"`
	HarmPolicy                   HarmPolicy             `json:"harm_policy,omitempty"`
	Discovery                    DiscoveryPolicy        `json:"discovery,omitempty"`
	GovernanceMode               string                 `json:"governance_mode,omitempty"`
	DeferredPolicy               DeferredPolicy         `json:"deferred_policy,omitempty"`
	PatternMonitor               PatternMonitorConfig   `json:"pattern_monitor,omitempty"`
	PatternVocab                 PatternVocab           `json:"pattern_vocab,omitempty"`
	DoneCriteria                 *DoneCriteria          `json:"done_criteria,omitempty"`
	Replication                  ReplicationPolicy      `json:"replication,omitempty"`
	Replay                       ReplayPolicy           `json:"replay,omitempty"`
	TriageCascade                *TriageCascade         `json:"triage_cascade,omitempty"`
	Intake                       *IntakeConfig          `json:"intake,omitempty"`
	TrustLadder                  TrustLadderConfig      `json:"trust_ladder,omitempty"`
	Critic                       CriticConfig           `json:"critic,omitempty"`
	ToolGuardrail                checks.InjectionConfig `json:"tool_guardrail,omitempty"`
	CommandPolicy                CommandPolicy          `json:"command_policy,omitempty"`
	EdgeCompress                 EdgeCompressConfig     `json:"edge_compress,omitempty"`
	WebSearch                    WebSearchConfig        `json:"web_search,omitempty"`
	OutcomeAutonomy              OutcomeAutonomyConfig  `json:"outcome_autonomy,omitempty"`
}

// PersonRequired names answer conditions that must wait for a person.
// Modes defaults to hybrid and human_governed. A match wins over a standing permission.
type PersonRequired struct {
	Modes []string       `json:"modes,omitempty" yaml:"modes"`
	When  map[string]any `json:"when,omitempty" yaml:"when"`
}

// WebSearchConfig lets a domain's agents search the web.
type WebSearchConfig struct {
	Enabled bool `json:"enabled,omitempty" yaml:"enabled"`
}

// WebSearch is one search an agent ran while working on a case.
type WebSearch struct {
	ID       string   `json:"id"`
	CaseID   string   `json:"case_id"`
	Provider string   `json:"provider"`
	Model    string   `json:"model"`
	Query    string   `json:"query"`
	Queries  []string `json:"queries,omitempty"`
	// SuggestionsHTML must be shown next to the results.
	SuggestionsHTML string      `json:"suggestions_html,omitempty"`
	Sources         []WebSource `json:"sources"`
	CreatedAt       string      `json:"created_at"`
}

// WebSource is a web page an answer can cite by ID. Passages are the statements
// the search tied to it.
type WebSource struct {
	ID       string   `json:"id"`
	URL      string   `json:"url"`
	Title    string   `json:"title,omitempty"`
	Passages []string `json:"passages,omitempty"`
}

// EdgeCompressConfig is the domain opt-in for prompt-cache-safe tool compression.
type EdgeCompressConfig struct {
	Enabled        bool   `json:"enabled,omitempty" yaml:"enabled"`
	ByteThreshold  int    `json:"byte_threshold,omitempty" yaml:"byte_threshold"`
	TimeoutMS      int    `json:"timeout_ms,omitempty" yaml:"timeout_ms"`
	Model          string `json:"model,omitempty" yaml:"model"`
	MaxOutputChars int    `json:"max_output_chars,omitempty" yaml:"max_output_chars"`
}

// CommandPolicy is the domain-declared AST shell policy for MCP stdio commands.
type CommandPolicy struct {
	Default string        `json:"default,omitempty" yaml:"default"`
	Rules   []CommandRule `json:"rules,omitempty" yaml:"rules"`
}

// CommandRule is one deny, ask, or allow command pattern.
type CommandRule struct {
	Pattern string `json:"pattern" yaml:"pattern"`
	Action  string `json:"action" yaml:"action"`
}

// PatternVocab is the domain-declared slice, mechanism, time, and mapping contract.
// Packs own these names. The engine and generic harness read them; they do not hard-code field vocabularies.
type PatternVocab struct {
	Field        string            `json:"field,omitempty" yaml:"field"`
	Retail       bool              `json:"retail,omitempty" yaml:"retail"`
	SliceKeys    []string          `json:"slice_keys,omitempty" yaml:"slice_keys"`
	Mechanisms   []string          `json:"mechanisms,omitempty" yaml:"mechanisms"`
	TimeFields   []string          `json:"time_fields,omitempty" yaml:"time_fields"`
	DataMappings map[string]string `json:"data_mappings,omitempty" yaml:"data_mappings"`
	Tasks        []string          `json:"tasks,omitempty" yaml:"tasks"`
	Fixture      string            `json:"fixture,omitempty" yaml:"fixture"`
	NullFixture  string            `json:"null_fixture,omitempty" yaml:"null_fixture"`
	Detectors    []PatternDetector `json:"detectors,omitempty" yaml:"detectors"`
	// Tools limits which forecasting tools the domain's agents get. Empty allows all of them.
	Tools []string `json:"tools,omitempty" yaml:"tools"`
}

// PatternDetector is a domain-independent rule a pack can bind to its own columns.
type PatternDetector struct {
	Mechanism string   `json:"mechanism,omitempty" yaml:"mechanism"`
	GroupBy   []string `json:"group_by,omitempty" yaml:"group_by"`
	Metric    string   `json:"metric,omitempty" yaml:"metric"`
	Rule      string   `json:"rule,omitempty" yaml:"rule"`
	Threshold float64  `json:"threshold,omitempty" yaml:"threshold"`
	MinRun    int      `json:"min_run,omitempty" yaml:"min_run"`
}

// DeferredPolicy controls human-approval pauses in hybrid governance.
type DeferredPolicy struct {
	TimeoutSeconds int    `json:"timeout_seconds,omitempty" yaml:"timeout_seconds"`
	Fallback       string `json:"fallback,omitempty" yaml:"fallback"`
}

// PatternMonitorConfig schedules revalidation of confirmed patterns.
type PatternMonitorConfig struct {
	Enabled          bool    `json:"enabled,omitempty" yaml:"enabled"`
	MinSamples       int     `json:"min_samples,omitempty" yaml:"min_samples"`
	WeakenWindows    int     `json:"weaken_windows,omitempty" yaml:"weaken_windows"`
	ExpireWindows    int     `json:"expire_windows,omitempty" yaml:"expire_windows"`
	PauseOnExpire    bool    `json:"pause_on_expire,omitempty" yaml:"pause_on_expire"`
	LessonTTLSeconds int     `json:"lesson_ttl_seconds,omitempty" yaml:"lesson_ttl_seconds"`
	Webhook          string  `json:"webhook,omitempty" yaml:"webhook"`
	Alpha            float64 `json:"alpha,omitempty" yaml:"alpha"`
}

// OutcomePullConfig names sources the scheduler reads for realized actuals.
type OutcomePullConfig struct {
	Enabled         bool     `json:"enabled,omitempty" yaml:"enabled"`
	Sources         []string `json:"sources,omitempty" yaml:"sources"`
	IntervalSeconds int      `json:"interval_seconds,omitempty" yaml:"interval_seconds"`
}

// HarmPolicy configures strict or bounded lesson-assessment harm.
type HarmPolicy struct {
	Strict      *bool   `json:"strict,omitempty" yaml:"strict,omitempty"`
	MaxHarmRate float64 `json:"max_harm_rate,omitempty" yaml:"max_harm_rate,omitempty"`
	MaxCaseHarm float64 `json:"max_case_harm,omitempty" yaml:"max_case_harm,omitempty"`
	Alpha       float64 `json:"alpha,omitempty" yaml:"alpha,omitempty"`
}

// DiscoveryPolicy configures multiple-comparison correction, holdout splits,
// and matched-control validation for pattern discovery.
type DiscoveryPolicy struct {
	Correction      string   `json:"correction,omitempty" yaml:"correction,omitempty"`
	Alpha           float64  `json:"alpha,omitempty" yaml:"alpha,omitempty"`
	MatchDimensions []string `json:"match_dimensions,omitempty" yaml:"match_dimensions,omitempty"`
	SliceKey        string   `json:"slice_key,omitempty" yaml:"slice_key,omitempty"`
	MinControls     int      `json:"min_controls,omitempty" yaml:"min_controls,omitempty"`
	Chronological   bool     `json:"chronological,omitempty" yaml:"chronological,omitempty"`
	MinHoldoutCases int      `json:"min_holdout_cases,omitempty" yaml:"min_holdout_cases,omitempty"`
}

// ActionTarget is an operator-declared outside system persisted with the domain
// so Factory.Open can re-register it after a restart or on another worker node.
type ActionTarget struct {
	Name           string            `json:"name" yaml:"name"`
	Kind           string            `json:"kind" yaml:"kind"`
	URL            string            `json:"url" yaml:"url"`
	StateURL       string            `json:"state_url,omitempty" yaml:"state_url"`
	LookupURL      string            `json:"lookup_url,omitempty" yaml:"lookup_url"`
	Token          string            `json:"token,omitempty" yaml:"token"`
	Headers        map[string]string `json:"headers,omitempty" yaml:"headers"`
	TimeoutSeconds float64           `json:"timeout_seconds,omitempty" yaml:"timeout_seconds"`
	Transport      string            `json:"transport,omitempty" yaml:"transport"`
	Command        string            `json:"command,omitempty" yaml:"command"`
	Args           []string          `json:"args,omitempty" yaml:"args"`
	Tool           string            `json:"tool,omitempty" yaml:"tool"`
	StateTool      string            `json:"state_tool,omitempty" yaml:"state_tool"`
	LookupTool     string            `json:"lookup_tool,omitempty" yaml:"lookup_tool"`
	UndoURL        string            `json:"undo_url,omitempty" yaml:"undo_url"`
	ReadbackURL    string            `json:"readback_url,omitempty" yaml:"readback_url"`
	UndoTool       string            `json:"undo_tool,omitempty" yaml:"undo_tool"`
	Path           string            `json:"path,omitempty" yaml:"path"`
}

// ArbiterConfig is the optional cold skeptical verifier that runs before autonomous actions.
type ArbiterConfig struct {
	ColdVerifier     bool   `json:"cold_verifier,omitempty" yaml:"cold_verifier"`
	Provider         string `json:"provider,omitempty" yaml:"provider"`
	Model            string `json:"model,omitempty" yaml:"model"`
	MaxContestRounds int    `json:"max_contest_rounds,omitempty" yaml:"max_contest_rounds"`
	OfflineVerdict   string `json:"offline_verdict,omitempty" yaml:"offline_verdict"`
}

// CodeModeConfig enables a sandboxed batch tool script.
type CodeModeConfig struct {
	Enabled    bool `json:"enabled,omitempty" yaml:"enabled"`
	TimeoutMS  int  `json:"timeout_ms,omitempty" yaml:"timeout_ms"`
	CPUSeconds int  `json:"cpu_seconds,omitempty" yaml:"cpu_seconds"`
	MemoryMB   int  `json:"memory_mb,omitempty" yaml:"memory_mb"`
	MaxSteps   int  `json:"max_steps,omitempty" yaml:"max_steps"`
	MaxRows    int  `json:"max_rows,omitempty" yaml:"max_rows"`
	Analytics  bool `json:"analytics,omitempty" yaml:"analytics"`
}

// FallbackHop is one secondary provider in a domain fallback chain.
type FallbackHop struct {
	Provider string `json:"provider,omitempty" yaml:"provider"`
	Model    string `json:"model,omitempty" yaml:"model"`
	BaseURL  string `json:"base_url,omitempty" yaml:"base_url"`
}

// ReviewOpsConfig controls claiming, SLA escalation, calibration, and review notifications.
type ReviewOpsConfig struct {
	ClaimLeaseSeconds int                `json:"claim_lease_seconds,omitempty" yaml:"claim_lease_seconds"`
	CalibrationRate   float64            `json:"calibration_rate,omitempty" yaml:"calibration_rate"`
	SLAHours          map[string]float64 `json:"sla_hours,omitempty" yaml:"sla_hours"`
	NotifyWebhook     string             `json:"notify_webhook,omitempty" yaml:"notify_webhook"`
	NotifySlack       string             `json:"notify_slack,omitempty" yaml:"notify_slack"`
	NotifyEmail       string             `json:"notify_email,omitempty" yaml:"notify_email"`
}

// TaintPolicy decides how a run reacts after none-authority data enters context.
type TaintPolicy struct {
	BlockWriteTools bool `json:"block_write_tools,omitempty" yaml:"block_write_tools"`
	RequireApproval bool `json:"require_approval,omitempty" yaml:"require_approval"`
}

func (p TaintPolicy) Validate() error {
	return nil
}

func (p TaintPolicy) BlocksWrites() bool {
	return true
}

// DomainProvenance records extends layers and prompt composition for operators.
type DomainProvenance struct {
	Chain         []DomainProvenanceLayer `json:"chain,omitempty"`
	SkillSections []DomainSkillSection    `json:"skill_sections,omitempty"`
	RolePrompts   []DomainSkillSection    `json:"role_prompts,omitempty"`
}

// DomainProvenanceLayer is one pack that contributed to the loaded domain.
type DomainProvenanceLayer struct {
	Ref     string `json:"ref,omitempty"`
	Dir     string `json:"dir,omitempty"`
	ID      string `json:"id,omitempty"`
	Version string `json:"version,omitempty"`
	Hash    string `json:"hash,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Digest  string `json:"digest,omitempty"`
	Depth   int    `json:"depth"`
	Remote  bool   `json:"remote,omitempty"`
}

// DomainSkillSection records which pack contributed a prompt fragment.
type DomainSkillSection struct {
	Source string `json:"source,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Role   string `json:"role,omitempty"`
	Hash   string `json:"hash,omitempty"`
}

// DecisionMemoryConfig toggles retrieval of similar settled cases before Propose.
type DecisionMemoryConfig struct {
	Enabled            bool               `json:"enabled" yaml:"enabled"`
	TopK               int                `json:"top_k,omitempty" yaml:"top_k"`
	MinSimilarity      float64            `json:"min_similarity,omitempty" yaml:"min_similarity"`
	FieldWeights       map[string]float64 `json:"field_weights,omitempty" yaml:"field_weights"`
	Embeddings         EmbeddingConfig    `json:"embeddings,omitempty" yaml:"embeddings"`
	ConfigVersionDecay float64            `json:"config_version_decay,omitempty" yaml:"config_version_decay"`
}

// EmbeddingConfig optionally blends pluggable vector similarity into precedent retrieval.
type EmbeddingConfig struct {
	Enabled bool   `json:"enabled" yaml:"enabled"`
	Dim     int    `json:"dim,omitempty" yaml:"dim"`
	Model   string `json:"model,omitempty" yaml:"model"`
}

// MemoryConfig governs the virtual /memories interface and hygiene loop.
type MemoryConfig struct {
	Enabled           bool    `json:"enabled" yaml:"enabled"`
	GovernanceMode    string  `json:"governance_mode,omitempty" yaml:"governance_mode"`
	MaxActive         int     `json:"max_active,omitempty" yaml:"max_active"`
	RecallTokenBudget int     `json:"recall_token_budget,omitempty" yaml:"recall_token_budget"`
	TTLSeconds        int     `json:"ttl_seconds,omitempty" yaml:"ttl_seconds"`
	UnusedCiteLimit   int     `json:"unused_cite_limit,omitempty" yaml:"unused_cite_limit"`
	PromotionRateCap  int     `json:"promotion_rate_cap,omitempty" yaml:"promotion_rate_cap"`
	BlastRadiusCap    int     `json:"blast_radius_cap,omitempty" yaml:"blast_radius_cap"`
	HarmRateThreshold float64 `json:"harm_rate_threshold,omitempty" yaml:"harm_rate_threshold"`
	MinRecallForHarm  int     `json:"min_recall_for_harm,omitempty" yaml:"min_recall_for_harm"`
}

const (
	GovernanceAutonomous    = "autonomous"
	GovernanceHybrid        = "hybrid"
	GovernanceHumanGoverned = "human_governed"

	TrustHumanSettled   = "human_settled"
	TrustReplayVerified = "replay_verified"
	TrustAgentProposed  = "agent_proposed"

	MemoryKindLesson        = "lesson"
	MemoryKindPrecedent     = "precedent"
	MemoryKindAntiPrecedent = "anti_precedent"
	MemoryKindProposal      = "proposal"
	MemoryKindArchive       = "archive"
)

// MemoryRecord is one virtual /memories file backed by SQLite or PostgreSQL.
type MemoryRecord struct {
	ID                string  `json:"id"`
	DomainID          string  `json:"domain_id"`
	Path              string  `json:"path"`
	Kind              string  `json:"kind"`
	Body              string  `json:"body"`
	TrustTier         string  `json:"trust_tier"`
	SourceCaseID      string  `json:"source_case_id,omitempty"`
	EvidenceHash      string  `json:"evidence_hash,omitempty"`
	CreatedBy         string  `json:"created_by,omitempty"`
	CreatedAt         string  `json:"created_at"`
	UpdatedAt         string  `json:"updated_at"`
	Quarantined       bool    `json:"quarantined"`
	Archived          bool    `json:"archived"`
	RecalledCount     int     `json:"recalled_count"`
	CitedCount        int     `json:"cited_count"`
	HelpfulCount      int     `json:"helpful_count"`
	HarmfulCount      int     `json:"harmful_count"`
	UtilityScore      float64 `json:"utility_score"`
	ConfigurationID   string  `json:"configuration_id,omitempty"`
	PolicyAltering    bool    `json:"policy_altering,omitempty"`
	RecommendedAnswer any     `json:"recommended_answer,omitempty"`
}

// AntiPrecedent records a rejected proposed value and the human correction rationale.
type AntiPrecedent struct {
	ID            string `json:"id"`
	DomainID      string `json:"domain_id"`
	CaseID        string `json:"case_id"`
	ProposalID    string `json:"proposal_id,omitempty"`
	RejectedValue any    `json:"rejected_value"`
	Rationale     string `json:"rationale"`
	ActorID       string `json:"actor_id,omitempty"`
	CreatedAt     string `json:"created_at"`
	EvidenceHash  string `json:"evidence_hash,omitempty"`
}

// MemoryRecall is one injection or tool fetch of a memory on a case.
type MemoryRecall struct {
	ID        string `json:"id"`
	DomainID  string `json:"domain_id"`
	CaseID    string `json:"case_id"`
	MemoryID  string `json:"memory_id"`
	Source    string `json:"source"`
	CreatedAt string `json:"created_at"`
}

// MemoryEmbedding stores a vector for one memory or settled case.
type MemoryEmbedding struct {
	ID              string    `json:"id"`
	DomainID        string    `json:"domain_id"`
	ConfigurationID string    `json:"configuration_id,omitempty"`
	Vector          []float64 `json:"vector"`
	CreatedAt       string    `json:"created_at"`
}

// TriggerSpec is a domain-declared schedule or signed webhook. Domain files may
// set Secret, but it is never written back out. See trigger_spec.go.
type TriggerSpec struct {
	ID              string         `json:"id" yaml:"id"`
	Kind            string         `json:"kind" yaml:"kind"`
	Enabled         *bool          `json:"enabled,omitempty" yaml:"enabled"`
	Cron            string         `json:"cron,omitempty" yaml:"cron"`
	IntervalSeconds int            `json:"interval_seconds,omitempty" yaml:"interval_seconds"`
	Secret          string         `json:"-" yaml:"secret"`
	HasSecret       bool           `json:"has_secret,omitempty" yaml:"-"`
	ItemID          string         `json:"item_id,omitempty" yaml:"item_id"`
	Input           map[string]any `json:"input,omitempty" yaml:"input"`
	ReplayWindowSec int            `json:"replay_window_seconds,omitempty" yaml:"replay_window_seconds"`
	RawHMACCompat   bool           `json:"raw_hmac_compat,omitempty" yaml:"raw_hmac_compat"`
}

// SpecialistTemplate is a domain-declared specialist role the coordinator may spawn.
type SpecialistTemplate struct {
	ID            string           `json:"id" yaml:"id"`
	Role          string           `json:"role" yaml:"role"`
	Prompt        string           `json:"prompt" yaml:"prompt"`
	Tools         []string         `json:"tools,omitempty" yaml:"tools"`
	ModelTier     string           `json:"model_tier,omitempty" yaml:"model_tier"`
	OfflineAnswer any              `json:"offline_answer,omitempty" yaml:"offline_answer"`
	OfflineRules  []map[string]any `json:"offline_rules,omitempty" yaml:"offline_rules"`
	Owns          []string         `json:"owns,omitempty" yaml:"owns"`
	MustNotTouch  []string         `json:"must_not_touch,omitempty" yaml:"must_not_touch"`
	DoneCriteria  []string         `json:"done_criteria,omitempty" yaml:"done_criteria"`
	// Reports set to "finding" makes the agent report one finding for the
	// coordinator to combine, instead of answering the whole case.
	Reports string `json:"reports,omitempty" yaml:"reports"`
	// After names the agents this one waits for. It reads their reports before
	// it starts. Agents that wait for nobody start together.
	After []string `json:"after,omitempty" yaml:"after"`
	// CreatedBy is steward or coordinator for an agent the factory made itself.
	CreatedBy string `json:"created_by,omitempty" yaml:"-"`
}

// SpecialistPolicy holds hard per-case caps and the single-agent promotion gate.
type SpecialistPolicy struct {
	MaxSpecialists        int     `json:"max_specialists,omitempty" yaml:"max_specialists"`
	MaxTotalTokens        int     `json:"max_total_tokens,omitempty" yaml:"max_total_tokens"`
	MaxCostUSD            float64 `json:"max_cost_usd,omitempty" yaml:"max_cost_usd"`
	MaxTurnsPerSpecialist int     `json:"max_turns_per_specialist,omitempty" yaml:"max_turns_per_specialist"`
	MaxWallTimeSeconds    float64 `json:"max_wall_time_seconds,omitempty" yaml:"max_wall_time_seconds"`
	RequireBaselineGate   *bool   `json:"require_baseline_gate,omitempty" yaml:"require_baseline_gate"`
	MinHeldOutCases       int     `json:"min_held_out_cases,omitempty" yaml:"min_held_out_cases"`
	MinAccuracyDelta      float64 `json:"min_accuracy_delta,omitempty" yaml:"min_accuracy_delta"`
	Synthesize            string  `json:"synthesize,omitempty" yaml:"synthesize"`
	MaxConcurrency        int     `json:"max_concurrency,omitempty" yaml:"max_concurrency"`
	// MaxRounds above 1 lets the coordinator read the reports and add agents
	// while a case is running. Every other cap still applies.
	MaxRounds int `json:"max_rounds,omitempty" yaml:"max_rounds"`
}

// BaselineGate is the stored head-to-head specialist vs single-agent report.
type BaselineGate struct {
	Status              string           `json:"status"`
	DomainID            string           `json:"domain_id"`
	CaseCount           int              `json:"case_count"`
	SingleAccuracy      float64          `json:"single_accuracy"`
	SpecialistAccuracy  float64          `json:"specialist_accuracy"`
	AccuracyDelta       float64          `json:"accuracy_delta"`
	SingleCost          float64          `json:"single_cost"`
	SpecialistCost      float64          `json:"specialist_cost"`
	SingleLatencyMS     float64          `json:"single_latency_ms"`
	SpecialistLatencyMS float64          `json:"specialist_latency_ms"`
	Cases               []map[string]any `json:"cases,omitempty"`
	OverrideReason      string           `json:"override_reason,omitempty"`
	OverriddenBy        string           `json:"overridden_by,omitempty"`
	EvaluatedAt         string           `json:"evaluated_at"`
	Fingerprint         string           `json:"fingerprint,omitempty"`
}

type MCPServer struct {
	Name          string            `json:"name"`
	Transport     string            `json:"transport"`
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	URL           string            `json:"url,omitempty"`
	ReadOnlyTools []string          `json:"read_only_tools,omitempty"`
	TokenEnv      string            `json:"token_env,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	HeadersEnv    map[string]string `json:"headers_env,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	InheritEnv    bool              `json:"inherit_env,omitempty"`
	OAuth         *MCPOAuth         `json:"oauth,omitempty"`
}

// MCPOAuth is the stored OAuth 2.1 client for a Streamable HTTP MCP server.
// Secrets stay in environment variables named by *_env fields.
type MCPOAuth struct {
	TokenURL            string   `json:"token_url"`
	AuthorizationURL    string   `json:"authorization_url,omitempty"`
	RedirectURL         string   `json:"redirect_url,omitempty"`
	ResourceMetadataURL string   `json:"resource_metadata_url,omitempty"`
	GrantType           string   `json:"grant_type,omitempty"`
	ClientID            string   `json:"client_id,omitempty"`
	ClientIDEnv         string   `json:"client_id_env,omitempty"`
	ClientSecretEnv     string   `json:"client_secret_env,omitempty"`
	RefreshTokenEnv     string   `json:"refresh_token_env,omitempty"`
	Scopes              []string `json:"scopes,omitempty"`
	Audience            string   `json:"audience,omitempty"`
	Resource            string   `json:"resource,omitempty"`
}

type Case struct {
	ID                  string              `json:"id"`
	DomainID            string              `json:"domain_id"`
	Kind                string              `json:"kind"`
	Members             []string            `json:"members"`
	Condition           CaseCondition       `json:"condition"`
	EvidenceVersion     string              `json:"evidence_version,omitempty"`
	SnapshotID          string              `json:"snapshot_id,omitempty"`
	ProposalID          string              `json:"proposal_id,omitempty"`
	DecisionID          string              `json:"decision_id,omitempty"`
	Attempts            int                 `json:"attempts"`
	FailureReason       string              `json:"failure_reason,omitempty"`
	ConfigurationID     string              `json:"configuration_id,omitempty"`
	CreatedAt           string              `json:"created_at"`
	UpdatedAt           string              `json:"updated_at"`
	ReviewRoute         string              `json:"review_route,omitempty"`
	HistoryDecisionIDs  []string            `json:"history_decision_ids,omitempty"`
	Input               map[string]any      `json:"input,omitempty"`
	Metadata            map[string]any      `json:"metadata,omitempty"`
	Messages            []ChatMessage       `json:"messages,omitempty"`
	ToolTraces          []ToolTrace         `json:"tool_traces,omitempty"`
	Turns               []TurnRecord        `json:"turns,omitempty"`
	TurnCount           int                 `json:"turn_count,omitempty"`
	TokenUsage          TokenUsage          `json:"token_usage,omitempty"`
	SpecialistTraceID   string              `json:"specialist_trace_id,omitempty"`
	TeamMode            string              `json:"team_mode,omitempty"`
	ProposalSetID       string              `json:"proposal_set_id,omitempty"`
	SwarmStateID        string              `json:"swarm_state_id,omitempty"`
	EscalationCount     int                 `json:"escalation_count,omitempty"`
	CurrentModel        string              `json:"current_model,omitempty"`
	Images              []ImageEvidence     `json:"images,omitempty"`
	RootCaseID          string              `json:"root_case_id,omitempty"`
	ParentCaseID        string              `json:"parent_case_id,omitempty"`
	ParentProposalID    string              `json:"parent_proposal_id,omitempty"`
	HopDepth            int                 `json:"hop_depth,omitempty"`
	Harness             *CaseHarnessState   `json:"harness,omitempty"`
	Tainted             bool                `json:"tainted,omitempty"`
	TaintSources        []string            `json:"taint_sources,omitempty"`
	ContextProvenance   []ContextPart       `json:"context_provenance,omitempty"`
	ClaimedBy           string              `json:"claimed_by,omitempty"`
	ClaimedUntil        string              `json:"claimed_until,omitempty"`
	RequiredAuthority   string              `json:"required_authority,omitempty"`
	WaitingSince        string              `json:"waiting_since,omitempty"`
	ReviewSeconds       float64             `json:"review_seconds,omitempty"`
	SLADueAt            string              `json:"sla_due_at,omitempty"`
	CalibrationRequired bool                `json:"calibration_required,omitempty"`
	CalibrationStatus   string              `json:"calibration_status,omitempty"`
	DoneCriteria        *DoneCriteria       `json:"done_criteria,omitempty"`
	DoneUnchecked       bool                `json:"done_unchecked,omitempty"`
	DoneAttempts        int                 `json:"done_attempts,omitempty"`
	DoneEvaluationID    string              `json:"done_evaluation_id,omitempty"`
	IntakeID            string              `json:"intake_id,omitempty"`
	IntakeStatus        string              `json:"intake_status,omitempty"`
	PlanGoal            string              `json:"plan_goal,omitempty"`
	SuccessMeans        string              `json:"success_means,omitempty"`
	SubmittedEvidence   []SubmittedEvidence `json:"submitted_evidence,omitempty"`
	RetainedSnapshotID  string              `json:"retained_snapshot_id,omitempty"`
	TraceID             string              `json:"trace_id,omitempty"`
	Traceparent         string              `json:"traceparent,omitempty"`
}

// SubmittedEvidence is a durable copy of evidence sent with a case. Reopen and
// correction reuse it when live sources cannot collect the same facts again.
type SubmittedEvidence struct {
	Name        string         `json:"name"`
	Status      EvidenceStatus `json:"status"`
	Value       any            `json:"value,omitempty"`
	Source      string         `json:"source,omitempty"`
	Sensitivity Sensitivity    `json:"sensitivity,omitempty"`
	Provenance  string         `json:"provenance,omitempty"`
	ObservedAt  string         `json:"observed_at,omitempty"`
	AvailableAt string         `json:"available_at,omitempty"`
	EventAt     string         `json:"event_at,omitempty"`
}

// ContextPart is one prompt, message, or tool-result segment with provenance.
type ContextPart struct {
	Role      string `json:"role,omitempty"`
	Source    string `json:"source"`
	Authority string `json:"authority"`
	Tainted   bool   `json:"tainted,omitempty"`
}

type ChatMessage struct {
	Role       string         `json:"role"`
	Content    string         `json:"content,omitempty"`
	Name       string         `json:"name,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	ToolCalls  []ChatToolCall `json:"tool_calls,omitempty"`
	Source     string         `json:"source,omitempty"`
	Authority  string         `json:"authority,omitempty"`
	// Untrusted marks text from an outside tool. Prompts fence it as data.
	Untrusted bool `json:"untrusted,omitempty"`
}

type ChatToolCall struct {
	ID               string               `json:"id"`
	Type             string               `json:"type,omitempty"`
	Function         ChatToolCallFunction `json:"function"`
	ThoughtSignature string               `json:"thoughtSignature,omitempty"`
}

type ChatToolCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type ToolTrace struct {
	Turn       int            `json:"turn"`
	ToolName   string         `json:"tool_name"`
	Arguments  map[string]any `json:"arguments,omitempty"`
	Result     any            `json:"result,omitempty"`
	IsError    bool           `json:"is_error"`
	DurationMS int64          `json:"duration_ms"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	// Usage is what the tool itself spent, such as the model call of a web search.
	Usage *TokenUsage `json:"usage,omitempty"`
	// Untrusted marks a result that holds text from an outside tool.
	Untrusted bool `json:"untrusted,omitempty"`
	// InjectionSuspected marks a result that the injection guardrail acted on.
	InjectionSuspected bool `json:"injection_suspected,omitempty"`
}

type TurnRecord struct {
	Index      int         `json:"index"`
	User       string      `json:"user,omitempty"`
	Assistant  string      `json:"assistant,omitempty"`
	ToolCalls  []ToolTrace `json:"tool_calls,omitempty"`
	TokenUsage TokenUsage  `json:"token_usage,omitempty"`
	CreatedAt  string      `json:"created_at"`
}

type TokenUsage struct {
	PromptTokens     int `json:"prompt_tokens,omitempty"`
	CompletionTokens int `json:"completion_tokens,omitempty"`
	ReasoningTokens  int `json:"reasoning_tokens,omitempty"`
	TotalTokens      int `json:"total_tokens,omitempty"`
	Calls            int `json:"calls,omitempty"`
	// CostUSD is the charge the provider reported, when it reports one.
	CostUSD float64 `json:"cost_usd,omitempty"`
	// ToolUSD is the price of provider tools, such as web searches, on top of tokens.
	ToolUSD float64 `json:"tool_usd,omitempty"`
	// AdjustUSD corrects the list price of the tokens for cached tokens, cache
	// writes and long prompts.
	AdjustUSD float64 `json:"adjust_usd,omitempty"`
	// PaidUSD is the part of the cost the domain budget was already charged.
	PaidUSD float64 `json:"paid_usd,omitempty"`
	// Unpriced holds the tokens of a sum that no provider gave a charge for.
	Unpriced UnpricedTokens `json:"-"`
}

type UnpricedTokens struct {
	Summed                    bool
	Prompt, Completion, Total int
}

type Evidence struct {
	ID          string         `json:"id"`
	CaseID      string         `json:"case_id"`
	Name        string         `json:"name"`
	Value       any            `json:"value"`
	Source      string         `json:"source"`
	ObservedAt  string         `json:"observed_at"`
	AvailableAt string         `json:"available_at,omitempty"`
	EventAt     string         `json:"event_at,omitempty"`
	Status      EvidenceStatus `json:"status"`
	Sensitivity Sensitivity    `json:"sensitivity"`
	Provenance  string         `json:"provenance"`
	CopiedFrom  string         `json:"copied_from,omitempty"`
	Removed     bool           `json:"removed,omitempty"`
	RowCount    int            `json:"row_count,omitempty"`
	Truncated   bool           `json:"truncated,omitempty"`
	Complete    bool           `json:"complete,omitempty"`
	NextCursor  string         `json:"next_cursor,omitempty"`
	Warning     string         `json:"warning,omitempty"`
	// Untrusted marks a value from an outside tool. Prompts fence it as data.
	Untrusted bool `json:"untrusted,omitempty"`
}

func (e Evidence) Validate() error {
	if !e.Status.Valid() {
		return fmt.Errorf("unknown evidence status %q", e.Status)
	}
	if e.Status == EvidencePresent && e.Value == nil && !e.Removed {
		return fmt.Errorf("present evidence must carry a value")
	}
	if e.Status != EvidencePresent && e.Value != nil {
		return fmt.Errorf("%s evidence must not carry a substituted value", e.Status)
	}
	return nil
}

type Snapshot struct {
	ID               string   `json:"id"`
	CaseID           string   `json:"case_id"`
	EvidenceIDs      []string `json:"evidence_ids"`
	CreatedAt        string   `json:"created_at"`
	Frozen           bool     `json:"frozen"`
	UsedByProposalID string   `json:"used_by_proposal_id,omitempty"`
}

type Configuration struct {
	ID              string         `json:"id"`
	DomainID        string         `json:"domain_id"`
	Version         int            `json:"version"`
	Goal            string         `json:"goal"`
	Instructions    string         `json:"instructions"`
	Models          map[string]any `json:"models"`
	Tools           []string       `json:"tools"`
	Checks          []string       `json:"checks"`
	Team            []string       `json:"team"`
	ActiveLessonIDs []string       `json:"active_lesson_ids"`
	PackID          string         `json:"pack_id"`
	PackVersion     string         `json:"pack_version"`
	CreatedAt       string         `json:"created_at"`
	ParentID        string         `json:"parent_id,omitempty"`
	EvidenceStale   bool           `json:"evidence_stale"`
}

type Proposal struct {
	ID                  string           `json:"id"`
	CaseID              string           `json:"case_id"`
	SnapshotID          string           `json:"snapshot_id"`
	ConfigurationID     string           `json:"configuration_id"`
	AnswerKind          AnswerKind       `json:"answer_kind"`
	Answer              any              `json:"answer"`
	Reasons             []string         `json:"reasons"`
	Doubt               float64          `json:"doubt"`
	LessonIDs           []string         `json:"lesson_ids"`
	CitedEvidence       []string         `json:"cited_evidence"`
	Complete            bool             `json:"complete"`
	Truncated           bool             `json:"truncated"`
	CreatedAt           string           `json:"created_at"`
	CannotAnswerReason  string           `json:"cannot_answer_reason,omitempty"`
	Flagged             bool             `json:"flagged"`
	FlagReason          string           `json:"flag_reason,omitempty"`
	Fields              []FieldProposal  `json:"fields,omitempty"`
	CheckResults        []CheckResult    `json:"check_results,omitempty"`
	SpecialistTraceID   string           `json:"specialist_trace_id,omitempty"`
	TeamMode            string           `json:"team_mode,omitempty"`
	ProposalSetID       string           `json:"proposal_set_id,omitempty"`
	PinConflicts        []PinConflict    `json:"pin_conflicts,omitempty"`
	HeldForPin          bool             `json:"held_for_pin,omitempty"`
	CitedCaseIDs        []string         `json:"cited_case_ids,omitempty"`
	RawCitedCaseIDs     []string         `json:"raw_cited_case_ids,omitempty"`
	MemoryCitations     []MemoryCitation `json:"memory_citations,omitempty"`
	WebSources          []WebSource      `json:"web_sources,omitempty"`
	WebSuggestions      []string         `json:"web_suggestions,omitempty"`
	ImageIDs            []string         `json:"image_ids,omitempty"`
	VerifierVerdict     string           `json:"verifier_verdict,omitempty"`
	VerifierRounds      int              `json:"verifier_rounds,omitempty"`
	Escalated           bool             `json:"escalated,omitempty"`
	ColdVerifierVerdict string           `json:"cold_verifier_verdict,omitempty"`
	ColdVerifierRounds  int              `json:"cold_verifier_rounds,omitempty"`
	ColdVerifierClaims  []ColdClaim      `json:"cold_verifier_claims,omitempty"`
	LessonAdjustments   []map[string]any `json:"lesson_adjustments,omitempty"`
	// AnswerBeforeLessons is the answer before active lessons changed it.
	AnswerBeforeLessons any             `json:"answer_before_lessons,omitempty"`
	FieldsBeforeLessons []FieldProposal `json:"fields_before_lessons,omitempty"`
	// Rules are the rules in force for this answer and where each came from.
	Rules []RuleRef `json:"rules,omitempty"`
}

// ColdClaim is one cited claim judged by the cold verifier.
type ColdClaim struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
}

// MemoryCitation records one similar settled case used as proposal context.
type MemoryCitation struct {
	CaseID          string  `json:"case_id"`
	DecisionID      string  `json:"decision_id,omitempty"`
	Verdict         string  `json:"verdict,omitempty"`
	DecisionSummary string  `json:"decision_summary"`
	Similarity      float64 `json:"similarity"`
	Kind            string  `json:"kind,omitempty"`
	Verbatim        string  `json:"verbatim,omitempty"`
	AntiPrecedent   bool    `json:"anti_precedent,omitempty"`
}

type CheckResult struct {
	ID         string       `json:"id"`
	ProposalID string       `json:"proposal_id"`
	CheckName  string       `json:"check_name"`
	Finding    CheckFinding `json:"finding"`
	Detail     string       `json:"detail"`
	Ran        bool         `json:"ran"`
	CreatedAt  string       `json:"created_at"`
}

type Decision struct {
	ID                   string          `json:"id"`
	ProposalID           string          `json:"proposal_id"`
	CaseID               string          `json:"case_id"`
	ActorID              string          `json:"actor_id"`
	ActorKind            string          `json:"actor_kind"`
	StandingPermissionID string          `json:"standing_permission_id,omitempty"`
	Verdict              string          `json:"verdict"`
	Comment              string          `json:"comment"`
	DecidedAt            string          `json:"decided_at"`
	Reopened             bool            `json:"reopened"`
	ReplacedBy           string          `json:"replaced_by,omitempty"`
	ConfirmedAnswer      any             `json:"confirmed_answer,omitempty"`
	FieldDecisions       []FieldDecision `json:"field_decisions,omitempty"`
	Pinned               bool            `json:"pinned,omitempty"`
	PinIDs               []string        `json:"pin_ids,omitempty"`
	Calibration          bool            `json:"calibration,omitempty"`
	CalibrationComplete  bool            `json:"calibration_complete,omitempty"`
}

type Feedback struct {
	ID            string           `json:"id"`
	SpeakerID     string           `json:"speaker_id"`
	OriginalWords string           `json:"original_words"`
	LookingAt     map[string]any   `json:"looking_at"`
	CaseID        string           `json:"case_id,omitempty"`
	ProposalID    string           `json:"proposal_id,omitempty"`
	CreatedAt     string           `json:"created_at"`
	Outcome       *FeedbackOutcome `json:"outcome,omitempty"`
	OutcomeReason string           `json:"outcome_reason,omitempty"`
	// RuleStatus is pending until the steward has read the words for a rule.
	RuleStatus   string `json:"rule_status,omitempty"`
	RuleID       string `json:"rule_id,omitempty"`
	RuleAttempts int    `json:"rule_attempts,omitempty"`
}

type Lesson struct {
	ID                string         `json:"id"`
	DomainID          string         `json:"domain_id"`
	Statement         string         `json:"statement"`
	Kind              LessonKind     `json:"kind,omitempty"`
	Scope             map[string]any `json:"scope"`
	OriginFeedbackID  string         `json:"origin_feedback_id,omitempty"`
	Authority         string         `json:"authority"`
	State             LessonState    `json:"state"`
	Evidence          map[string]any `json:"evidence"`
	RelatedLessonIDs  []string       `json:"related_lesson_ids"`
	CreatedAt         string         `json:"created_at"`
	Provenance        string         `json:"provenance"`
	UntrustedSource   bool           `json:"untrusted_source"`
	ConfigurationID   string         `json:"configuration_id,omitempty"`
	Owner             string         `json:"owner"`
	Effect            map[string]any `json:"effect"`
	TrialCaseIDs      []string       `json:"trial_case_ids,omitempty"`
	OriginCaseID      string         `json:"origin_case_id,omitempty"`
	Learned           bool           `json:"learned"`
	UnderstoodBy      string         `json:"understood_by,omitempty"`
	PolicyConfirmedBy string         `json:"policy_confirmed_by,omitempty"`
	FamilyID          string         `json:"family_id,omitempty"`
	ActivatedBy       string         `json:"activated_by,omitempty"`
	OverrideReason    string         `json:"override_reason,omitempty"`
	OverriddenVerdict string         `json:"overridden_verdict,omitempty"`
	DiscoveryCaseIDs  []string       `json:"discovery_case_ids,omitempty"`
	DiscoveryRunID    string         `json:"discovery_run_id,omitempty"`
	HoldoutSplitID    string         `json:"holdout_split_id,omitempty"`
	// Source is supplied, discovered, or feedback for a rule that governs the swarm.
	Source          string `json:"source,omitempty"`
	SourceActorID   string `json:"source_actor_id,omitempty"`
	SourceFindingID string `json:"source_finding_id,omitempty"`
	About           string `json:"about,omitempty"`
	Affects         string `json:"affects,omitempty"`
	WaitReason      string `json:"wait_reason,omitempty"`
	// Review is a reviewing agent's decision, in domains where agents decide.
	Review        *RuleReview `json:"review,omitempty"`
	ConflictsWith []string    `json:"conflicts_with,omitempty"`
	Impact        *RuleImpact `json:"impact,omitempty"`
}

type Action struct {
	ID                   string                `json:"id"`
	CaseID               string                `json:"case_id"`
	DomainID             string                `json:"domain_id"`
	Target               string                `json:"target"`
	Content              map[string]any        `json:"content"`
	ReliedOn             map[string]any        `json:"relied_on"`
	Key                  string                `json:"key"`
	Reversibility        Reversibility         `json:"reversibility"`
	State                ActionState           `json:"state"`
	PreviewID            string                `json:"preview_id,omitempty"`
	AuthorizationID      string                `json:"authorization_id,omitempty"`
	StandingPermissionID string                `json:"standing_permission_id,omitempty"`
	LessonIDs            []string              `json:"lesson_ids"`
	CreatedAt            string                `json:"created_at"`
	Flagged              bool                  `json:"flagged"`
	FlagReason           string                `json:"flag_reason,omitempty"`
	UndoOf               string                `json:"undo_of,omitempty"`
	SentAt               string                `json:"sent_at,omitempty"`
	Shadow               bool                  `json:"shadow,omitempty"`
	PriorState           map[string]any        `json:"prior_state,omitempty"`
	SupportsUndo         bool                  `json:"supports_undo,omitempty"`
	Verification         *DeliveryVerification `json:"verification,omitempty"`
	UndoneBy             string                `json:"undone_by,omitempty"`
	UndoReason           string                `json:"undo_reason,omitempty"`
	UndoneAt             string                `json:"undone_at,omitempty"`
	FindingID            string                `json:"finding_id,omitempty"`
	FindingType          string                `json:"finding_type,omitempty"`
	PreMetric            *float64              `json:"pre_metric,omitempty"`
	PreControl           *float64              `json:"pre_control,omitempty"`
	PreGuardrails        map[string]float64    `json:"pre_guardrails,omitempty"`
	MetricField          string                `json:"metric_field,omitempty"`
	HigherIsBetter       *bool                 `json:"higher_is_better,omitempty"`
}

const (
	VerifyMatched      = "matched"
	VerifyNotMatched   = "not_matched"
	VerifyStillWaiting = "still_waiting"
)

// DeliveryVerification is the post-delivery readback result.
type DeliveryVerification struct {
	State      string         `json:"state"`
	Observed   map[string]any `json:"observed,omitempty"`
	VerifiedAt string         `json:"verified_at"`
	Note       string         `json:"note,omitempty"`
	Error      string         `json:"error,omitempty"`
}

// EvalRun is a persisted pre-launch labeled-case evaluation.
type EvalRun struct {
	ID        string         `json:"id"`
	DomainID  string         `json:"domain_id"`
	Mode      string         `json:"mode"`
	CasesPath string         `json:"cases_path,omitempty"`
	Scorecard map[string]any `json:"scorecard"`
	CreatedAt string         `json:"created_at"`
}

// InboundTrigger is a persisted schedule or webhook starter.
type InboundTrigger struct {
	ID              string         `json:"id"`
	DomainID        string         `json:"domain_id"`
	Kind            string         `json:"kind"`
	Enabled         bool           `json:"enabled"`
	Cron            string         `json:"cron,omitempty"`
	IntervalSeconds int            `json:"interval_seconds,omitempty"`
	HasSecret       bool           `json:"has_secret"`
	Secret          string         `json:"-"`
	ItemID          string         `json:"item_id,omitempty"`
	Input           map[string]any `json:"input,omitempty"`
	ReplayWindowSec int            `json:"replay_window_seconds,omitempty"`
	RawHMACCompat   bool           `json:"raw_hmac_compat,omitempty"`
	LastRunAt       string         `json:"last_run_at,omitempty"`
	NextRunAt       string         `json:"next_run_at,omitempty"`
	CreatedAt       string         `json:"created_at"`
	UpdatedAt       string         `json:"updated_at"`
}

// TriggerRun records one schedule tick or webhook delivery.
type TriggerRun struct {
	ID             string `json:"id"`
	TriggerID      string `json:"trigger_id"`
	DomainID       string `json:"domain_id"`
	IdempotencyKey string `json:"idempotency_key"`
	CaseID         string `json:"case_id,omitempty"`
	Status         string `json:"status"`
	Detail         string `json:"detail,omitempty"`
	CreatedAt      string `json:"created_at"`
}

type Preview struct {
	ID                         string         `json:"id"`
	ActionID                   string         `json:"action_id"`
	ExactContent               map[string]any `json:"exact_content"`
	Reach                      string         `json:"reach"`
	Reversibility              Reversibility  `json:"reversibility"`
	TargetCanEnforceConditions bool           `json:"target_can_enforce_conditions"`
	Warning                    string         `json:"warning,omitempty"`
	CreatedAt                  string         `json:"created_at"`
	ContentHash                string         `json:"content_hash"`
}

type Authorization struct {
	ID                   string `json:"id"`
	ActionID             string `json:"action_id"`
	PreviewID            string `json:"preview_id"`
	ContentHash          string `json:"content_hash"`
	ActorID              string `json:"actor_id"`
	StandingPermissionID string `json:"standing_permission_id,omitempty"`
	ExpiresAt            string `json:"expires_at"`
	Used                 bool   `json:"used"`
	Void                 bool   `json:"void"`
	CreatedAt            string `json:"created_at"`
	VoidReason           string `json:"void_reason,omitempty"`
	Status               string `json:"status,omitempty"`
	SecondActorID        string `json:"second_actor_id,omitempty"`
	SessionID            string `json:"session_id,omitempty"`
	SecondSessionID      string `json:"second_session_id,omitempty"`
	Signature            string `json:"signature,omitempty"`
	SecondSignature      string `json:"second_signature,omitempty"`
}

type Receipt struct {
	ID           string         `json:"id"`
	ActionID     string         `json:"action_id"`
	Outcome      ReceiptOutcome `json:"outcome"`
	Proof        string         `json:"proof"`
	RecordedAt   string         `json:"recorded_at"`
	CorrectionOf string         `json:"correction_of,omitempty"`
	Shadow       bool           `json:"shadow,omitempty"`
	Payload      map[string]any `json:"payload,omitempty"`
}

// FieldDiff is one compared field between a shadow proposal and a real outcome.
type FieldDiff struct {
	Field    string `json:"field"`
	Proposed any    `json:"proposed,omitempty"`
	Observed any    `json:"observed,omitempty"`
	Match    bool   `json:"match"`
}

// ShadowRecord stores a practice-mode proposed change that was not sent.
type ShadowRecord struct {
	ID              string         `json:"id"`
	DomainID        string         `json:"domain_id"`
	CaseID          string         `json:"case_id"`
	ProposalID      string         `json:"proposal_id,omitempty"`
	ActionID        string         `json:"action_id,omitempty"`
	Kind            string         `json:"kind"`
	Target          string         `json:"target,omitempty"`
	Payload         map[string]any `json:"payload,omitempty"`
	ProposedAnswer  any            `json:"proposed_answer,omitempty"`
	ObservedOutcome any            `json:"observed_outcome,omitempty"`
	FieldDiffs      []FieldDiff    `json:"field_diffs,omitempty"`
	Agreement       bool           `json:"agreement"`
	Compared        bool           `json:"compared"`
	CreatedAt       string         `json:"created_at"`
	ComparedAt      string         `json:"compared_at,omitempty"`
	ComparedBy      string         `json:"compared_by,omitempty"`
}

// SpecialistRun is one spawned specialist on a case.
type SpecialistRun struct {
	ID string `json:"id"`
	// Agent is the agent's own id. Two agents may share a role.
	Agent     string   `json:"agent,omitempty"`
	Role      string   `json:"role"`
	Prompt    string   `json:"prompt,omitempty"`
	Tools     []string `json:"tools,omitempty"`
	ModelTier string   `json:"model_tier,omitempty"`
	Answer    any      `json:"answer,omitempty"`
	Finding   string   `json:"finding,omitempty"`
	Reasons   []string `json:"reasons,omitempty"`
	// Asks are the questions this report puts to other agents. Answers are the
	// questions it was woken to answer.
	Asks       []TeamQuestion `json:"asks,omitempty"`
	Answers    []TeamQuestion `json:"answers,omitempty"`
	Usage      TokenUsage     `json:"usage,omitempty"`
	Cost       float64        `json:"cost,omitempty"`
	Turns      int            `json:"turns,omitempty"`
	ToolTraces []ToolTrace    `json:"tool_traces,omitempty"`
	Status     string         `json:"status"`
	Detail     string         `json:"detail,omitempty"`
	// ReadThrough is the last message of the case stream this agent had read.
	ReadThrough int64  `json:"read_through,omitempty"`
	StartedAt   string `json:"started_at"`
	FinishedAt  string `json:"finished_at,omitempty"`
	// Model wrote the report with the OfferedTools, after reading the messages in
	// ReadFrom. TaintLevel is the worst of everything it read.
	Model        string   `json:"model,omitempty"`
	OfferedTools []string `json:"offered_tools,omitempty"`
	ReadFrom     []string `json:"read_from,omitempty"`
	TaintLevel   string   `json:"taint_level,omitempty"`
	TaintSources []string `json:"taint_sources,omitempty"`
	// PostID is the board post that carries the report.
	PostID string `json:"post_id,omitempty"`
}

// TeamQuestion is a question one agent asks another on the case board.
type TeamQuestion struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Question string `json:"question"`
	// PostID and Provenance are those of the board post that asks it.
	PostID     string      `json:"post_id,omitempty"`
	Provenance *Provenance `json:"provenance,omitempty"`
	// ThreadID is the conversation it belongs to, and CorrelationID names it there.
	ThreadID      string `json:"thread_id,omitempty"`
	CorrelationID string `json:"correlation_id,omitempty"`
	DeadlineAt    string `json:"deadline_at,omitempty"`
	// Status and Detail say why a question got no answer.
	Status string `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// SpecialistTrace is the per-case coordinator record for a specialist team.
type SpecialistTrace struct {
	ID                string          `json:"id"`
	CaseID            string          `json:"case_id"`
	DomainID          string          `json:"domain_id"`
	ProposalID        string          `json:"proposal_id,omitempty"`
	Runs              []SpecialistRun `json:"runs"`
	Spawned           int             `json:"spawned"`
	TotalTokens       int             `json:"total_tokens"`
	TotalCost         float64         `json:"total_cost"`
	WallTimeMS        int64           `json:"wall_time_ms"`
	BudgetExhausted   bool            `json:"budget_exhausted"`
	ExhaustedReason   string          `json:"exhausted_reason,omitempty"`
	DegradedToSingle  bool            `json:"degraded_to_single,omitempty"`
	SynthesizedAnswer any             `json:"synthesized_answer,omitempty"`
	// Unanswered are the questions that nobody answered, and why.
	Unanswered []TeamQuestion `json:"unanswered,omitempty"`
	CreatedAt  string         `json:"created_at"`
}

type Gap struct {
	ID               string         `json:"id"`
	DomainID         string         `json:"domain_id"`
	ExampleCaseIDs   []string       `json:"example_case_ids"`
	SuspectedMissing string         `json:"suspected_missing"`
	CreatedAt        string         `json:"created_at"`
	Kind             string         `json:"kind,omitempty"`
	ClusterKey       string         `json:"cluster_key,omitempty"`
	Window           string         `json:"window,omitempty"`
	Signals          []string       `json:"signals,omitempty"`
	DraftKind        string         `json:"draft_kind,omitempty"`
	DraftLessonID    string         `json:"draft_lesson_id,omitempty"`
	DraftCheckID     string         `json:"draft_check_id,omitempty"`
	Status           string         `json:"status,omitempty"`
	Detail           map[string]any `json:"detail,omitempty"`
}

// DriftSample is one attributed live outcome for a lesson or standing permission.
type DriftSample struct {
	ID                   string   `json:"id"`
	DomainID             string   `json:"domain_id"`
	LessonID             string   `json:"lesson_id,omitempty"`
	StandingPermissionID string   `json:"standing_permission_id,omitempty"`
	CheckID              string   `json:"check_id,omitempty"`
	RuleID               string   `json:"rule_id,omitempty"`
	CaseID               string   `json:"case_id,omitempty"`
	ProposalID           string   `json:"proposal_id,omitempty"`
	ActionID             string   `json:"action_id,omitempty"`
	Kind                 string   `json:"kind"`
	Harm                 float64  `json:"harm"`
	CoActiveLessonIDs    []string `json:"co_active_lesson_ids,omitempty"`
	CoActiveCheckIDs     []string `json:"co_active_check_ids,omitempty"`
	CoActiveRuleIDs      []string `json:"co_active_rule_ids,omitempty"`
	CreatedAt            string   `json:"created_at"`
}

// DriftMetric is the rolling live harm for one lesson or standing permission.
type DriftMetric struct {
	ID                   string  `json:"id"`
	DomainID             string  `json:"domain_id"`
	LessonID             string  `json:"lesson_id,omitempty"`
	StandingPermissionID string  `json:"standing_permission_id,omitempty"`
	CheckID              string  `json:"check_id,omitempty"`
	RuleID               string  `json:"rule_id,omitempty"`
	Samples              int     `json:"samples"`
	HarmEvents           int     `json:"harm_events"`
	Harm                 float64 `json:"harm"`
	RawHarm              float64 `json:"raw_harm,omitempty"`
	LeaveOneOut          bool    `json:"leave_one_out,omitempty"`
	HMax                 float64 `json:"h_max"`
	MinSamples           int     `json:"min_samples"`
	UpdatedAt            string  `json:"updated_at"`
}

// DriftAttribution is leave-one-out marginal harm for one active subject.
type DriftAttribution struct {
	DomainID     string   `json:"domain_id"`
	SubjectKind  string   `json:"subject_kind"`
	SubjectID    string   `json:"subject_id"`
	Samples      int      `json:"samples"`
	RawHarm      float64  `json:"raw_harm"`
	MarginalHarm float64  `json:"marginal_harm"`
	WithoutHarm  float64  `json:"without_harm"`
	CoActiveIDs  []string `json:"co_active_ids,omitempty"`
	HMax         float64  `json:"h_max"`
}

// CircuitBreakerEvent records an automatic pause after live harm breached HMax.
type CircuitBreakerEvent struct {
	ID                   string   `json:"id"`
	DomainID             string   `json:"domain_id"`
	LessonID             string   `json:"lesson_id,omitempty"`
	StandingPermissionID string   `json:"standing_permission_id,omitempty"`
	ConfigurationID      string   `json:"configuration_id,omitempty"`
	Harm                 float64  `json:"harm"`
	HMax                 float64  `json:"h_max"`
	Samples              int      `json:"samples"`
	FlaggedProposals     []string `json:"flagged_proposals,omitempty"`
	FlaggedActions       []string `json:"flagged_actions,omitempty"`
	Reason               string   `json:"reason"`
	CreatedAt            string   `json:"created_at"`
}

// OwnerNotification is an owner-visible event emitted by ordinary code.
type OwnerNotification struct {
	ID          string         `json:"id"`
	DomainID    string         `json:"domain_id"`
	Kind        string         `json:"kind"`
	Title       string         `json:"title"`
	Body        string         `json:"body"`
	RefID       string         `json:"ref_id,omitempty"`
	RecipientID string         `json:"recipient_id,omitempty"`
	Payload     map[string]any `json:"payload,omitempty"`
	CreatedAt   string         `json:"created_at"`
}

// CheckDraft is a steward-proposed declarative check awaiting human confirmation.
type CheckDraft struct {
	ID          string         `json:"id"`
	DomainID    string         `json:"domain_id"`
	GapID       string         `json:"gap_id"`
	Check       map[string]any `json:"check"`
	State       string         `json:"state"`
	Provenance  string         `json:"provenance"`
	CreatedAt   string         `json:"created_at"`
	ConfirmedBy string         `json:"confirmed_by,omitempty"`
	Backtest    *CheckBacktest `json:"backtest,omitempty"`
}

// CheckBacktest scores a candidate check against historical human decisions.
type CheckBacktest struct {
	ID                       string              `json:"id"`
	DomainID                 string              `json:"domain_id"`
	CheckDraftID             string              `json:"check_draft_id,omitempty"`
	CheckID                  string              `json:"check_id,omitempty"`
	Cases                    int                 `json:"cases"`
	Accepted                 int                 `json:"accepted"`
	Rejected                 int                 `json:"rejected"`
	TruePositives            int                 `json:"true_positives"`
	FalsePositives           int                 `json:"false_positives"`
	TrueNegatives            int                 `json:"true_negatives"`
	FalseNegatives           int                 `json:"false_negatives"`
	CouldNotTell             int                 `json:"could_not_tell"`
	Precision                float64             `json:"precision"`
	Recall                   float64             `json:"recall"`
	FalsePositiveRate        float64             `json:"false_positive_rate"`
	FalseNegativeRate        float64             `json:"false_negative_rate"`
	FalsePositiveFlips       []CheckBacktestFlip `json:"false_positive_flips,omitempty"`
	FalseNegativeFlips       []CheckBacktestFlip `json:"false_negative_flips,omitempty"`
	CreatedAt                string              `json:"created_at"`
	HistoricalCutoffEnforced bool                `json:"historical_cutoff_enforced"`
	HistoricalCutoffNote     string              `json:"historical_cutoff_note,omitempty"`
}

// CheckBacktestFlip is one historical case whose check outcome disagrees with the human decision.
type CheckBacktestFlip struct {
	CaseID     string `json:"case_id"`
	ProposalID string `json:"proposal_id"`
	Decision   string `json:"decision"`
	Finding    string `json:"finding"`
	Action     string `json:"action,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

// ReplayPolicy configures held-out lesson replay.
type ReplayPolicy struct {
	Workers               int     `json:"workers,omitempty" yaml:"workers"`
	MaxMissingRate        float64 `json:"max_missing_rate,omitempty" yaml:"max_missing_rate"`
	EarlyStop             *bool   `json:"early_stop,omitempty" yaml:"early_stop"`
	EstimateTokensPerCall int     `json:"estimate_tokens_per_call,omitempty" yaml:"estimate_tokens_per_call"`
}

// ReplayProgress reports bounded concurrent held-out replay.
type ReplayProgress struct {
	ID              string  `json:"id"`
	LessonID        string  `json:"lesson_id"`
	DomainID        string  `json:"domain_id"`
	Total           int     `json:"total"`
	Completed       int     `json:"completed"`
	Failed          int     `json:"failed"`
	Missing         int     `json:"missing"`
	Workers         int     `json:"workers"`
	Status          string  `json:"status"`
	UpdatedAt       string  `json:"updated_at"`
	StartedAt       string  `json:"started_at"`
	FinishedAt      string  `json:"finished_at,omitempty"`
	ExpectedCostUSD float64 `json:"expected_cost_usd,omitempty"`
	CostUSD         float64 `json:"cost_usd,omitempty"`
	EarlyStopped    bool    `json:"early_stopped,omitempty"`
	Resumed         bool    `json:"resumed,omitempty"`
}

type StandingPermission struct {
	ID               string  `json:"id"`
	DomainID         string  `json:"domain_id"`
	GrantorID        string  `json:"grantor_id"`
	CaseKind         string  `json:"case_kind"`
	Action           string  `json:"action"`
	ConfigurationMin int     `json:"configuration_min"`
	ConfigurationMax int     `json:"configuration_max"`
	MaxAmount        float64 `json:"max_amount"`
	EndsAt           string  `json:"ends_at"`
	ErrorLimit       float64 `json:"error_limit"`
	Active           bool    `json:"active"`
	CreatedAt        string  `json:"created_at"`
	Withdrawn        bool    `json:"withdrawn"`
	Narrowed         bool    `json:"narrowed"`
	Uses             int     `json:"uses"`
	Errors           int     `json:"errors"`
}

// WorkInvestigation is the work kind of a queued investigation. Its CaseID holds
// the investigation id.
const WorkInvestigation = "investigation"

type WorkItem struct {
	ID            string `json:"id"`
	CaseID        string `json:"case_id"`
	Kind          string `json:"kind"`
	Status        string `json:"status"`
	FencingToken  string `json:"fencing_token,omitempty"`
	WorkerID      string `json:"worker_id,omitempty"`
	LeaseUntil    string `json:"lease_until,omitempty"`
	Attempts      int    `json:"attempts"`
	NextAttemptAt string `json:"next_attempt_at,omitempty"`
	CreatedAt     string `json:"created_at"`
	TenantID      string `json:"tenant_id,omitempty"`
	// Trace is the W3C traceparent of the step that queued the work, and
	// AttemptTrace that of the last attempt at it.
	Trace        string `json:"trace,omitempty"`
	AttemptTrace string `json:"attempt_trace,omitempty"`
	// TakenOver is true when the last lease ran out before its worker finished.
	TakenOver bool `json:"taken_over,omitempty"`
}

type Event struct {
	Seq  int64          `json:"seq"`
	At   string         `json:"at"`
	Kind string         `json:"kind"`
	Body map[string]any `json:"body"`
}

const (
	PinFieldAnswer = "answer"

	SetOpen     = "open"
	SetHeld     = "held"
	SetAccepted = "accepted"
	SetRejected = "rejected"
)

// DecisionPin keeps a human-chosen value in force until a person releases it.
type DecisionPin struct {
	ID         string `json:"id"`
	DomainID   string `json:"domain_id"`
	SubjectID  string `json:"subject_id"`
	Field      string `json:"field"`
	Value      any    `json:"value"`
	Reason     string `json:"reason,omitempty"`
	ActorID    string `json:"actor_id"`
	CreatedAt  string `json:"created_at"`
	ReleasedAt string `json:"released_at,omitempty"`
	ReleasedBy string `json:"released_by,omitempty"`
	Active     bool   `json:"active"`
}

// PinConflict records that an automated value would overwrite a pin.
type PinConflict struct {
	PinID     string `json:"pin_id"`
	SubjectID string `json:"subject_id"`
	Field     string `json:"field"`
	Pinned    any    `json:"pinned"`
	Proposed  any    `json:"proposed"`
}

// ProposalSet is a coherent group of related proposals decided together.
type ProposalSet struct {
	ID          string   `json:"id"`
	DomainID    string   `json:"domain_id"`
	Title       string   `json:"title,omitempty"`
	State       string   `json:"state"`
	ProposalIDs []string `json:"proposal_ids"`
	CaseIDs     []string `json:"case_ids"`
	Manifest    string   `json:"manifest,omitempty"`
	CreatedAt   string   `json:"created_at"`
	DecidedAt   string   `json:"decided_at,omitempty"`
	ActorID     string   `json:"actor_id,omitempty"`
	Comment     string   `json:"comment,omitempty"`
	HoldReason  string   `json:"hold_reason,omitempty"`
	Version     int      `json:"version"`
}

// BulkPreviewItem is one proposed change shown before a bulk decision.
type BulkPreviewItem struct {
	ProposalID      string          `json:"proposal_id"`
	CaseID          string          `json:"case_id"`
	DomainID        string          `json:"domain_id"`
	SnapshotID      string          `json:"snapshot_id"`
	ExpectedVersion string          `json:"expected_version"`
	Answer          any             `json:"answer"`
	Fields          []FieldProposal `json:"fields,omitempty"`
	Members         []string        `json:"members,omitempty"`
	Kind            string          `json:"kind,omitempty"`
	Reasons         []string        `json:"reasons,omitempty"`
	Checks          []CheckResult   `json:"checks,omitempty"`
	PinConflicts    []PinConflict   `json:"pin_conflicts,omitempty"`
	ProposalSetID   string          `json:"proposal_set_id,omitempty"`
	CreatedAt       string          `json:"created_at"`
}

// BulkPreview is the stored per-change preview a bulk decision must cite.
type BulkPreview struct {
	ID          string            `json:"id"`
	ActorID     string            `json:"actor_id"`
	ContentHash string            `json:"content_hash"`
	GroupKey    string            `json:"group_key,omitempty"`
	Items       []BulkPreviewItem `json:"items"`
	CreatedAt   string            `json:"created_at"`
	Used        bool              `json:"used"`
}

// ReviewGroup clusters pending proposals that share review characteristics.
type ReviewGroup struct {
	Key         string   `json:"key"`
	DomainID    string   `json:"domain_id"`
	Kind        string   `json:"kind,omitempty"`
	Answer      any      `json:"answer,omitempty"`
	ProposalIDs []string `json:"proposal_ids"`
	Count       int      `json:"count"`
}

// ImageEvidence is a validated image attachment on a case or proposal.
type ImageEvidence struct {
	ID       string `json:"id"`
	CaseID   string `json:"case_id,omitempty"`
	Name     string `json:"name,omitempty"`
	URL      string `json:"url"`
	MIME     string `json:"mime,omitempty"`
	Alt      string `json:"alt,omitempty"`
	Caption  string `json:"caption,omitempty"`
	Source   string `json:"source,omitempty"`
	ByteSize int    `json:"byte_size,omitempty"`
}

// PipelineLink declares that an approved or delivered output starts a downstream case.
type PipelineLink struct {
	ID                 string            `json:"id" yaml:"id"`
	DomainID           string            `json:"domain_id" yaml:"domain_id"`
	When               string            `json:"when,omitempty" yaml:"when"`
	FieldMap           map[string]string `json:"field_map,omitempty" yaml:"field_map"`
	Condition          map[string]any    `json:"condition,omitempty" yaml:"condition"`
	MaxHopDepth        int               `json:"max_hop_depth,omitempty" yaml:"max_hop_depth"`
	CopyImages         bool              `json:"copy_images,omitempty" yaml:"copy_images"`
	Transform          string            `json:"transform,omitempty" yaml:"transform"`
	TransformMaxSteps  int               `json:"transform_max_steps,omitempty" yaml:"transform_max_steps"`
	TransformTimeoutMS int               `json:"transform_timeout_ms,omitempty" yaml:"transform_timeout_ms"`
	TransformMemoryMB  int               `json:"transform_memory_mb,omitempty" yaml:"transform_memory_mb"`
	AllowedRoutes      []string          `json:"allowed_routes,omitempty" yaml:"allowed_routes"`
}

// LineageEdge is one durable hop from a parent case to a downstream case.
type LineageEdge struct {
	ID               string `json:"id"`
	RootCaseID       string `json:"root_case_id"`
	ParentCaseID     string `json:"parent_case_id"`
	ParentProposalID string `json:"parent_proposal_id,omitempty"`
	ChildCaseID      string `json:"child_case_id"`
	LinkID           string `json:"link_id"`
	FromDomainID     string `json:"from_domain_id"`
	ToDomainID       string `json:"to_domain_id"`
	HopDepth         int    `json:"hop_depth"`
	Trigger          string `json:"trigger"`
	Shadow           bool   `json:"shadow,omitempty"`
	CreatedAt        string `json:"created_at"`
}

// AddonTool is a safe HTTP or MCP tool packaged in an add-on. Stdio commands are refused.
type AddonTool struct {
	Name          string         `json:"name" yaml:"name"`
	Kind          string         `json:"kind,omitempty" yaml:"kind"`
	Description   string         `json:"description,omitempty" yaml:"description"`
	URL           string         `json:"url,omitempty" yaml:"url"`
	Method        string         `json:"method,omitempty" yaml:"method"`
	Transport     string         `json:"transport,omitempty" yaml:"transport"`
	ReadOnly      bool           `json:"read_only" yaml:"read_only"`
	ReadOnlyTools []string       `json:"read_only_tools,omitempty" yaml:"read_only_tools"`
	InputSchema   map[string]any `json:"input_schema,omitempty" yaml:"input_schema"`
	Command       string         `json:"command,omitempty" yaml:"command"`
}

// AddonPackage is a versioned, declarative tools-and-checks bundle.
type AddonPackage struct {
	Name        string           `json:"name" yaml:"name"`
	Version     string           `json:"version" yaml:"version"`
	Description string           `json:"description,omitempty" yaml:"description"`
	Checksum    string           `json:"checksum,omitempty" yaml:"checksum"`
	Checks      []map[string]any `json:"checks,omitempty" yaml:"checks"`
	Tools       []AddonTool      `json:"tools,omitempty" yaml:"tools"`
}

// InstalledAddon is a persisted add-on install record.
type InstalledAddon struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Version     string       `json:"version"`
	Description string       `json:"description,omitempty"`
	Checksum    string       `json:"checksum"`
	Package     AddonPackage `json:"package"`
	Reviewed    bool         `json:"reviewed"`
	ReviewedBy  string       `json:"reviewed_by,omitempty"`
	InstalledBy string       `json:"installed_by,omitempty"`
	InstalledAt string       `json:"installed_at"`
	Global      bool         `json:"global,omitempty"`
}

// AddonPin binds one domain to an installed add-on version.
type AddonPin struct {
	ID        string `json:"id"`
	DomainID  string `json:"domain_id"`
	AddonName string `json:"addon_name"`
	Version   string `json:"version"`
	PinnedBy  string `json:"pinned_by,omitempty"`
	PinnedAt  string `json:"pinned_at"`
}

const (
	BoardKindFinding   = "finding"
	BoardKindChallenge = "challenge"
	BoardKindRevision  = "revision"
	BoardKindSteer     = "steer"
	BoardKindVerdict   = "verdict"
	BoardKindHandoff   = "handoff"
	BoardKindQuestion  = "question"
	BoardKindReply     = "reply"

	VerifierApprove = "approve"
	VerifierReject  = "reject"
)

func ValidBoardKind(kind string) bool {
	switch kind {
	case BoardKindFinding, BoardKindChallenge, BoardKindRevision, BoardKindSteer, BoardKindVerdict, BoardKindHandoff, BoardKindQuestion, BoardKindReply:
		return true
	default:
		return false
	}
}

// CaseBoardMessage is one append-only collaboration record on a case.
type CaseBoardMessage struct {
	ID           string     `json:"id"`
	CaseID       string     `json:"case_id"`
	Seq          int        `json:"seq"`
	AuthorID     string     `json:"author_id"`
	AuthorRole   string     `json:"author_role"`
	Mentions     []string   `json:"mentions"`
	EvidenceRefs []string   `json:"evidence_refs"`
	Kind         string     `json:"kind"`
	Body         string     `json:"body"`
	TokenUsage   TokenUsage `json:"token_usage"`
	CreatedAt    string     `json:"created_at"`
	// Provenance is what the factory recorded about the author. Posts from before
	// it was recorded have none.
	Provenance *Provenance `json:"provenance,omitempty"`
	// ThreadID is the conversation that the post belongs to. CorrelationID names the
	// question or challenge that it asks or answers, and DeadlineAt says until when.
	ThreadID      string `json:"thread_id,omitempty"`
	CorrelationID string `json:"correlation_id,omitempty"`
	DeadlineAt    string `json:"deadline_at,omitempty"`
}

// SwarmPolicy holds case-board round and token caps plus discovery-swarm controls.
type SwarmPolicy struct {
	MaxBoardRounds int `json:"max_board_rounds,omitempty" yaml:"max_board_rounds"`
	MaxCaseTokens  int `json:"max_case_tokens,omitempty" yaml:"max_case_tokens"`
	// MaxReplies is how many times per case the team may answer questions its
	// members ask each other on the board. 0 keeps the agents from asking.
	MaxReplies           int     `json:"max_replies,omitempty" yaml:"max_replies"`
	DiscoveryRounds      int     `json:"discovery_rounds,omitempty" yaml:"discovery_rounds"`
	ShareFindings        bool    `json:"share_findings,omitempty" yaml:"share_findings"`
	FindingContextLimit  int     `json:"finding_context_limit,omitempty" yaml:"finding_context_limit"`
	CriticEnabled        *bool   `json:"critic_enabled,omitempty" yaml:"critic_enabled"`
	CriticStallRounds    int     `json:"critic_stall_rounds,omitempty" yaml:"critic_stall_rounds"`
	CriticSimilarity     float64 `json:"critic_similarity,omitempty" yaml:"critic_similarity"`
	ObjectiveMetric      string  `json:"objective_metric,omitempty" yaml:"objective_metric"`
	BusinessObjective    string  `json:"business_objective,omitempty" yaml:"business_objective"`
	MaxDiscoveryCostUSD  float64 `json:"max_discovery_cost_usd,omitempty" yaml:"max_discovery_cost_usd"`
	PartitionLeaseTTLSec int     `json:"partition_lease_ttl_sec,omitempty" yaml:"partition_lease_ttl_sec"`
	// Subscriptions are the topics of the tenant whose messages reach this domain,
	// for example patterns.validated.
	Subscriptions []string `json:"subscriptions,omitempty" yaml:"subscriptions"`
	// PublishTopics are more topics that get this domain's validated patterns,
	// besides patterns.validated.
	PublishTopics []string `json:"publish_topics,omitempty" yaml:"publish_topics"`
	// PeerDiscovery lets every agent of the domain look up other agents of the
	// tenant. An agent that names collab_discover_agents in its tools may always.
	PeerDiscovery bool `json:"peer_discovery,omitempty" yaml:"peer_discovery"`
	// EscalationRoles are the roles, verifier or arbiter, that keep their own tools
	// when an agent with fewer tools asks them something.
	EscalationRoles []string `json:"escalation_roles,omitempty" yaml:"escalation_roles"`
	// Conversation stops agents that talk without end.
	Conversation ConversationLimits `json:"conversation,omitempty" yaml:"conversation"`
}

// ConversationLimits protect against agents that talk without end. They are not a
// budget, so the defaults are high. 0 is the default and -1 means no limit. A
// conversation that a limit stopped goes on when the limit is raised.
type ConversationLimits struct {
	MaxRoundsPerThread     int     `json:"max_rounds_per_thread,omitempty" yaml:"max_rounds_per_thread"`
	MaxFanoutPerMessage    int     `json:"max_fanout_per_message,omitempty" yaml:"max_fanout_per_message"`
	MaxConversationTokens  int     `json:"max_conversation_tokens,omitempty" yaml:"max_conversation_tokens"`
	MaxConversationCostUSD float64 `json:"max_conversation_cost_usd,omitempty" yaml:"max_conversation_cost_usd"`
	// MaxIdleExchanges is how often two agents may go back and forth without new
	// evidence. MaxRepeats is how many messages in a row may repeat an earlier one.
	MaxIdleExchanges int `json:"max_idle_exchanges,omitempty" yaml:"max_idle_exchanges"`
	MaxRepeats       int `json:"max_repeats,omitempty" yaml:"max_repeats"`
	// AnswerDeadlineSeconds is how long an agent has to answer a question.
	AnswerDeadlineSeconds int `json:"answer_deadline_seconds,omitempty" yaml:"answer_deadline_seconds"`
}

// AdversarialVerifier configures the optional Propose-to-Decide verifier loop.
type AdversarialVerifier struct {
	Enabled             bool     `json:"enabled,omitempty" yaml:"enabled"`
	Provider            string   `json:"provider,omitempty" yaml:"provider"`
	Model               string   `json:"model,omitempty" yaml:"model"`
	MaxVerifierRounds   int      `json:"max_verifier_rounds,omitempty" yaml:"max_verifier_rounds"`
	RiskTiers           []string `json:"risk_tiers,omitempty" yaml:"risk_tiers"`
	ConfidenceThreshold float64  `json:"confidence_threshold,omitempty" yaml:"confidence_threshold"`
	OfflineVerdict      string   `json:"offline_verdict,omitempty" yaml:"offline_verdict"`
	OfflineDefects      []string `json:"offline_defects,omitempty" yaml:"offline_defects"`
}

// EscalationConfig hot-swaps a worker onto a stronger model after friction.
type EscalationConfig struct {
	Enabled               bool     `json:"enabled,omitempty" yaml:"enabled"`
	TargetModel           string   `json:"target_model,omitempty" yaml:"target_model"`
	TargetProvider        string   `json:"target_provider,omitempty" yaml:"target_provider"`
	MaxEscalations        int      `json:"max_escalations,omitempty" yaml:"max_escalations"`
	Triggers              []string `json:"triggers,omitempty" yaml:"triggers"`
	ConfidenceThreshold   float64  `json:"confidence_threshold,omitempty" yaml:"confidence_threshold"`
	ToolErrorThreshold    int      `json:"tool_error_threshold,omitempty" yaml:"tool_error_threshold"`
	EscalateAfterFailures int      `json:"escalate_after_failures,omitempty" yaml:"escalate_after_failures"`
	BudgetPercent         float64  `json:"budget_percent,omitempty" yaml:"budget_percent"`
	AsymmetricReview      bool     `json:"asymmetric_review,omitempty" yaml:"asymmetric_review"`
	OfflineTrigger        string   `json:"offline_trigger,omitempty" yaml:"offline_trigger"`
}

// SwarmRosterEntry is one participating specialist or verifier on a case.
type SwarmRosterEntry struct {
	ID           string     `json:"id"`
	Role         string     `json:"role"`
	Model        string     `json:"model,omitempty"`
	Owns         []string   `json:"owns,omitempty"`
	MustNotTouch []string   `json:"must_not_touch,omitempty"`
	DoneCriteria []string   `json:"done_criteria,omitempty"`
	Status       string     `json:"status"`
	Parked       bool       `json:"parked"`
	TokenUsage   TokenUsage `json:"token_usage"`
	ToolStatus   string     `json:"tool_status,omitempty"`
}

// SwarmTelemetry records escalation and per-model attribution for a case.
type SwarmTelemetry struct {
	Trigger         string                `json:"trigger,omitempty"`
	FromModel       string                `json:"from_model,omitempty"`
	ToModel         string                `json:"to_model,omitempty"`
	Escalations     int                   `json:"escalations,omitempty"`
	ModelUsage      map[string]TokenUsage `json:"model_usage,omitempty"`
	ModelCost       map[string]float64    `json:"model_cost,omitempty"`
	PreservedTraces int                   `json:"preserved_traces,omitempty"`
	BoardRounds     int                   `json:"board_rounds,omitempty"`
	CaseTokens      int                   `json:"case_tokens,omitempty"`
}

// SwarmState is the durable per-case swarm coordination record.
type SwarmState struct {
	ID        string             `json:"id"`
	CaseID    string             `json:"case_id"`
	DomainID  string             `json:"domain_id"`
	Roster    []SwarmRosterEntry `json:"roster"`
	Rounds    int                `json:"rounds"`
	Tokens    int                `json:"tokens"`
	CapReason string             `json:"cap_reason,omitempty"`
	Telemetry SwarmTelemetry     `json:"telemetry"`
	UpdatedAt string             `json:"updated_at"`
}

// TrajectoryStep is one replay node from brief to decision.
type TrajectoryStep struct {
	Seq    int    `json:"seq"`
	Kind   string `json:"kind"`
	Actor  string `json:"actor"`
	Label  string `json:"label"`
	Detail string `json:"detail,omitempty"`
	At     string `json:"at,omitempty"`
}

// CaseBoardView is the operator payload for a case board.
type CaseBoardView struct {
	CaseID     string             `json:"case_id"`
	Messages   []CaseBoardMessage `json:"messages"`
	Roster     []SwarmRosterEntry `json:"roster"`
	Trajectory []TrajectoryStep   `json:"trajectory"`
	State      SwarmState         `json:"state"`
}

// APIToken is a named, scoped, expiring credential. The raw secret is never stored.
type APIToken struct {
	ID            string   `json:"id"`
	ActorID       string   `json:"actor_id"`
	Name          string   `json:"name"`
	Scopes        []string `json:"scopes,omitempty"`
	ExpiresAt     string   `json:"expires_at,omitempty"`
	RevokedAt     string   `json:"revoked_at,omitempty"`
	CreatedAt     string   `json:"created_at"`
	LastUsedAt    string   `json:"last_used_at,omitempty"`
	Token         string   `json:"token,omitempty"`
	TenantID      string   `json:"tenant_id,omitempty"`
	FullAuthority bool     `json:"-"`
}

// SessionInfo is a stored browser session without the cookie secret.
type SessionInfo struct {
	ID        string `json:"id"`
	ActorID   string `json:"actor_id"`
	ExpiresAt string `json:"expires_at"`
	CreatedAt string `json:"created_at"`
}

// ReviewClaim is a soft reviewer lease.
type ReviewClaim struct {
	CaseID       string `json:"case_id"`
	ClaimedBy    string `json:"claimed_by"`
	ClaimedUntil string `json:"claimed_until"`
	ClaimedAt    string `json:"claimed_at"`
	SessionID    string `json:"session_id,omitempty"`
	RenewedAt    string `json:"renewed_at,omitempty"`
}

// ReviewQueueItem is one waiting case ranked for a reviewer.
type ReviewQueueItem struct {
	CaseID              string  `json:"case_id"`
	DomainID            string  `json:"domain_id"`
	ProposalID          string  `json:"proposal_id,omitempty"`
	Risk                string  `json:"risk"`
	Doubt               float64 `json:"doubt"`
	AgeSeconds          float64 `json:"age_seconds"`
	Priority            float64 `json:"priority"`
	ReviewRoute         string  `json:"review_route,omitempty"`
	RequiredAuthority   string  `json:"required_authority,omitempty"`
	ClaimedBy           string  `json:"claimed_by,omitempty"`
	ClaimedUntil        string  `json:"claimed_until,omitempty"`
	SLADueAt            string  `json:"sla_due_at,omitempty"`
	ReviewSeconds       float64 `json:"review_seconds,omitempty"`
	ExpertTimeLimit     float64 `json:"expert_time_limit"`
	CalibrationRequired bool    `json:"calibration_required,omitempty"`
}

// CalibrationReview is one independent reviewer vote before settlement.
type CalibrationReview struct {
	ID             string          `json:"id"`
	CaseID         string          `json:"case_id"`
	ProposalID     string          `json:"proposal_id"`
	DomainID       string          `json:"domain_id"`
	ActorID        string          `json:"actor_id"`
	Verdict        string          `json:"verdict"`
	Comment        string          `json:"comment,omitempty"`
	FieldDecisions []FieldDecision `json:"field_decisions,omitempty"`
	CreatedAt      string          `json:"created_at"`
}

// CalibrationReport measures human agreement and rubric ambiguity.
type CalibrationReport struct {
	DomainID       string         `json:"domain_id,omitempty"`
	Pairs          int            `json:"pairs"`
	Agreed         int            `json:"agreed"`
	Disagreed      int            `json:"disagreed"`
	RawAgreement   float64        `json:"raw_agreement"`
	CohenKappa     float64        `json:"cohen_kappa"`
	AmbiguousCases []string       `json:"ambiguous_cases,omitempty"`
	ByVerdict      map[string]int `json:"by_verdict,omitempty"`
}

// ForceOverride is a pending two-person force override.
type ForceOverride struct {
	ID              string         `json:"id"`
	Kind            string         `json:"kind"`
	SubjectID       string         `json:"subject_id"`
	DomainID        string         `json:"domain_id"`
	ActorID         string         `json:"actor_id"`
	SessionID       string         `json:"session_id,omitempty"`
	Signature       string         `json:"signature,omitempty"`
	Reason          string         `json:"reason"`
	Payload         map[string]any `json:"payload,omitempty"`
	Status          string         `json:"status"`
	SecondActorID   string         `json:"second_actor_id,omitempty"`
	SecondSessionID string         `json:"second_session_id,omitempty"`
	SecondSignature string         `json:"second_signature,omitempty"`
	CreatedAt       string         `json:"created_at"`
	SettledAt       string         `json:"settled_at,omitempty"`
}

// DurableStream is one URL-addressable append-only stream.
type DurableStream struct {
	ID          string `json:"id"`
	ContentType string `json:"content_type"`
	Closed      bool   `json:"closed"`
	NextSeq     int64  `json:"next_seq"`
	TailOffset  string `json:"tail_offset"`
	CreatedAt   string `json:"created_at"`
	ClosedAt    string `json:"closed_at,omitempty"`
	// PrunedThrough is the last message that retention deleted.
	PrunedThrough int64 `json:"-"`
}

// StreamMessage is one durable stream record.
type StreamMessage struct {
	StreamID      string `json:"stream_id"`
	Seq           int64  `json:"seq"`
	Offset        string `json:"offset"`
	Body          string `json:"body"`
	CreatedAt     string `json:"created_at"`
	ProducerID    string `json:"producer_id,omitempty"`
	ProducerEpoch int64  `json:"producer_epoch,omitempty"`
	ProducerSeq   int64  `json:"producer_seq,omitempty"`
}

// StreamAppend carries optional producer and close flags for an append.
type StreamAppend struct {
	ProducerID  string
	Epoch       int64
	Seq         int64
	HasProducer bool
	Close       bool
	At          string
	// MessageID makes an append safe to repeat: the stream keeps one message of each id.
	MessageID string
	// BoardSeq numbers a case board post. A closed stream still takes posts.
	BoardSeq int
	// Tail, when set, is the number of the last message that the caller has read. The
	// append fails when there is a newer one.
	Tail *int64
	// DeadlineAt asks for a look at the stream at that time.
	DeadlineAt string
}

// StreamDeadline says when to look for something in a stream that is overdue.
type StreamDeadline struct {
	ID         string `json:"id"`
	StreamID   string `json:"stream_id"`
	DeadlineAt string `json:"deadline_at"`
}

// StreamAppendResult is the durable outcome of an append or close.
type StreamAppendResult struct {
	NextOffset    string `json:"next_offset"`
	Closed        bool   `json:"closed"`
	Duplicate     bool   `json:"duplicate"`
	StaleEpoch    bool   `json:"stale_epoch"`
	SeqGap        bool   `json:"seq_gap"`
	ExpectedSeq   int64  `json:"expected_seq,omitempty"`
	ReceivedSeq   int64  `json:"received_seq,omitempty"`
	ProducerEpoch int64  `json:"producer_epoch,omitempty"`
	ProducerSeq   int64  `json:"producer_seq,omitempty"`
	ContentType   string `json:"content_type,omitempty"`
}

const (
	DeferredKindHumanApproval = "human_approval"
	DeferredKindQuorum        = "quorum"
	DeferredKindAsyncWebhook  = "async_webhook"
	DeferredPending           = "pending"
	DeferredResolved          = "resolved"
	DeferredCancelled         = "cancelled"
)

// DeferredToolRequest pauses a run until a person, quorum, or webhook resumes it.
type DeferredToolRequest struct {
	ID         string         `json:"id"`
	CaseID     string         `json:"case_id"`
	RunID      string         `json:"run_id"`
	Turn       int            `json:"turn"`
	ToolName   string         `json:"tool_name"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	Kind       string         `json:"kind"`
	Status     string         `json:"status"`
	Request    map[string]any `json:"request,omitempty"`
	Result     map[string]any `json:"result,omitempty"`
	CreatedAt  string         `json:"created_at"`
	ResolvedAt string         `json:"resolved_at,omitempty"`
	ResolvedBy string         `json:"resolved_by,omitempty"`
}

// DeferredToolResult resumes a paused tool call.
type DeferredToolResult struct {
	RequestID string         `json:"request_id"`
	CaseID    string         `json:"case_id"`
	RunID     string         `json:"run_id"`
	Approved  bool           `json:"approved"`
	Output    map[string]any `json:"output,omitempty"`
	ActorID   string         `json:"actor_id,omitempty"`
}

// InvestigationRun is a durable dataset-level discovery question.
type InvestigationRun struct {
	ID                string           `json:"id"`
	DomainID          string           `json:"domain_id"`
	TenantID          string           `json:"tenant_id,omitempty"`
	Question          string           `json:"question"`
	Status            string           `json:"status"`
	State             string           `json:"state"`
	Sources           []string         `json:"sources,omitempty"`
	Filters           map[string]any   `json:"filters,omitempty"`
	TimeRange         map[string]any   `json:"time_range,omitempty"`
	Measures          []string         `json:"measures,omitempty"`
	GroupBy           []string         `json:"group_by,omitempty"`
	SnapshotID        string           `json:"snapshot_id,omitempty"`
	SnapshotVersion   int              `json:"snapshot_version,omitempty"`
	DiscoveryIDs      []string         `json:"discovery_ids,omitempty"`
	HoldoutIDs        []string         `json:"holdout_ids,omitempty"`
	Patterns          []map[string]any `json:"patterns,omitempty"`
	NoPattern         bool             `json:"no_pattern"`
	Truncated         bool             `json:"truncated,omitempty"`
	Warning           string           `json:"warning,omitempty"`
	Budget            map[string]any   `json:"budget,omitempty"`
	TokensUsed        int              `json:"tokens_used,omitempty"`
	CostUSD           float64          `json:"cost_usd,omitempty"`
	CostPerFinding    float64          `json:"cost_per_confirmed_finding,omitempty"`
	CancelRequested   bool             `json:"cancel_requested,omitempty"`
	Error             string           `json:"error,omitempty"`
	Swarm             bool             `json:"swarm,omitempty"`
	Seed              int64            `json:"seed,omitempty"`
	PartitionBy       []string         `json:"partition_by,omitempty"`
	PartitionKind     string           `json:"partition_kind,omitempty"`
	MaxRounds         int              `json:"max_rounds,omitempty"`
	CurrentRound      int              `json:"current_round,omitempty"`
	StopReason        string           `json:"stop_reason,omitempty"`
	HypothesisCount   int              `json:"hypothesis_count,omitempty"`
	ConfirmedPatterns []map[string]any `json:"confirmed_patterns,omitempty"`
	FailedPartitions  []string         `json:"failed_partitions,omitempty"`
	SkippedPartitions []string         `json:"skipped_partitions,omitempty"`
	CriticWakes       int              `json:"critic_wakes,omitempty"`
	ObjectiveFlags    []string         `json:"objective_flags,omitempty"`
	HoldoutRecords    []map[string]any `json:"holdout_records,omitempty"`
	Scripts           []string         `json:"scripts,omitempty"`
	DoneCriteria      *DoneCriteria    `json:"done_criteria,omitempty"`
	DoneUnchecked     bool             `json:"done_unchecked,omitempty"`
	DoneEvaluationID  string           `json:"done_evaluation_id,omitempty"`
	IntakeID          string           `json:"intake_id,omitempty"`
	IntakeStatus      string           `json:"intake_status,omitempty"`
	PlanGoal          string           `json:"plan_goal,omitempty"`
	IntakeRecords     []map[string]any `json:"intake_records,omitempty"`
	Transcript        []map[string]any `json:"transcript,omitempty"`
	CreatedAt         string           `json:"created_at"`
	UpdatedAt         string           `json:"updated_at"`
	FinishedAt        string           `json:"finished_at,omitempty"`
	// TraceID is the OpenTelemetry trace of the latest run.
	TraceID string `json:"trace_id,omitempty"`
}

// DatasetSnapshot is a versioned frozen dataset used by an investigation.
type DatasetSnapshot struct {
	ID        string           `json:"id"`
	RunID     string           `json:"run_id"`
	DomainID  string           `json:"domain_id"`
	Version   int              `json:"version"`
	Records   []map[string]any `json:"records"`
	Tables    any              `json:"tables,omitempty"`
	RowCount  int              `json:"row_count"`
	Truncated bool             `json:"truncated,omitempty"`
	Complete  bool             `json:"complete"`
	Warning   string           `json:"warning,omitempty"`
	CreatedAt string           `json:"created_at"`
}

const (
	InvestigationQueued    = "queued"
	InvestigationRunning   = "running"
	InvestigationCompleted = "completed"
	InvestigationCancelled = "cancelled"
	InvestigationFailed    = "failed"
	InvestigationBudget    = "budget_exhausted"
)

// StepCheckpoint records one completed LLM or tool step.
type StepCheckpoint struct {
	ID        string         `json:"id"`
	CaseID    string         `json:"case_id"`
	RunID     string         `json:"run_id"`
	Turn      int            `json:"turn"`
	Step      int            `json:"step"`
	Kind      string         `json:"kind"`
	Status    string         `json:"status"`
	Payload   map[string]any `json:"payload,omitempty"`
	CreatedAt string         `json:"created_at"`
}

// LivePrediction is a persisted forecast or decision awaiting a realized outcome.
type LivePrediction struct {
	ID                string         `json:"id"`
	DomainID          string         `json:"domain_id"`
	CaseID            string         `json:"case_id"`
	ProposalID        string         `json:"proposal_id,omitempty"`
	DecisionID        string         `json:"decision_id,omitempty"`
	TargetField       string         `json:"target_field,omitempty"`
	Predicted         any            `json:"predicted"`
	LessonIDs         []string       `json:"lesson_ids,omitempty"`
	ConfigurationID   string         `json:"configuration_id,omitempty"`
	ExpectedObserveAt string         `json:"expected_observe_at,omitempty"`
	CreatedAt         string         `json:"created_at"`
	MatchedOutcomeID  string         `json:"matched_outcome_id,omitempty"`
	Score             *float64       `json:"score,omitempty"`
	Metrics           map[string]any `json:"metrics,omitempty"`
	RawPredicted      any            `json:"raw_predicted,omitempty"`
	ModelName         string         `json:"model_name,omitempty"`
}

// LiveOutcome is a realized actual linked to a prior prediction.
type LiveOutcome struct {
	ID             string         `json:"id"`
	DomainID       string         `json:"domain_id"`
	CaseID         string         `json:"case_id,omitempty"`
	PredictionID   string         `json:"prediction_id,omitempty"`
	TargetField    string         `json:"target_field,omitempty"`
	Actual         any            `json:"actual"`
	Censored       bool           `json:"censored,omitempty"`
	CensorReason   string         `json:"censor_reason,omitempty"`
	ObservedAt     string         `json:"observed_at"`
	AvailableAt    string         `json:"available_at,omitempty"`
	IdempotencyKey string         `json:"idempotency_key,omitempty"`
	Revision       int            `json:"revision"`
	PreviousID     string         `json:"previous_id,omitempty"`
	ActorID        string         `json:"actor_id,omitempty"`
	Score          *float64       `json:"score,omitempty"`
	Metrics        map[string]any `json:"metrics,omitempty"`
	Late           bool           `json:"late,omitempty"`
	Unmatched      bool           `json:"unmatched,omitempty"`
	CreatedAt      string         `json:"created_at"`
	FindingID      string         `json:"finding_id,omitempty"`
	FindingType    string         `json:"finding_type,omitempty"`
	FindingClaim   string         `json:"finding_claim,omitempty"`
	ActionID       string         `json:"action_id,omitempty"`
	PreMetric      *float64       `json:"pre_metric,omitempty"`
	PostMetric     *float64       `json:"post_metric,omitempty"`
	HigherIsBetter *bool          `json:"higher_is_better,omitempty"`
	// ControlPre and ControlPost are the metric of a group the action did not touch.
	// Counterfactual is what the metric would have been without the action.
	ControlPre      *float64           `json:"control_pre,omitempty"`
	ControlPost     *float64           `json:"control_post,omitempty"`
	Counterfactual  *float64           `json:"counterfactual,omitempty"`
	Guardrails      []GuardrailReading `json:"guardrails,omitempty"`
	ModelName       string             `json:"model_name,omitempty"`
	VerificationIDs []string           `json:"verification_ids,omitempty"`
	// LoopErrors are steps of the closed loop that failed after the outcome was
	// stored, such as a rollback that will be retried.
	LoopErrors []string `json:"loop_errors,omitempty"`
}

// OutcomeRevision is an auditable correction of a previously ingested actual.
type OutcomeRevision struct {
	ID        string `json:"id"`
	OutcomeID string `json:"outcome_id"`
	Previous  any    `json:"previous"`
	Corrected any    `json:"corrected"`
	ActorID   string `json:"actor_id,omitempty"`
	Reason    string `json:"reason,omitempty"`
	CreatedAt string `json:"created_at"`
}

// LiveCalibrationReport summarizes live forecast error for a domain.
type LiveCalibrationReport struct {
	DomainID     string             `json:"domain_id"`
	Matched      int                `json:"matched"`
	Censored     int                `json:"censored"`
	Unmatched    int                `json:"unmatched"`
	MeanScore    float64            `json:"mean_score"`
	Metrics      map[string]float64 `json:"metrics,omitempty"`
	CandidateIDs []string           `json:"candidate_lesson_ids,omitempty"`
}

// PointInTimeBacktest is a historical replay with an as-of cutoff.
type PointInTimeBacktest struct {
	ID                       string           `json:"id"`
	DomainID                 string           `json:"domain_id"`
	AsOf                     string           `json:"as_of"`
	Horizon                  string           `json:"horizon,omitempty"`
	TrainingCutoff           string           `json:"training_cutoff,omitempty"`
	UnknownAvailability      string           `json:"unknown_availability"`
	HistoricalCutoffEnforced bool             `json:"historical_cutoff_enforced"`
	Unverified               bool             `json:"unverified,omitempty"`
	Cases                    int              `json:"cases"`
	MeanScore                float64          `json:"mean_score"`
	LeakageBlocked           []map[string]any `json:"leakage_blocked,omitempty"`
	CaseScores               []map[string]any `json:"case_scores,omitempty"`
	CreatedAt                string           `json:"created_at"`
}

// RollingOriginReport is a sequence of point-in-time forecast backtests.
type RollingOriginReport struct {
	ID        string                `json:"id"`
	DomainID  string                `json:"domain_id"`
	Horizon   string                `json:"horizon"`
	Origins   []PointInTimeBacktest `json:"origins"`
	CreatedAt string                `json:"created_at"`
}

const (
	FindingSubmitted   = "submitted"
	FindingValidating  = "validating"
	FindingValidated   = "validated"
	FindingFailed      = "failed"
	FindingRejected    = "rejected"
	FindingApproved    = "approved"
	FindingInvestigate = "investigate"
	FindingPaused      = "paused"
	FindingWithdrawn   = "withdrawn"

	PatternHealthy          = "healthy"
	PatternWeakening        = "weakening"
	PatternExpired          = "expired"
	PatternInsufficientData = "insufficient_data"

	DeferredFallbackDeny          = "deny"
	DeferredFallbackEscalate      = "escalate"
	DeferredFallbackAutoArbitrate = "auto_arbitrate"
)

// FindingEvidence is one supporting or contradicting record attached to a finding.
type FindingEvidence struct {
	Kind    string         `json:"kind,omitempty"`
	Ref     string         `json:"ref,omitempty"`
	CaseID  string         `json:"case_id,omitempty"`
	Note    string         `json:"note,omitempty"`
	Payload map[string]any `json:"payload,omitempty"`
}

// FindingStatistics are caller-supplied figures. They are never treated as verified.
type FindingStatistics struct {
	Statistic     float64        `json:"statistic,omitempty"`
	PValue        float64        `json:"p_value,omitempty"`
	AdjustedP     float64        `json:"adjusted_p,omitempty"`
	EffectSize    float64        `json:"effect_size,omitempty"`
	Holdout       map[string]any `json:"holdout,omitempty"`
	Verified      bool           `json:"verified,omitempty"`
	ClaimedByUser bool           `json:"claimed_by_user,omitempty"`
}

// FindingSubmission is an untrusted external or internal pattern candidate.
type FindingSubmission struct {
	ID                 string            `json:"id"`
	DomainID           string            `json:"domain_id"`
	TenantID           string            `json:"tenant_id,omitempty"`
	Statement          string            `json:"statement"`
	Slice              string            `json:"slice,omitempty"`
	Mechanism          string            `json:"mechanism,omitempty"`
	TimeRange          map[string]any    `json:"time_range,omitempty"`
	SuggestedEffect    map[string]any    `json:"suggested_effect,omitempty"`
	DatasetRef         string            `json:"dataset_ref,omitempty"`
	Supporting         []FindingEvidence `json:"supporting,omitempty"`
	Contradicting      []FindingEvidence `json:"contradicting,omitempty"`
	ClaimedStatistics  FindingStatistics `json:"claimed_statistics"`
	VerifiedStatistics map[string]any    `json:"verified_statistics,omitempty"`
	Status             string            `json:"status"`
	ValidationStatus   string            `json:"validation_status,omitempty"`
	UntrustedSource    bool              `json:"untrusted_source"`
	External           bool              `json:"external"`
	Provenance         string            `json:"provenance"`
	SubmittedBy        string            `json:"submitted_by,omitempty"`
	IdempotencyKey     string            `json:"idempotency_key,omitempty"`
	PatternID          string            `json:"pattern_id,omitempty"`
	LessonID           string            `json:"lesson_id,omitempty"`
	DiscoveryRunID     string            `json:"discovery_run_id,omitempty"`
	ActivateRequested  bool              `json:"activate_requested,omitempty"`
	MonitorState       string            `json:"monitor_state,omitempty"`
	Confidence         float64           `json:"confidence,omitempty"`
	CreatedAt          string            `json:"created_at"`
	UpdatedAt          string            `json:"updated_at"`
}

// PatternReviewAction is one authorized review decision.
type PatternReviewAction struct {
	ID        string `json:"id"`
	PatternID string `json:"pattern_id"`
	FindingID string `json:"finding_id,omitempty"`
	Action    string `json:"action"`
	ActorID   string `json:"actor_id"`
	Reason    string `json:"reason,omitempty"`
	Note      string `json:"note,omitempty"`
	CreatedAt string `json:"created_at"`
}

// PatternMonitorSample is one revalidation window.
type PatternMonitorSample struct {
	At             string  `json:"at"`
	State          string  `json:"state"`
	Support        int     `json:"support"`
	EffectSize     float64 `json:"effect_size"`
	Direction      string  `json:"direction,omitempty"`
	Residual       float64 `json:"residual,omitempty"`
	PValue         float64 `json:"p_value"`
	BaselineP      float64 `json:"baseline_p"`
	BaselineEffect float64 `json:"baseline_effect"`
}

// PatternMonitorRecord tracks a confirmed pattern over time.
type PatternMonitorRecord struct {
	ID              string                 `json:"id"`
	PatternID       string                 `json:"pattern_id"`
	FindingID       string                 `json:"finding_id,omitempty"`
	DomainID        string                 `json:"domain_id"`
	LessonID        string                 `json:"lesson_id,omitempty"`
	State           string                 `json:"state"`
	BaselineP       float64                `json:"baseline_p"`
	BaselineEffect  float64                `json:"baseline_effect"`
	BaselineSupport int                    `json:"baseline_support"`
	History         []PatternMonitorSample `json:"history,omitempty"`
	LastAlertKey    string                 `json:"last_alert_key,omitempty"`
	// StartedAt is when monitoring began. Cases from before it helped find the pattern.
	StartedAt string `json:"started_at,omitempty"`
	UpdatedAt string `json:"updated_at"`
}

// PatternAlert is a deduplicated owner alert that a pattern stopped holding.
type PatternAlert struct {
	ID             string         `json:"id"`
	PatternID      string         `json:"pattern_id"`
	FindingID      string         `json:"finding_id,omitempty"`
	DomainID       string         `json:"domain_id"`
	Kind           string         `json:"kind"`
	State          string         `json:"state"`
	Title          string         `json:"title"`
	Body           string         `json:"body"`
	Original       map[string]any `json:"original,omitempty"`
	Current        map[string]any `json:"current,omitempty"`
	Acknowledged   bool           `json:"acknowledged"`
	AcknowledgedBy string         `json:"acknowledged_by,omitempty"`
	CreatedAt      string         `json:"created_at"`
}

// PausedTurnError is returned when a new turn arrives on a deferred pause.
type PausedTurnError struct {
	CaseID     string `json:"case_id"`
	DeferredID string `json:"deferred_id"`
	Kind       string `json:"kind"`
	Status     string `json:"status"`
	Message    string `json:"message"`
	Resolve    string `json:"resolve"`
}

func (e PausedTurnError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return "case is paused for deferred tool " + e.DeferredID
}

const (
	HypothesisProposed     = "proposed"
	HypothesisTesting      = "testing"
	HypothesisSupported    = "supported"
	HypothesisRejected     = "rejected"
	HypothesisInconclusive = "inconclusive"
	HypothesisDuplicate    = "duplicate"
	HypothesisFailed       = "failed"

	ExecutionOK       = "ok"
	ExecutionError    = "execution_error"
	ExecutionPending  = "pending"
	ExecutionRepaired = "repaired"

	FindingKindFinding   = "finding"
	FindingKindSupport   = "support"
	FindingKindChallenge = "challenge"
	FindingKindExecution = "execution_error"
)

// HypothesisRecord is one durable tried-hypothesis ledger row.
type HypothesisRecord struct {
	ID              string         `json:"id"`
	DomainID        string         `json:"domain_id"`
	InvestigationID string         `json:"investigation_id"`
	TenantID        string         `json:"tenant_id,omitempty"`
	Fingerprint     string         `json:"fingerprint"`
	SnapshotHash    string         `json:"snapshot_hash"`
	Slice           map[string]any `json:"slice,omitempty"`
	Mechanism       string         `json:"mechanism,omitempty"`
	Measure         string         `json:"measure,omitempty"`
	Statement       string         `json:"statement,omitempty"`
	Status          string         `json:"status"`
	Proposer        string         `json:"proposer,omitempty"`
	Round           int            `json:"round,omitempty"`
	RawP            float64        `json:"raw_p,omitempty"`
	AdjustedP       float64        `json:"adjusted_p,omitempty"`
	EvidenceRefs    []string       `json:"evidence_refs,omitempty"`
	NearDuplicateOf string         `json:"near_duplicate_of,omitempty"`
	Similarity      float64        `json:"similarity,omitempty"`
	CreatedAt       string         `json:"created_at"`
	UpdatedAt       string         `json:"updated_at"`
}

// InvestigationFinding is one shared blackboard entry for a discovery swarm.
type InvestigationFinding struct {
	ID              string         `json:"id"`
	InvestigationID string         `json:"investigation_id"`
	DomainID        string         `json:"domain_id"`
	TenantID        string         `json:"tenant_id,omitempty"`
	Round           int            `json:"round"`
	AuthorID        string         `json:"author_id"`
	AuthorRole      string         `json:"author_role,omitempty"`
	Kind            string         `json:"kind"`
	Hypothesis      string         `json:"hypothesis,omitempty"`
	Slice           map[string]any `json:"slice,omitempty"`
	Mechanism       string         `json:"mechanism,omitempty"`
	EvidenceRefs    []string       `json:"evidence_refs,omitempty"`
	Statistics      map[string]any `json:"statistics,omitempty"`
	Confidence      float64        `json:"confidence,omitempty"`
	ExecutionStatus string         `json:"execution_status"`
	Body            string         `json:"body"`
	TargetFindingID string         `json:"target_finding_id,omitempty"`
	CreatedAt       string         `json:"created_at"`
}

// InvestigationRound is one persisted coordinator round.
type InvestigationRound struct {
	ID              string           `json:"id"`
	InvestigationID string           `json:"investigation_id"`
	Round           int              `json:"round"`
	FollowUps       []map[string]any `json:"follow_ups,omitempty"`
	StopReason      string           `json:"stop_reason,omitempty"`
	Metric          float64          `json:"metric,omitempty"`
	HoldoutMetric   float64          `json:"holdout_metric,omitempty"`
	ObjectiveOK     bool             `json:"objective_ok"`
	CriticWoke      bool             `json:"critic_woke,omitempty"`
	CriticReason    string           `json:"critic_reason,omitempty"`
	ArbiterVerdict  string           `json:"arbiter_verdict,omitempty"`
	CreatedAt       string           `json:"created_at"`
}

// InvestigationPartition is one durable search partition with a fenced lease.
type InvestigationPartition struct {
	ID              string           `json:"id"`
	InvestigationID string           `json:"investigation_id"`
	PartitionKey    string           `json:"partition_key"`
	Kind            string           `json:"kind,omitempty"`
	Status          string           `json:"status"`
	RecordIDs       []string         `json:"record_ids,omitempty"`
	Holder          string           `json:"holder,omitempty"`
	FencingToken    string           `json:"fencing_token,omitempty"`
	LeaseUntil      string           `json:"lease_until,omitempty"`
	EstimatedCost   float64          `json:"estimated_cost,omitempty"`
	ExpectedValue   float64          `json:"expected_value,omitempty"`
	Score           float64          `json:"score,omitempty"`
	Findings        []map[string]any `json:"findings,omitempty"`
	Error           string           `json:"error,omitempty"`
	Round           int              `json:"round,omitempty"`
	EverCompleted   bool             `json:"ever_completed,omitempty"`
	CreatedAt       string           `json:"created_at"`
	UpdatedAt       string           `json:"updated_at"`
}

// BusinessValueRun is one persisted retail dollar-scoring report.
type BusinessValueRun struct {
	ID          string         `json:"id"`
	TenantID    string         `json:"tenant_id,omitempty"`
	DatasetID   string         `json:"dataset_id"`
	Method      string         `json:"method"`
	Currency    string         `json:"currency"`
	CostVersion string         `json:"cost_version"`
	Modeled     bool           `json:"modeled"`
	Label       string         `json:"label"`
	Report      map[string]any `json:"report"`
	CSV         string         `json:"csv,omitempty"`
	CreatedAt   string         `json:"created_at"`
	CreatedBy   string         `json:"created_by,omitempty"`
}

// PublicSubmission records a local benchmark artifact and its external status.
type PublicSubmission struct {
	ID            string             `json:"id"`
	TenantID      string             `json:"tenant_id,omitempty"`
	Benchmark     string             `json:"benchmark"`
	Dataset       string             `json:"dataset"`
	Split         string             `json:"split,omitempty"`
	License       string             `json:"license,omitempty"`
	Synthetic     bool               `json:"synthetic"`
	Official      bool               `json:"official"`
	Status        string             `json:"status"`
	StatusLink    string             `json:"status_link,omitempty"`
	ArtifactDir   string             `json:"artifact_dir,omitempty"`
	Metrics       map[string]float64 `json:"metrics,omitempty"`
	Notes         string             `json:"notes,omitempty"`
	AutoSubmitted bool               `json:"auto_submitted"`
	CreatedAt     string             `json:"created_at"`
	UpdatedAt     string             `json:"updated_at"`
	CreatedBy     string             `json:"created_by,omitempty"`
}

// ChallengePackRecord is one adversarial domain-pack intake result.
type ChallengePackRecord struct {
	ID          string   `json:"id"`
	TenantID    string   `json:"tenant_id,omitempty"`
	Name        string   `json:"name"`
	Path        string   `json:"path"`
	License     string   `json:"license,omitempty"`
	Status      string   `json:"status"`
	Reason      string   `json:"reason,omitempty"`
	PrivateHold bool     `json:"private_holdout"`
	Files       []string `json:"files,omitempty"`
	EvalSummary string   `json:"eval_summary,omitempty"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
	CreatedBy   string   `json:"created_by,omitempty"`
}

// GeneralityReport is one published cross-field generality evaluation.
type GeneralityReport struct {
	ID              string           `json:"id"`
	Formula         string           `json:"formula"`
	GeneralityIndex float64          `json:"generality_index"`
	WorstDomain     float64          `json:"worst_domain"`
	MeanRelative    float64          `json:"mean_relative"`
	Runnable        int              `json:"runnable"`
	NNonRetail      int              `json:"n_non_retail"`
	FDRLimit        float64          `json:"fdr_limit"`
	Offline         bool             `json:"offline"`
	Packs           []map[string]any `json:"packs,omitempty"`
	CreatedAt       string           `json:"created_at"`
}

// LearningCurveRun is one chronological replay against a frozen copy.
type LearningCurveRun struct {
	ID               string           `json:"id"`
	Status           string           `json:"status"`
	Dataset          string           `json:"dataset"`
	Scenario         string           `json:"scenario"`
	Months           int              `json:"months"`
	Seed             int64            `json:"seed"`
	Step             int              `json:"step"`
	ApprovalPolicy   string           `json:"approval_policy"`
	LearningLessons  []string         `json:"learning_lessons,omitempty"`
	FrozenLessons    []string         `json:"frozen_lessons,omitempty"`
	Monthly          []map[string]any `json:"monthly,omitempty"`
	Events           []map[string]any `json:"events,omitempty"`
	Expiry           map[string]any   `json:"expiry,omitempty"`
	Summary          map[string]any   `json:"summary,omitempty"`
	WorkDir          string           `json:"work_dir,omitempty"`
	FutureMutationOK bool             `json:"future_mutation_ok"`
	// MutatedFuture is set when the run replayed changed release-test days.
	MutatedFuture bool   `json:"mutated_future,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}
