package domains

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/done"
	"github.com/idristarwala/agent-factory/internal/forecast"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/santhosh-tekuri/jsonschema/v5"
	"gopkg.in/yaml.v3"
)

type Domain struct {
	ID      string `json:"id" yaml:"id"`
	Version string `json:"version" yaml:"version"`
	Goal    string `json:"goal" yaml:"goal"`
	// Mode is "investigation" for a pack whose agents explore datasets instead of
	// answering cases. Such a pack needs no case_definition or answers.
	Mode                      string                      `json:"mode,omitempty" yaml:"mode"`
	CaseDefinition            string                      `json:"case_definition" yaml:"case_definition"`
	AllowedAnswers            []string                    `json:"allowed_answers" yaml:"allowed_answers"`
	AnswerFields              []model.AnswerField         `json:"answer_fields" yaml:"answer_fields"`
	AllowedActions            []string                    `json:"allowed_actions" yaml:"allowed_actions"`
	Authorities               map[string][]string         `json:"authorities" yaml:"authorities"`
	Risk                      string                      `json:"risk" yaml:"risk"`
	SpendingLimit             float64                     `json:"spending_limit" yaml:"spending_limit"`
	UnlimitedSpending         bool                        `json:"unlimited_spending,omitempty" yaml:"unlimited_spending"`
	HMax                      float64                     `json:"h_max" yaml:"h_max"`
	ExpertTimeLimit           float64                     `json:"expert_time_limit" yaml:"expert_time_limit"`
	CannotAnswerScore         float64                     `json:"cannot_answer_score" yaml:"cannot_answer_score"`
	PersonMustDecideScore     float64                     `json:"person_must_decide_score" yaml:"person_must_decide_score"`
	PersonRequired            *model.PersonRequired       `json:"person_required,omitempty" yaml:"person_required"`
	Sources                   []map[string]any            `json:"sources" yaml:"sources"`
	Checks                    []map[string]any            `json:"checks" yaml:"checks"`
	Examples                  []map[string]any            `json:"examples" yaml:"examples"`
	Words                     map[string]string           `json:"words" yaml:"words"`
	RandomReviewRate          *float64                    `json:"random_review_rate" yaml:"random_review_rate"`
	HighRiskRequiresTwoPeople bool                        `json:"high_risk_requires_two_people" yaml:"high_risk_requires_two_people"`
	MaxAttempts               int                         `json:"max_attempts" yaml:"max_attempts"`
	MaxToolSteps              int                         `json:"max_tool_steps" yaml:"max_tool_steps"`
	MaxTurns                  int                         `json:"max_turns" yaml:"max_turns"`
	MaxTokens                 int                         `json:"max_tokens" yaml:"max_tokens"`
	MCPReadOnly               bool                        `json:"mcp_read_only" yaml:"mcp_read_only"`
	MutatingTools             []string                    `json:"mutating_tools" yaml:"mutating_tools"`
	ReadOnlyTools             []string                    `json:"read_only_tools" yaml:"read_only_tools"`
	ToolTimeoutSeconds        float64                     `json:"tool_timeout_seconds" yaml:"tool_timeout_seconds"`
	Skill                     string                      `json:"skill"`
	OfflineRules              []map[string]any            `json:"offline_rules" yaml:"offline_rules"`
	Hash                      string                      `json:"hash"`
	Schema                    map[string]any              `json:"schema"`
	MCP                       []MCPServer                 `json:"mcp" yaml:"mcp"`
	ActionTargets             []ActionTarget              `json:"action_targets" yaml:"action_targets"`
	ExecutionMode             string                      `json:"execution_mode" yaml:"execution_mode"`
	TeamMode                  string                      `json:"team_mode" yaml:"team_mode"`
	Specialists               []model.SpecialistTemplate  `json:"specialists" yaml:"specialists"`
	SpecialistPolicy          model.SpecialistPolicy      `json:"specialist_policy" yaml:"specialist_policy"`
	AdversarialVerifier       model.AdversarialVerifier   `json:"adversarial_verifier" yaml:"adversarial_verifier"`
	Escalation                model.EscalationConfig      `json:"escalation" yaml:"escalation"`
	SwarmPolicy               model.SwarmPolicy           `json:"swarm_policy" yaml:"swarm_policy"`
	DecisionMemory            model.DecisionMemoryConfig  `json:"decision_memory" yaml:"decision_memory"`
	Memory                    model.MemoryConfig          `json:"memory" yaml:"memory"`
	Triggers                  []model.TriggerSpec         `json:"triggers" yaml:"triggers"`
	DownstreamDomains         []model.PipelineLink        `json:"downstream_domains" yaml:"downstream_domains"`
	PipelineLinks             []model.PipelineLink        `json:"pipeline_links" yaml:"pipeline_links"`
	Dir                       string                      `json:"dir,omitempty"`
	Extends                   ExtendsRefs                 `json:"extends,omitempty" yaml:"extends"`
	Remove                    map[string][]string         `json:"remove,omitempty" yaml:"remove"`
	SkillMode                 string                      `json:"skill_mode,omitempty" yaml:"skill_mode"`
	SchemaMode                string                      `json:"schema_mode,omitempty" yaml:"schema_mode"`
	RolePrompts               map[string]string           `json:"role_prompts,omitempty"`
	Provenance                *Provenance                 `json:"provenance,omitempty"`
	Addons                    []string                    `json:"addons,omitempty" yaml:"addons"`
	Capabilities              []model.Capability          `json:"capabilities,omitempty" yaml:"capabilities"`
	Harness                   model.HarnessConfig         `json:"harness,omitempty" yaml:"harness"`
	TaintPolicy               model.TaintPolicy           `json:"taint_policy,omitempty" yaml:"taint_policy"`
	ReviewOps                 model.ReviewOpsConfig       `json:"review_ops,omitempty" yaml:"review_ops"`
	Arbiter                   model.ArbiterConfig         `json:"arbiter,omitempty" yaml:"arbiter"`
	CodeMode                  model.CodeModeConfig        `json:"code_mode,omitempty" yaml:"code_mode"`
	FallbackChain             []model.FallbackHop         `json:"fallback_chain,omitempty" yaml:"fallback_chain"`
	UnitCosts                 map[string]float64          `json:"unit_costs,omitempty" yaml:"unit_costs"`
	Scoring                   *model.ScoringConfig        `json:"scoring,omitempty" yaml:"scoring"`
	OutcomePull               *model.OutcomePullConfig    `json:"outcome_pull,omitempty" yaml:"outcome_pull"`
	UnknownAvailability       string                      `json:"unknown_availability,omitempty" yaml:"unknown_availability"`
	HarmPolicy                model.HarmPolicy            `json:"harm_policy,omitempty" yaml:"harm_policy"`
	Discovery                 model.DiscoveryPolicy       `json:"discovery,omitempty" yaml:"discovery"`
	GovernanceMode            string                      `json:"governance_mode,omitempty" yaml:"governance_mode"`
	DeferredPolicy            model.DeferredPolicy        `json:"deferred_policy,omitempty" yaml:"deferred_policy"`
	PatternMonitor            model.PatternMonitorConfig  `json:"pattern_monitor,omitempty" yaml:"pattern_monitor"`
	PatternVocab              model.PatternVocab          `json:"pattern_vocab,omitempty" yaml:"pattern_vocab"`
	DoneCriteria              *model.DoneCriteria         `json:"done_criteria,omitempty" yaml:"done_criteria"`
	Replication               model.ReplicationPolicy     `json:"replication,omitempty" yaml:"replication"`
	Replay                    model.ReplayPolicy          `json:"replay,omitempty" yaml:"replay"`
	TriageCascade             *model.TriageCascade        `json:"triage_cascade,omitempty" yaml:"triage_cascade"`
	Intake                    *model.IntakeConfig         `json:"intake,omitempty" yaml:"intake"`
	TrustLadder               model.TrustLadderConfig     `json:"trust_ladder,omitempty" yaml:"trust_ladder"`
	Critic                    model.CriticConfig          `json:"critic,omitempty" yaml:"critic"`
	ToolGuardrail             checks.InjectionConfig      `json:"tool_guardrail,omitempty" yaml:"tool_guardrail"`
	CommandPolicy             model.CommandPolicy         `json:"command_policy,omitempty" yaml:"command_policy"`
	EdgeCompress              model.EdgeCompressConfig    `json:"edge_compress,omitempty" yaml:"edge_compress"`
	WebSearch                 model.WebSearchConfig       `json:"web_search,omitempty" yaml:"web_search"`
	OutcomeAutonomy           model.OutcomeAutonomyConfig `json:"outcome_autonomy,omitempty" yaml:"outcome_autonomy"`
}

