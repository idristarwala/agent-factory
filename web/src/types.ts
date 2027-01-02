import type { RuleRef } from "./rules";

export type Row = Record<string, unknown>;

export type Principal = {
  id: string;
  name: string;
  role: string;
  authorities: string[];
};

export type EvidenceFact = {
  id?: string;
  name?: string;
  status?: string;
  value?: unknown;
  source?: string;
};

export type CheckResult = {
  id?: string;
  check_name?: string;
  finding?: string;
  detail?: string;
};

export type FieldProposal = {
  name?: string;
  value?: unknown;
  reason?: string;
  cited_evidence?: string[];
};

export type FieldDecision = {
  field: string;
  verdict: "accepted" | "corrected" | "rejected" | "accept" | "correct" | "reject";
  corrected_value?: unknown;
  rationale?: string;
};

export type Proposal = {
  id?: string;
  case_id?: string;
  answer?: unknown;
  answer_kind?: string;
  reasons?: string[];
  doubt?: number;
  lesson_ids?: string[];
  rules?: RuleRef[];
  fields?: FieldProposal[];
  check_results?: CheckResult[];
  pin_conflicts?: PinConflict[];
  held_for_pin?: boolean;
  proposal_set_id?: string;
  cited_case_ids?: string[];
  web_sources?: WebSource[];
  web_suggestions?: string[];
  memory_citations?: Array<{
    case_id?: string;
    decision_summary?: string;
    similarity?: number;
    verdict?: string;
  }>;
};

export type WebSource = { id: string; url: string; title?: string; passages?: string[] };

export type EvalRunView = {
  id?: string;
  domain_id?: string;
  mode?: string;
  created_at?: string;
  scorecard?: Record<string, unknown>;
};

export type TriggerView = {
  id?: string;
  domain_id?: string;
  kind?: string;
  enabled?: boolean;
  has_secret?: boolean;
  next_run_at?: string;
};

export type TriggerRunView = {
  id?: string;
  trigger_id?: string;
  case_id?: string;
  status?: string;
  idempotency_key?: string;
};

export type CaseContext = {
  id?: string;
  domain_id?: string;
  kind?: string;
  members?: string[];
  condition?: string;
  input?: Record<string, unknown>;
};

export type PinView = {
  id?: string;
  domain_id?: string;
  subject_id?: string;
  field?: string;
  value?: unknown;
  reason?: string;
  actor_id?: string;
  created_at?: string;
  active?: boolean;
};

export type PinConflict = {
  pin_id?: string;
  subject_id?: string;
  field?: string;
  pinned?: unknown;
  proposed?: unknown;
};

export type ImageEvidence = {
  id?: string;
  case_id?: string;
  name?: string;
  url?: string;
  mime?: string;
  alt?: string;
  caption?: string;
  source?: string;
};

export type LineageEdge = {
  id?: string;
  parent_case_id?: string;
  child_case_id?: string;
  from_domain_id?: string;
  to_domain_id?: string;
  link_id?: string;
  hop_depth?: number;
  shadow?: boolean;
};

export type LineageView = {
  case_id?: string;
  root_case_id?: string;
  parent_case_id?: string;
  hop_depth?: number;
  nodes?: Array<{ id?: string; domain_id?: string; condition?: string }>;
  edges?: LineageEdge[];
};

export type InstalledAddon = {
  id?: string;
  name?: string;
  version?: string;
  description?: string;
  checksum?: string;
  reviewed?: boolean;
  package?: {
    checks?: Array<Record<string, unknown>>;
    tools?: Array<Record<string, unknown>>;
  };
};

export type AddonPin = {
  id?: string;
  domain_id?: string;
  addon_name?: string;
  version?: string;
};

