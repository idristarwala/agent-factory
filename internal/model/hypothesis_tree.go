package model

// Where one idea of an investigation stands. An idea starts as proposed, is
// tested by the engine, and ends as falsified or confirmed. One that is neither
// stays tested.
const (
	HypothesisNodeProposed  = "proposed"
	HypothesisNodeTested    = "tested"
	HypothesisNodeFalsified = "falsified"
	HypothesisNodeConfirmed = "confirmed"

	RulingPromote = "promote"
	RulingReject  = "reject"
	RulingHold    = "hold"
)

// HypothesisNode is one idea in the tree that the agents of an investigation share.
type HypothesisNode struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	// ParentIDs are the broader ideas this one came from. ChildIDs are the
	// narrower ones that came from it, and the findings a joined idea explains.
	ParentIDs []string       `json:"parent_ids,omitempty"`
	ChildIDs  []string       `json:"child_ids,omitempty"`
	Statement string         `json:"statement"`
	Mechanism string         `json:"mechanism,omitempty"`
	Measure   string         `json:"measure,omitempty"`
	Slice     map[string]any `json:"slice,omitempty"`
	// Basis tells apart two ideas that measure the same slice in another way.
	Basis      string   `json:"basis,omitempty"`
	LevelShift bool     `json:"level_shift,omitempty"`
	Joined     bool     `json:"joined,omitempty"`
	Proposer   string   `json:"proposer"`
	Round      int      `json:"round"`
	Partitions []string `json:"partitions,omitempty"`
	Tables     []string `json:"tables,omitempty"`
	State      string   `json:"state"`
	// Ruling is what the arbiter decided: promote, reject, or hold.
	Ruling  string  `json:"ruling,omitempty"`
	PValue  float64 `json:"p_value,omitempty"`
	Effect  float64 `json:"effect_size,omitempty"`
	Support int     `json:"support,omitempty"`
	// RejectedIn lists the parts of the data on which the engine's own checks
	// rejected the idea.
	RejectedIn []string             `json:"rejected_in,omitempty"`
	Lineage    []HypothesisStep     `json:"lineage"`
	Evidence   []HypothesisEvidence `json:"evidence,omitempty"`
	Repeats    []HypothesisRepeat   `json:"repeats,omitempty"`
}

// HypothesisStep is one change of state.
type HypothesisStep struct {
	State  string `json:"state"`
	Round  int    `json:"round"`
	Actor  string `json:"actor"`
	Model  string `json:"model,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// HypothesisEvidence is something said or measured for or against an idea.
type HypothesisEvidence struct {
	// Kind is "challenge", "check", "falsification", or "ruling".
	Kind   string `json:"kind"`
	Round  int    `json:"round"`
	Actor  string `json:"actor"`
	Model  string `json:"model,omitempty"`
	Reason string `json:"reason,omitempty"`
	Query  string `json:"query,omitempty"`
	Result string `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

// HypothesisRepeat is a later proposal of an idea that was already in the tree. It
// was not investigated again.
type HypothesisRepeat struct {
	Round     int    `json:"round"`
	Partition string `json:"partition,omitempty"`
}