// ActionTarget is an operator-declared outside system for approved changes.
type ActionTarget struct {
	Name           string            `json:"name" yaml:"name"`
	Kind           string            `json:"kind" yaml:"kind"`
	URL            string            `json:"url" yaml:"url"`
	StateURL       string            `json:"state_url" yaml:"state_url"`
	LookupURL      string            `json:"lookup_url" yaml:"lookup_url"`
	Token          string            `json:"token" yaml:"token"`
	Headers        map[string]string `json:"headers" yaml:"headers"`
	TimeoutSeconds float64           `json:"timeout_seconds" yaml:"timeout_seconds"`
	Transport      string            `json:"transport" yaml:"transport"`
	Command        string            `json:"command" yaml:"command"`
	Args           []string          `json:"args" yaml:"args"`
	Tool           string            `json:"tool" yaml:"tool"`
	StateTool      string            `json:"state_tool" yaml:"state_tool"`
	LookupTool     string            `json:"lookup_tool" yaml:"lookup_tool"`
	UndoURL        string            `json:"undo_url" yaml:"undo_url"`
	ReadbackURL    string            `json:"readback_url" yaml:"readback_url"`
	UndoTool       string            `json:"undo_tool" yaml:"undo_tool"`
	Path           string            `json:"path" yaml:"path"`
}

type MCPServer struct {
	Name          string            `json:"name" yaml:"name"`
	Transport     string            `json:"transport" yaml:"transport"`
	Command       string            `json:"command" yaml:"command"`
	Args          []string          `json:"args" yaml:"args"`
	URL           string            `json:"url" yaml:"url"`
	ReadOnlyTools []string          `json:"read_only_tools" yaml:"read_only_tools"`
	Token         string            `json:"token,omitempty" yaml:"token"`
	TokenEnv      string            `json:"token_env,omitempty" yaml:"token_env"`
	Headers       map[string]string `json:"headers,omitempty" yaml:"headers"`
	HeadersEnv    map[string]string `json:"headers_env,omitempty" yaml:"headers_env"`
	Env           map[string]string `json:"env,omitempty" yaml:"env"`
	InheritEnv    bool              `json:"inherit_env,omitempty" yaml:"inherit_env"`
	OAuth         *MCPOAuth         `json:"oauth,omitempty" yaml:"oauth"`
}

