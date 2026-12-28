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
