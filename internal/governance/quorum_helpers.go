package governance

import (
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/model"
)

func quorumSignature(secret, subject, actorID, sessionID, at string) string {
	return auth.HashToken(secret + "|" + subject + "|" + actorID + "|" + sessionID + "|" + at)
}

func encodePayload(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func overrideAuthority(person model.Person) bool {
	return contains(person.Authorities, "owner") || contains(person.Authorities, "policy")
}
