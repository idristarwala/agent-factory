package model

// StreamConsumerOffset is how far one agent has acted on one Durable Stream.
type StreamConsumerOffset struct {
	ID         string `json:"id"`
	TenantID   string `json:"tenant_id,omitempty"`
	StreamID   string `json:"stream_id"`
	ConsumerID string `json:"consumer_id"`
	Seq        int64  `json:"seq"`
	Offset     string `json:"offset"`
	// Active consumers hold back retention. One whose case has ended does not.
	Active    bool   `json:"active"`
	UpdatedAt string `json:"updated_at"`
}

// StreamCheckpointHead points to the newest checkpoint on a stream, so a reader
// finds it without scanning.
type StreamCheckpointHead struct {
	StreamID string `json:"stream_id"`
	// Seq is the checkpoint's own message. ThroughSeq is the last message it covers.
	// Messages between the two were written while it was being built.
	Seq        int64  `json:"seq"`
	ThroughSeq int64  `json:"through_seq"`
	Offset     string `json:"offset"`
	UpdatedAt  string `json:"updated_at"`
}

// StreamArchivePage holds older checkpoint entries. Retention never deletes it.
type StreamArchivePage struct {
	StreamID string `json:"stream_id"`
	Page     int    `json:"page"`
	Entries  []any  `json:"entries"`
}