// MCPOAuth is OAuth 2.1 acquisition for a Streamable HTTP MCP server.
type MCPOAuth struct {
	TokenURL            string   `json:"token_url" yaml:"token_url"`
	AuthorizationURL    string   `json:"authorization_url,omitempty" yaml:"authorization_url"`
	RedirectURL         string   `json:"redirect_url,omitempty" yaml:"redirect_url"`
	ResourceMetadataURL string   `json:"resource_metadata_url,omitempty" yaml:"resource_metadata_url"`
	GrantType           string   `json:"grant_type,omitempty" yaml:"grant_type"`
	ClientID            string   `json:"client_id,omitempty" yaml:"client_id"`
	ClientSecret        string   `json:"client_secret,omitempty" yaml:"client_secret"`
	ClientIDEnv         string   `json:"client_id_env,omitempty" yaml:"client_id_env"`
	ClientSecretEnv     string   `json:"client_secret_env,omitempty" yaml:"client_secret_env"`
	RefreshToken        string   `json:"refresh_token,omitempty" yaml:"refresh_token"`
	RefreshTokenEnv     string   `json:"refresh_token_env,omitempty" yaml:"refresh_token_env"`
	Scopes              []string `json:"scopes,omitempty" yaml:"scopes"`
	Audience            string   `json:"audience,omitempty" yaml:"audience"`
	Resource            string   `json:"resource,omitempty" yaml:"resource"`
}

func (s MCPServer) Stdio() bool {
	transport := strings.TrimSpace(s.Transport)
	if transport == "" {
		if strings.TrimSpace(s.URL) != "" {
			return false
		}
		return strings.TrimSpace(s.Command) != ""
	}
	return transport == "stdio"
}

func (s MCPServer) Argv() []string {
	fields := strings.Fields(s.Command)
	if len(s.Args) > 0 {
		return append(fields, s.Args...)
	}
	return fields
}

// ValidateDefinition checks optional Wave 2 and pipeline fields on an inline definition.
func ValidateDefinition(d *Domain) error {
	if d == nil {
		return fmt.Errorf("domain definition is required")
	}
	if err := validateMode(d); err != nil {
		return err
	}
	if err := validateAnswerFields(d.AnswerFields); err != nil {
		return err
	}
	if err := checks.ValidateAll(d.Checks); err != nil {
		return err
	}
	if err := validatePersonRequired(d.PersonRequired); err != nil {
		return err
	}
	if err := validatePersonRequiredFields(d.PersonRequired, d.AnswerFields); err != nil {
		return err
	}
	if err := validateSources(d.Sources); err != nil {
		return err
	}
	if err := validateMCPServers(d.MCP); err != nil {
		return err
	}
	if err := validateTaintPolicy(d); err != nil {
		return err
	}
	if err := validateWave2(d); err != nil {
		return err
	}
	if err := validateWave2Ops(d); err != nil {
		return err
	}
	if err := validateWave5(d); err != nil {
		return err
	}
	if err := validatePipelineLinks(d); err != nil {
		return err
	}
	if err := validateCapabilities(d.Capabilities); err != nil {
		return err
	}
	if err := validateWaveV1(d); err != nil {
		return err
	}
	if err := validateDoneCriteria(d); err != nil {
		return err
	}
	if err := validateReplication(d); err != nil {
		return err
	}
	if err := validateReplay(d); err != nil {
		return err
	}
	if err := validateTriageAndIntake(d); err != nil {
		return err
	}
	if err := validateTrustAndCritic(d); err != nil {
		return err
	}
	if err := validateOutcomeAutonomy(d); err != nil {
		return err
	}
	return validateV160Security(d)
}

func validateOutcomeAutonomy(d *Domain) error {
	if d == nil {
		return nil
	}
	cfg := d.OutcomeAutonomy
	if cfg.Enabled && cfg.Disabled {
		return fmt.Errorf("outcome_autonomy cannot be both enabled and disabled")
	}
	for _, rail := range cfg.Guardrails {
		if strings.TrimSpace(rail.Field) == "" || rail.HigherIsBetter == nil {
			return fmt.Errorf("each outcome_autonomy guardrail needs a field and higher_is_better")
		}
		if rail.MaxDegrade < 0 {
			return fmt.Errorf("outcome_autonomy guardrail max_degrade must be zero or positive")
		}
	}
	if cfg.MinScoredOutcomes < 0 || cfg.DriftWindow < 0 || cfg.CanaryBlastRadius < 0 || cfg.ExpandedBlastRadius < 0 || cfg.CalibrationMinSamples < 0 {
		return fmt.Errorf("outcome_autonomy counts must be zero or positive")
	}
	if cfg.PromoteScore < 0 || cfg.PromoteScore > 1 || cfg.DemoteScore < 0 || cfg.DemoteScore > 1 || cfg.DriftDrop < 0 || cfg.RollbackDegrade < 0 || cfg.VerificationMinScore < 0 || cfg.VerificationMinScore > 1 {
		return fmt.Errorf("outcome_autonomy scores must be between 0 and 1")
	}
	if cfg.CanaryCostUSD < 0 || cfg.ExpandedCostUSD < 0 || cfg.LoopBudgetUSD < 0 || cfg.ActionCostUSD < 0 {
		return fmt.Errorf("outcome_autonomy costs must be zero or positive")
	}
	if cfg.CostWindowHours < 0 {
		return fmt.Errorf("outcome_autonomy cost_window_hours must be zero or positive")
	}
	if cfg.MeasureAfterHours < 0 {
		return fmt.Errorf("outcome_autonomy measure_after_hours must be zero or positive")
	}
	return nil
}

