package model

// StreamConsumerOffset tracks the durable committed position of one agent
// consumer on one Durable Stream within a tenant.
type StreamConsumerOffset struct {
	ID         string `json:"id"`
	TenantID   string `json:"tenant_id,omitempty"`
	StreamID   string `json:"stream_id"`
	ConsumerID string `json:"consumer_id"`
	Seq        int64  `json:"seq"`
	Offset     string `json:"offset"`
	Active     bool   `json:"active"`
	UpdatedAt  string `json:"updated_at"`
}