export type ExplainView = {
  proposal?: Proposal;
  evidence?: EvidenceFact[];
  checks?: CheckResult[];
  case?: CaseContext;
  decision?: Row | null;
  lessons?: Row[];
  missing?: string[];
  pins?: PinView[];
  pin_conflicts?: PinConflict[];
  proposal_set_id?: string;
  images?: ImageEvidence[];
  lineage?: LineageView;
};

export type ReviewGroup = {
  key?: string;
  domain_id?: string;
  kind?: string;
  answer?: unknown;
  proposal_ids?: string[];
  count?: number;
};

export type BulkPreviewItem = {
  proposal_id?: string;
  case_id?: string;
  domain_id?: string;
  expected_version?: string;
  answer?: unknown;
  members?: string[];
  kind?: string;
  reasons?: string[];
  pin_conflicts?: PinConflict[];
};

export type BulkPreview = {
  id?: string;
  content_hash?: string;
  items?: BulkPreviewItem[];
};

export type ProposalSetView = {
  id?: string;
  domain_id?: string;
  title?: string;
  state?: string;
  proposal_ids?: string[];
  case_ids?: string[];
  hold_reason?: string;
  version?: number;
  comment?: string;
};

export type LessonView = {
  id?: string;
  statement?: string;
  state?: string;
  display_state?: string;
  kind?: string;
  scope?: Record<string, unknown>;
  evidence?: Record<string, unknown>;
  domain_id?: string;
  runtime_active?: boolean;
};

export type LessonExplain = {
  lesson?: LessonView;
  statement?: string;
  scope?: Record<string, unknown>;
  state?: string;
  assessment?: Record<string, unknown>;
  activation_preview?: Record<string, unknown> | null;
  runtime_active?: boolean;
};

export type ChangedDecision = {
  case_id?: string;
  before?: unknown;
  after?: unknown;
  ground_truth?: unknown;
  outcome?: string;
};

export type ActivationPreview = {
  lesson_id?: string;
  changed_settled_decisions?: string[];
  changed_decisions?: ChangedDecision[];
  harm?: number;
  noise_harm?: number;
  delta?: number;
  h_max?: number;
  source?: string;
};

export type DomainView = {
  id?: string;
  goal?: string;
  allowed_answers?: string[];
  current_configuration_id?: string;
  execution_mode?: string;
  team_mode?: string;
  requested_team_mode?: string;
  baseline_gate?: BaselineGate | null;
  specialists?: AgentView[];
  specialist_policy?: { require_baseline_gate?: boolean; max_rounds?: number };
  adversarial_verifier?: { enabled?: boolean };
  extends?: string[];
  provenance?: {
    chain?: Array<{
      ref?: string;
      dir?: string;
      id?: string;
      version?: string;
      hash?: string;
      commit?: string;
      digest?: string;
      depth?: number;
      remote?: boolean;
    }>;
    skill_sections?: Array<{
      source?: string;
      ref?: string;
      mode?: string;
      role?: string;
      hash?: string;
    }>;
  };
};

export type ShadowRecord = {
  id?: string;
  case_id?: string;
  kind?: string;
  payload?: Record<string, unknown>;
  proposed_answer?: unknown;
  observed_outcome?: unknown;
  field_diffs?: Array<{ field?: string; proposed?: unknown; observed?: unknown; match?: boolean }>;
  agreement?: boolean;
  compared?: boolean;
};

export type ShadowSummary = {
  compared?: number;
  agreement_rate?: number;
  pass?: boolean;
  fail?: boolean;
};

export type AgentView = {
  id?: string;
  role?: string;
  prompt?: string;
  tools?: string[];
  reports?: string;
  created_by?: string;
};

export type SwarmScoreView = {
  correct?: number;
  total?: number;
  fields?: number;
  fields_correct?: number;
  numbers?: number;
  closeness?: number;
  tokens?: number;
  cost_usd?: number;
};