func validateV160Security(d *Domain) error {
	if d == nil {
		return nil
	}
	switch strings.TrimSpace(d.ToolGuardrail.Action) {
	case "", checks.InjectionActionRedact, checks.InjectionActionWarn, checks.InjectionActionBlock:
	default:
		return fmt.Errorf("tool_guardrail.action must be redact, warn, or block")
	}
	switch strings.TrimSpace(d.CommandPolicy.Default) {
	case "", "allow", "ask", "deny":
	default:
		return fmt.Errorf("command_policy.default must be allow, ask, or deny")
	}
	for _, rule := range d.CommandPolicy.Rules {
		switch strings.TrimSpace(rule.Action) {
		case "allow", "ask", "deny":
		default:
			return fmt.Errorf("command_policy.rules action must be allow, ask, or deny")
		}
	}
	return nil
}

func validateReplication(d *Domain) error {
	if d == nil {
		return nil
	}
	if d.Replication.N < 0 {
		return fmt.Errorf("replication.n must be at least 1")
	}
	if d.Replication.Threshold < 0 {
		return fmt.Errorf("replication.threshold must be non-negative")
	}
	if d.Replication.CostUSD < 0 {
		return fmt.Errorf("replication.cost_usd must be non-negative")
	}
	return nil
}

func validateReplay(d *Domain) error {
	if d == nil {
		return nil
	}
	if d.Replay.Workers < 0 {
		return fmt.Errorf("replay.workers must be at least 1")
	}
	if d.Replay.MaxMissingRate < 0 || d.Replay.MaxMissingRate > 1 {
		return fmt.Errorf("replay.max_missing_rate must be between 0 and 1")
	}
	if d.Replay.EstimateTokensPerCall < 0 {
		return fmt.Errorf("replay.estimate_tokens_per_call must be non-negative")
	}
	return nil
}

func validateTriageAndIntake(d *Domain) error {
	if d == nil {
		return nil
	}
	if d.TriageCascade != nil {
		if d.TriageCascade.AuditRate < 0 || d.TriageCascade.AuditRate > 1 {
			return fmt.Errorf("triage_cascade.audit_rate must be between 0 and 1")
		}
		for _, stage := range d.TriageCascade.Stages {
			switch strings.TrimSpace(stage.Kind) {
			case "", model.TriageStageDeterministic, model.TriageStageCheapModel, model.TriageStageStrongModel:
			default:
				return fmt.Errorf("unknown triage stage kind %q", stage.Kind)
			}
		}
	}
	if d.Intake != nil && len(d.Intake.Questions) > model.MaxIntakeQuestions {
		return fmt.Errorf("intake.questions allows at most %d questions", model.MaxIntakeQuestions)
	}
	return nil
}

func validateTrustAndCritic(d *Domain) error {
	if d == nil {
		return nil
	}
	switch strings.TrimSpace(d.TrustLadder.DefaultTier) {
	case "", model.ToolTierAllowed, model.ToolTierNotYet, model.ToolTierNever, "not-yet":
	default:
		return fmt.Errorf("trust_ladder.default_tier must be allowed, not_yet, or never")
	}
	for name, tier := range d.TrustLadder.Tools {
		switch strings.TrimSpace(tier) {
		case model.ToolTierAllowed, model.ToolTierNotYet, model.ToolTierNever, "not-yet":
		default:
			return fmt.Errorf("trust_ladder.tools.%s must be allowed, not_yet, or never", name)
		}
	}
	switch strings.TrimSpace(d.TrustLadder.SecretPolicy) {
	case "", model.SecretPolicyBlock, model.SecretPolicyFlag:
	default:
		return fmt.Errorf("trust_ladder.secret_policy must be block or flag")
	}
	switch strings.TrimSpace(d.TrustLadder.DestructivePolicy) {
	case "", model.DestructivePolicyAllow, model.DestructivePolicyDeny, model.DestructivePolicyArbitrate, model.DestructivePolicyApprove:
	default:
		return fmt.Errorf("trust_ladder.destructive_policy must be deny, arbitrate, approve, or allow")
	}
	if d.Critic.CostThresholdUSD < 0 {
		return fmt.Errorf("critic.cost_threshold_usd must be zero or positive")
	}
	return nil
}

func validateDoneCriteria(d *Domain) error {
	if d == nil || d.DoneCriteria == nil {
		return nil
	}
	normalized, err := done.Normalize(*d.DoneCriteria)
	if err != nil {
		return err
	}
	d.DoneCriteria = &normalized
	return nil
}

