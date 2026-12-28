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
  fields?: FieldProposal[];
  check_results?: CheckResult[];
};

export type CaseContext = {
  id?: string;
  domain_id?: string;
  kind?: string;
  members?: string[];
  condition?: string;
  input?: Record<string, unknown>;
};

export type ExplainView = {
  proposal?: Proposal;
  evidence?: EvidenceFact[];
  checks?: CheckResult[];
  case?: CaseContext;
  decision?: Row | null;
  lessons?: Row[];
  missing?: string[];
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

export type ActivationPreview = {
  lesson_id?: string;
  changed_settled_decisions?: string[];
  harm?: number;
  noise_harm?: number;
  delta?: number;
  h_max?: number;
  source?: string;
};

export type DomainView = {
  id?: string;
  execution_mode?: string;
  team_mode?: string;
  requested_team_mode?: string;
  baseline_gate?: BaselineGate | null;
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

export type BaselineGate = {
  status?: string;
  single_accuracy?: number;
  specialist_accuracy?: number;
  accuracy_delta?: number;
  single_cost?: number;
  specialist_cost?: number;
  single_latency_ms?: number;
  specialist_latency_ms?: number;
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
  runs?: Array<{ id?: string; role?: string; status?: string; answer?: unknown }>;
};