/** A past answer that the evidence contradicts, and what became of it. */
export type AnswerCheckView = {
  case_id?: string;
  input?: Row;
  recorded?: unknown;
  suggested?: unknown;
  /** "corrected" by agents, "waiting" for a person, "unsettled" when the checks disagreed, "suspected" for a test case that agents may not correct, or "settled" by a person. */
  status?: string;
  /** A test case: its answer counts as given until a person settles it. */
  held_out?: boolean;
  reason?: string;
  answer?: unknown;
};

/** What a goal has spent, in dollars. The limit is 0 when there is none. */
export type SpendingView = {
  domain_id?: string;
  spending_limit?: number;
  unlimited_spending?: boolean;
  spent_usd?: number;
};

export type SwarmBuildView = {
  id?: string;
  /** "build" for a new goal, "improve" for a change to one that is already running. */
  kind?: string;
  domain_id?: string;
  goal?: string;
  status?: string;
  step?: string;
  reason?: string;
  questions?: string[];
  assumptions?: string[];
  rounds?: { round?: number; change?: string; error?: string; practice?: SwarmScoreView }[];
  held_out_cases?: number;
  /** Cases whose right answer is what really happened, and where that was read. */
  outcome_cases?: number;
  outcome_sources?: { source?: string }[];
  agents?: AgentView[];
  team_kept?: boolean;
  team_required?: boolean;
  /** Whether the final test was good enough. Missing when nothing was tested. */
  goal_met?: boolean;
  spending_limit?: number;
  unlimited_spending?: boolean;
  max_tokens?: number;
  total_tokens?: number;
  cost_usd?: number;
  answer_checks?: AnswerCheckView[];
  single?: SwarmScoreView;
  team?: SwarmScoreView;
  baseline?: SwarmScoreView;
  design_rate?: number;
  baseline_rate?: number;
  skill?: number;
  min_skill?: number;
  created_at?: string;
  finished_at?: string;
};

export type BaselineGate = {
  status?: string;
  case_count?: number;
  evaluated_at?: string;
  single_accuracy?: number;
  specialist_accuracy?: number;
  accuracy_delta?: number;
  single_cost?: number;
  specialist_cost?: number;
  single_latency_ms?: number;
  specialist_latency_ms?: number;
};

export type ActorView = {
  id?: string;
  name?: string;
  authorities?: string[];
  domain_ids?: string[];
  skills?: string[];
  email?: string;
};

export type TokenView = {
  id?: string;
  actor_id?: string;
  name?: string;
  scopes?: string[];
  expires_at?: string;
  revoked_at?: string;
  created_at?: string;
  token?: string;
};

export type SessionView = {
  id?: string;
  actor_id?: string;
  expires_at?: string;
  created_at?: string;
};

export type StandingPermissionView = {
  id?: string;
  domain_id?: string;
  grantor_id?: string;
  case_kind?: string;
  action?: string;
  max_amount?: number;
  ends_at?: string;
  error_limit?: number;
  active?: boolean;
  withdrawn?: boolean;
  uses?: number;
  errors?: number;
};

export type ForceOverrideView = {
  id?: string;
  kind?: string;
  subject_id?: string;
  domain_id?: string;
  actor_id?: string;
  reason?: string;
  status?: string;
};

export type CheckDraftView = {
  id?: string;
  domain_id?: string;
  gap_id?: string;
  check?: Record<string, unknown>;
  state?: string;
  provenance?: string;
};

export type MemoryView = {
  id?: string;
  domain_id?: string;
  path?: string;
  kind?: string;
  body?: string;
  trust_tier?: string;
  quarantined?: boolean;
  archived?: boolean;
};

export type SpecialistTrace = {
  id?: string;
  case_id?: string;
  spawned?: number;
  total_tokens?: number;
  total_cost?: number;
  wall_time_ms?: number;
  budget_exhausted?: boolean;
  exhausted_reason?: string;
  synthesized_answer?: unknown;
  created_at?: string;
  runs?: Array<{ id?: string; role?: string; status?: string; answer?: unknown; finding?: string; detail?: string }>;
};
