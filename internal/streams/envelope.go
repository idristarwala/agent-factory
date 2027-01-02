package streams

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/model"
)

// Every agent message is signed when it is published. The signature covers the
// tenant, the stream and the stored bytes, so a message that was written past the
// bus, changed, or copied to another stream or tenant does not verify. Readers get
// such a message as unverified.
const (
	signatureOpen  = `,"signature":"`
	signatureClose = `"}`
)

// Stamp fills in the provenance of a message. The caller says what kind of author
// wrote it and what that author had read. Nobody can lower the taint afterwards,
// and a caller that says nothing about it gets untrusted.
func Stamp(tenant string, msg *AgentMessage) error {
	p := model.Provenance{AuthorKind: model.AuthorAgent, TaintLevel: model.TaintUntrusted}
	if msg.Provenance != nil {
		p = *msg.Provenance
	}
	if p.TenantID != "" && p.TenantID != tenant {
		return fmt.Errorf("the message belongs to another tenant")
	}
	p.TenantID, p.AuthorAgentID, p.AuthorRole = tenant, msg.AuthorID, msg.AuthorRole
	p.EvidenceRefs, p.CreatedAt = msg.EvidenceRefs, msg.CreatedAt
	p.TaintLevel = model.MaxTaint(p.TaintLevel)
	// A person may well quote an attack, and may give orders.
	if p.AuthorKind != model.AuthorPerson && suspicious(*msg) {
		p.TaintLevel = model.TaintSuspected
	}
	msg.Provenance = &p
	return nil
}

func suspicious(msg AgentMessage) bool {
	text := msg.Body
	if len(msg.Payload) > 0 {
		// Without HTML escaping, because the patterns look for angle brackets.
		var payload bytes.Buffer
		enc := json.NewEncoder(&payload)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(msg.Payload)
		text += "\n" + payload.String()
	}
	return len(checks.ScanInjection(text)) > 0
}

func (b *Bus) signature(streamID string, body []byte) (string, error) {
	key, err := b.Local.Store.StreamSigningKey()
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = fmt.Fprintf(mac, "%q %q ", b.Local.Store.CurrentTenant(), streamID)
	_, _ = mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// seal stamps, encodes and signs a message.
func (b *Bus) seal(streamID string, msg *AgentMessage) ([]byte, error) {
	msg.Envelope = envelopeVersion
	if err := Stamp(b.Local.Store.CurrentTenant(), msg); err != nil {
		return nil, err
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	sum, err := b.signature(streamID, body)
	if err != nil {
		return nil, err
	}
	return append(body[:len(body)-1], signatureOpen+sum+signatureClose...), nil
}

// verified reports whether the bus wrote these bytes to this stream.
func (b *Bus) verified(streamID string, raw []byte) bool {
	at := len(raw) - len(signatureOpen) - 2*sha256.Size - len(signatureClose)
	if at <= 0 || string(raw[at:at+len(signatureOpen)]) != signatureOpen || string(raw[len(raw)-len(signatureClose):]) != signatureClose {
		return false
	}
	want, err := b.signature(streamID, append(bytes.Clone(raw[:at]), '}'))
	if err != nil {
		slog.Warn("message signature not checked", "stream", streamID, "err", err)
		return false
	}
	return hmac.Equal([]byte(want), raw[at+len(signatureOpen):len(raw)-len(signatureClose)])
}

// open reads an agent message and checks who wrote it. A message that names
// another tenant is not readable at all.
func (b *Bus) open(item model.StreamMessage) (AgentMessage, bool) {
	msg, ok := decodeAgentMessage(item)
	if !ok || msg.Envelope == 0 {
		return msg, ok
	}
	tenant := b.Local.Store.CurrentTenant()
	if msg.Provenance != nil && msg.Provenance.TenantID != tenant {
		slog.Warn("message of another tenant skipped", "stream", item.StreamID, "seq", item.Seq)
		return AgentMessage{}, false
	}
	if b.verified(item.StreamID, []byte(item.Body)) {
		return msg, true
	}
	msg.Provenance = unverified(tenant, msg.AuthorID, msg.AuthorRole)
	if cp := msg.Checkpoint; cp != nil {
		for _, section := range cp.sections() {
			for i := range *section.entries {
				entry := &(*section.entries)[i]
				entry.Provenance = unverified(tenant, entry.AuthorID, entry.AuthorRole)
			}
		}
	}
	return msg, true
}

func unverified(tenant, author, role string) *model.Provenance {
	return &model.Provenance{AuthorAgentID: author, AuthorRole: role, AuthorKind: model.AuthorUnverified, TenantID: tenant, TaintLevel: model.TaintUntrusted}
}

// RefuseForged refuses bytes from outside that agents would read as a message of
// an agent or as a decision.
func RefuseForged(body []byte) error {
	messages := []json.RawMessage{body}
	var batch []json.RawMessage
	if json.Unmarshal(body, &batch) == nil {
		messages = batch
	}
	for _, raw := range messages {
		if _, ok := decodeAgentMessage(model.StreamMessage{Body: string(raw)}); ok {
			return fmt.Errorf("this message has the form of an agent message or a decision, which only the factory writes; post to the case board instead")
		}
	}
	return nil
}