func validateWaveV1(d *Domain) error {
	if d == nil {
		return nil
	}
	if d.Arbiter.MaxContestRounds < 0 {
		return fmt.Errorf("arbiter.max_contest_rounds must be zero or positive")
	}
	switch strings.ToLower(strings.TrimSpace(d.Arbiter.Provider)) {
	case "", "offline", "openai", "anthropic", "gemini", "xai", "grok", "openai-compatible":
	default:
		return fmt.Errorf("arbiter.provider must be a known provider name")
	}
	if d.CodeMode.TimeoutMS < 0 || d.CodeMode.CPUSeconds < 0 || d.CodeMode.MemoryMB < 0 || d.CodeMode.MaxSteps < 0 || d.CodeMode.MaxRows < 0 {
		return fmt.Errorf("code_mode caps must be zero or positive")
	}
	return nil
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

func Load(dir string) (*Domain, error) {
	return LoadWith(dir, LoadOptions{WriteLock: true})
}

// LoadWith loads a domain folder, resolving extends when the manifest declares it.
func LoadWith(dir string, opts LoadOptions) (*Domain, error) {
	pack, err := readPack(dir)
	if err != nil {
		// Preserve the historical missing-manifest error from readManifest.
		if _, manErr := readManifest(dir); manErr != nil {
			return nil, manErr
		}
		return nil, err
	}
	if len(pack.Domain.Extends) == 0 {
		return loadStandalone(pack)
	}
	resolved, err := ResolveWith(dir, opts)
	if err != nil {
		return nil, err
	}
	return resolved.Domain, nil
}

func loadStandalone(pack *packFiles) (*Domain, error) {
	manifest, err := readManifest(pack.Dir)
	if err != nil {
		return nil, err
	}
	// Policies come first so that the limits they set are checked too.
	applyPolicyLimits(manifest, pack.Policies)
	FillInvestigationDefaults(manifest)
	if err := validateLoaded(manifest); err != nil {
		return nil, err
	}
	if !pack.HasSkill {
		return nil, fmt.Errorf("SKILL.md is required: %w", os.ErrNotExist)
	}
	if err := validateSkillMode(manifest.SkillMode); err != nil {
		return nil, err
	}
	manifest.Skill = pack.Skill
	if pack.HasSkill {
		// Keep the original file text, including frontmatter, for packs that do not extend.
		raw, err := os.ReadFile(filepath.Join(pack.Dir, "SKILL.md"))
		if err != nil {
			return nil, fmt.Errorf("SKILL.md is required: %w", err)
		}
		manifest.Skill = string(raw)
	}
	manifest.Dir = pack.Dir
	if pack.HasSchema {
		manifest.Schema = pack.Schema
	}
	if len(pack.Prompts) > 0 {
		manifest.RolePrompts = pack.Prompts
	}
	manifest.Hash = pack.Hash
	if manifest.Version == "" {
		manifest.Version = pack.Hash[:12]
	}
	return manifest, nil
}

// validateLoaded is the one check every domain folder passes, with or without
// extends. Call it after policies are applied.
func validateLoaded(d *Domain) error {
	if err := validateMode(d); err != nil {
		return err
	}
	if d.ID == "" || d.Goal == "" || d.CaseDefinition == "" {
		return fmt.Errorf("domain manifest is missing id, goal, or case_definition")
	}
	if !(d.HMax > 0) || !(d.ExpertTimeLimit > 0) {
		return fmt.Errorf("harm limit h_max and expert time T must be positive")
	}
	if err := model.CheckSpending(d.SpendingLimit, d.UnlimitedSpending); err != nil {
		return err
	}
	if len(d.AllowedAnswers) == 0 && len(d.AnswerFields) == 0 && !investigationTask(d.PatternVocab.Tasks) {
		return fmt.Errorf("allowed_answers or answer_fields is required")
	}
	return ValidateDefinition(d)
}

func validateSources(raw []map[string]any) error {
	_, err := source.ParseAll(raw)
	return err
}

var mcpEnvNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func validateMCPServers(servers []MCPServer) error {
	for _, server := range servers {
		for key := range server.Env {
			name := strings.TrimSpace(key)
			if !mcpEnvNamePattern.MatchString(name) {
				return fmt.Errorf("mcp env name %q is invalid", key)
			}
		}
	}
	return nil
}

func validateTaintPolicy(d *Domain) error {
	if d == nil {
		return nil
	}
	return d.TaintPolicy.Validate()
}

func validateWave2(d *Domain) error {
	if d.MaxTokens < 0 {
		return fmt.Errorf("max_tokens must be zero or positive")
	}
	if d.ExecutionMode != "" && !model.ValidExecutionMode(d.ExecutionMode) {
		return fmt.Errorf("execution_mode must be live, practice, or shadow")
	}
	if d.ExecutionMode != "" {
		d.ExecutionMode = model.NormalizeExecutionMode(d.ExecutionMode)
	}
	switch strings.TrimSpace(d.TeamMode) {
	case "", model.TeamSingle, model.TeamSpecialists:
	default:
		return fmt.Errorf("team_mode must be single or specialists")
	}
	seen := map[string]bool{}
	for _, spec := range d.Specialists {
		id := strings.TrimSpace(spec.ID)
		if id == "" {
			id = strings.TrimSpace(spec.Role)
		}
		if id == "" {
			return fmt.Errorf("specialists entries need an id or role")
		}
		if seen[id] {
			return fmt.Errorf("duplicate specialist %q", id)
		}
		seen[id] = true
	}
	if _, err := TeamStages(d.Specialists); err != nil {
		return err
	}
	p := d.SpecialistPolicy
	if p.MaxSpecialists < 0 || p.MaxTotalTokens < 0 || p.MaxCostUSD < 0 || p.MaxTurnsPerSpecialist < 0 || p.MaxWallTimeSeconds < 0 || p.MinHeldOutCases < 0 {
		return fmt.Errorf("specialist_policy caps must be zero or positive")
	}
	if d.SwarmPolicy.MaxBoardRounds < 0 || d.SwarmPolicy.MaxReplies < 0 || d.SwarmPolicy.MaxCaseTokens < 0 {
		return fmt.Errorf("swarm_policy caps must be zero or positive")
	}
	if d.AdversarialVerifier.MaxVerifierRounds < 0 {
		return fmt.Errorf("adversarial_verifier.max_verifier_rounds must be zero or positive")
	}
	if d.Escalation.MaxEscalations < 0 {
		return fmt.Errorf("escalation.max_escalations must be zero or positive")
	}
	owned := map[string]string{}
	for _, spec := range d.Specialists {
		id := strings.TrimSpace(spec.ID)
		if id == "" {
			id = strings.TrimSpace(spec.Role)
		}
		for _, key := range spec.Owns {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			if prev, ok := owned[key]; ok && prev != id {
				return fmt.Errorf("overlapping specialist ownership of %q", key)
			}
			owned[key] = id
		}
	}
	return nil
}

func validateWave2Ops(d *Domain) error {
	if d.DecisionMemory.TopK < 0 {
		return fmt.Errorf("decision_memory.top_k must be zero or positive")
	}
	if d.DecisionMemory.MinSimilarity < 0 || d.DecisionMemory.MinSimilarity > 1 {
		return fmt.Errorf("decision_memory.min_similarity must be between 0 and 1")
	}
	if d.DecisionMemory.ConfigVersionDecay < 0 || d.DecisionMemory.ConfigVersionDecay > 1 {
		return fmt.Errorf("decision_memory.config_version_decay must be between 0 and 1")
	}
	switch strings.TrimSpace(d.Memory.GovernanceMode) {
	case "", model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned:
	default:
		return fmt.Errorf("memory.governance_mode must be autonomous, hybrid, or human_governed")
	}
	switch strings.TrimSpace(d.GovernanceMode) {
	case "", model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned:
	default:
		return fmt.Errorf("governance_mode must be autonomous, hybrid, or human_governed")
	}
	seen := map[string]bool{}
	for _, trig := range d.Triggers {
		id := strings.TrimSpace(trig.ID)
		if id == "" {
			return fmt.Errorf("triggers entries need an id")
		}
		if seen[id] {
			return fmt.Errorf("duplicate trigger %q", id)
		}
		seen[id] = true
		switch strings.ToLower(strings.TrimSpace(trig.Kind)) {
		case "schedule", "webhook":
		default:
			return fmt.Errorf("trigger %s: kind must be schedule or webhook", id)
		}
		if strings.EqualFold(trig.Kind, "schedule") && strings.TrimSpace(trig.Cron) == "" && trig.IntervalSeconds <= 0 {
			return fmt.Errorf("trigger %s: schedule needs cron or interval_seconds", id)
		}
	}
	return nil
}

func validatePipelineLinks(d *Domain) error {
	links := append([]model.PipelineLink{}, d.PipelineLinks...)
	links = append(links, d.DownstreamDomains...)
	seen := map[string]bool{}
	for i, link := range links {
		if strings.TrimSpace(link.DomainID) == "" {
			return fmt.Errorf("pipeline link needs domain_id")
		}
		id := strings.TrimSpace(link.ID)
		if id == "" {
			id = fmt.Sprintf("link-%d-%s", i+1, link.DomainID)
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		when := strings.ToLower(strings.TrimSpace(link.When))
		switch when {
		case "", "approved", "accept", "accepted", "delivered", "confirmed":
		default:
			return fmt.Errorf("pipeline link %s: when must be approved or delivered", id)
		}
		if link.MaxHopDepth < 0 {
			return fmt.Errorf("pipeline link %s: max_hop_depth must be zero or positive", id)
		}
		if link.TransformMaxSteps < 0 || link.TransformTimeoutMS < 0 || link.TransformMemoryMB < 0 {
			return fmt.Errorf("pipeline link %s: transform limits must be zero or positive", id)
		}
		if strings.TrimSpace(link.Transform) != "" {
			if len(link.Transform) > 8192 {
				return fmt.Errorf("pipeline link %s: transform exceeds 8192 bytes", id)
			}
		}
	}
	return nil
}

func validatePersonRequired(req *model.PersonRequired) error {
	if req == nil {
		return nil
	}
	if len(req.When) == 0 {
		return fmt.Errorf("person_required.when is required")
	}
	if _, err := checks.Parse(map[string]any{
		"id":     "person_required",
		"assert": map[string]any{"op": "required", "field": "answer"},
		"when":   req.When,
	}); err != nil {
		return fmt.Errorf("person_required.when: %w", err)
	}
	for _, mode := range req.Modes {
		switch strings.TrimSpace(mode) {
		case model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned:
		default:
			return fmt.Errorf("person_required.modes must be autonomous, hybrid, or human_governed")
		}
	}
	return nil
}

func validatePersonRequiredFields(req *model.PersonRequired, fields []model.AnswerField) error {
	if req == nil {
		return nil
	}
	allowed := map[string]bool{}
	for _, field := range fields {
		allowed[field.Name] = true
	}
	for _, name := range predicateFields(req.When) {
		name = strings.TrimPrefix(name, "proposal.")
		if !allowed[name] {
			return fmt.Errorf("person_required.when names unknown field %q", name)
		}
	}
	return nil
}

func predicateFields(raw map[string]any) []string {
	if raw == nil {
		return nil
	}
	var out []string
	for _, key := range []string{"field", "left", "right"} {
		if name, ok := raw[key].(string); ok && strings.TrimSpace(name) != "" {
			out = append(out, strings.TrimSpace(name))
		}
	}
	for _, key := range []string{"all", "any"} {
		switch items := raw[key].(type) {
		case []any:
			for _, item := range items {
				if child, ok := item.(map[string]any); ok {
					out = append(out, predicateFields(child)...)
				}
			}
		case []map[string]any:
			for _, child := range items {
				out = append(out, predicateFields(child)...)
			}
		}
	}
	if child, ok := raw["not"].(map[string]any); ok {
		out = append(out, predicateFields(child)...)
	}
	return out
}

func validateAnswerFields(fields []model.AnswerField) error {
	seen := map[string]bool{}
	for _, field := range fields {
		name := strings.TrimSpace(field.Name)
		if name == "" {
			return fmt.Errorf("answer_fields entries need a name")
		}
		if seen[name] {
			return fmt.Errorf("duplicate answer field %q", name)
		}
		seen[name] = true
		switch strings.ToLower(strings.TrimSpace(field.Type)) {
		case "", "string", "number", "boolean", "enum", "list", "array":
		default:
			return fmt.Errorf("answer field %s: unknown type %q", name, field.Type)
		}
		if strings.EqualFold(field.Type, "enum") && len(field.Enum) == 0 {
			return fmt.Errorf("answer field %s: enum type needs enum values", name)
		}
	}
	return nil
}

func ValidateRecord(d *Domain, record any) error {
	if d.Schema == nil {
		return nil
	}
	compiler := jsonschema.NewCompiler()
	raw, _ := json.Marshal(d.Schema)
	if err := compiler.AddResource("schema.json", strings.NewReader(string(raw))); err != nil {
		return err
	}
	schema, err := compiler.Compile("schema.json")
	if err != nil {
		return err
	}
	if err := schema.Validate(record); err != nil {
		return fmt.Errorf("record failed schema: %w", err)
	}
	return nil
}

func readManifest(dir string) (*Domain, error) {
	for _, name := range []string{"domain.yaml", "domain.yml", "domain.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var d Domain
		if strings.HasSuffix(name, ".json") {
			err = json.Unmarshal(raw, &d)
		} else {
			err = yaml.Unmarshal(raw, &d)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		return &d, nil
	}
	return nil, fmt.Errorf("domain.yaml or domain.json is required in %s", dir)
}

// readPolicies reads every rules and policies file in a pack. Values in a
// policies file win over the same value in a rules file, and offline rules from
// both apply. A file that exists but cannot be used is an error, because a
// dropped policy silently removes a limit.
func readPolicies(dir string) (map[string]any, error) {
	var merged map[string]any
	for _, name := range []string{"rules.yaml", "rules.json", "policies.yaml", "policies.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		var out map[string]any
		if strings.HasSuffix(name, ".json") {
			err = json.Unmarshal(raw, &out)
		} else {
			err = yaml.Unmarshal(raw, &out)
		}
		if err == nil {
			out = normalizeMap(out)
			err = validatePolicies(out)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if merged == nil {
			merged = map[string]any{}
		}
		for key, value := range out {
			if key == "offline_rules" {
				value = append(asList(merged[key]), asList(value)...)
			}
			merged[key] = value
		}
	}
	return merged, nil
}

// validatePolicies refuses a known policy whose value has the wrong type.
func validatePolicies(policies map[string]any) error {
	for _, key := range []string{"h_max", "spending_limit", "expert_time_limit"} {
		if value, ok := policies[key]; ok {
			if _, number := asFloat(value); !number {
				return fmt.Errorf("%s must be a number", key)
			}
		}
	}
	if value, ok := policies["high_risk_requires_two_people"]; ok {
		if _, flag := value.(bool); !flag {
			return fmt.Errorf("high_risk_requires_two_people must be true or false")
		}
	}
	if value, ok := policies["offline_rules"]; ok && value != nil {
		rules, list := value.([]any)
		if !list {
			return fmt.Errorf("offline_rules must be a list")
		}
		for _, rule := range rules {
			if _, object := rule.(map[string]any); !object {
				return fmt.Errorf("offline_rules entries must be objects")
			}
		}
	}
	return nil
}

func hashDir(dir string) (string, error) {
	h := sha256.New()
	err := filepath.Walk(dir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if slash == "extends.lock.json" {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		_, _ = h.Write([]byte(slash))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write([]byte(fmt.Sprintf("%d", len(raw))))
		_, _ = h.Write([]byte{0})
		_, _ = h.Write(raw)
		_, _ = h.Write([]byte{0})
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func applyPolicyLimits(d *Domain, policies map[string]any) {
	if d == nil || policies == nil {
		return
	}
	if offline, ok := policies["offline_rules"].([]any); ok {
		for _, item := range offline {
			if m, ok := item.(map[string]any); ok {
				d.OfflineRules = append(d.OfflineRules, m)
			}
		}
	}
	if h, ok := asFloat(policies["h_max"]); ok {
		d.HMax = h
	}
	if b, ok := asFloat(policies["spending_limit"]); ok {
		d.SpendingLimit = b
	}
	if t, ok := asFloat(policies["expert_time_limit"]); ok {
		d.ExpertTimeLimit = t
	}
	if v, ok := policies["high_risk_requires_two_people"].(bool); ok {
		d.HighRiskRequiresTwoPeople = v
	}
}

func validateWave5(d *Domain) error {
	if d == nil {
		return nil
	}
	switch strings.TrimSpace(d.DeferredPolicy.Fallback) {
	case "", model.DeferredFallbackDeny, model.DeferredFallbackEscalate, model.DeferredFallbackAutoArbitrate:
	default:
		return fmt.Errorf("deferred_policy.fallback must be deny, escalate, or auto_arbitrate")
	}
	if d.DeferredPolicy.TimeoutSeconds < 0 {
		return fmt.Errorf("deferred_policy.timeout_seconds must be zero or positive")
	}
	if d.PatternMonitor.MinSamples < 0 || d.PatternMonitor.LessonTTLSeconds < 0 {
		return fmt.Errorf("pattern_monitor limits must be zero or positive")
	}
	return validatePatternVocab(d)
}

func validatePatternVocab(d *Domain) error {
	if d == nil {
		return nil
	}
	seen := map[string]bool{}
	for _, key := range d.PatternVocab.SliceKeys {
		key = strings.TrimSpace(key)
		if key == "" {
			return fmt.Errorf("pattern_vocab.slice_keys cannot contain empty names")
		}
		if seen[key] {
			return fmt.Errorf("pattern_vocab.slice_keys repeats %s", key)
		}
		seen[key] = true
	}
	seen = map[string]bool{}
	for _, name := range d.PatternVocab.Mechanisms {
		name = strings.TrimSpace(name)
		if name == "" {
			return fmt.Errorf("pattern_vocab.mechanisms cannot contain empty names")
		}
		if seen[name] {
			return fmt.Errorf("pattern_vocab.mechanisms repeats %s", name)
		}
		seen[name] = true
	}
	for _, name := range d.PatternVocab.Tools {
		if !slices.Contains(forecast.ToolNames(), name) && !investigationTool(name) {
			return fmt.Errorf("pattern_vocab.tools: %q is not a forecasting or investigation tool", name)
		}
	}
	seenDetIDs := map[string]bool{}
	for _, det := range d.PatternVocab.Detectors {
		if err := validatePatternDetector(det); err != nil {
			return err
		}
		if id := strings.TrimSpace(det.ID); id != "" {
			if seenDetIDs[id] {
				return fmt.Errorf("pattern_vocab.detectors duplicate detector id %q", id)
			}
			seenDetIDs[id] = true
		}
	}
	for _, det := range d.PatternVocab.DetectorVersions {
		if err := validatePatternDetector(det); err != nil {
			return err
		}
	}
	return nil
}

const maxPatternDetectorIDLen = 55 // leaves room for "detector_" prefix within 64-char provider tool name limit

func isValidPatternDetectorID(id string) bool {
	if len(id) == 0 || len(id) > maxPatternDetectorIDLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlphaNum {
			return false
		}
		if !isAlphaNum && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func validatePatternDetector(det model.PatternDetector) error {
	if id := strings.TrimSpace(det.ID); id != "" && !isValidPatternDetectorID(id) {
		return fmt.Errorf("pattern_vocab.detectors id %q must start with a letter or digit, contain only letters, digits, '_' or '-', and be at most %d characters", det.ID, maxPatternDetectorIDLen)
	}
	kind := strings.TrimSpace(det.Kind)
	switch kind {
	case "":
		switch strings.TrimSpace(det.Rule) {
		case "", "mean_shift", "zero_run", "threshold_cross", "cluster_count", "residual_bias",
			"pelt_level", "pelt_slope", "pelt_seasonality", "pelt_variance", "pelt_intermittency":
			return nil
		default:
			return fmt.Errorf("pattern_vocab.detectors rule %s is not a generic detector", det.Rule)
		}
	case "sql":
		if strings.TrimSpace(det.Mechanism) == "" {
			return fmt.Errorf("pattern_vocab.detectors sql module requires mechanism")
		}
		if strings.TrimSpace(det.Code) == "" {
			return fmt.Errorf("pattern_vocab.detectors sql module requires code")
		}
		if err := source.ReadOnlySQL(det.Code); err != nil {
			return fmt.Errorf("pattern_vocab.detectors sql module must be read-only: %w", err)
		}
		return nil
	case "starlark":
		if strings.TrimSpace(det.Mechanism) == "" {
			return fmt.Errorf("pattern_vocab.detectors starlark module requires mechanism")
		}
		if strings.TrimSpace(det.Code) == "" {
			return fmt.Errorf("pattern_vocab.detectors starlark module requires code")
		}
		if strings.Contains(det.Code, "load(") {
			return fmt.Errorf("pattern_vocab.detectors starlark module must not call load()")
		}
		return nil
	default:
		return fmt.Errorf("pattern_vocab.detectors kind %q must be sql, starlark, or empty", det.Kind)
	}
}

func asFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	default:
		return 0, false
	}
}
