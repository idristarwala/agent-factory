// Package model is a small stand-in for the real package.
package model

type EvidenceStatus string

const (
	EvidencePresent EvidenceStatus = "present"
	EvidenceAbsent  EvidenceStatus = "absent"
	EvidenceUnknown EvidenceStatus = "unknown"
	EvidenceFailed  EvidenceStatus = "failed"
)

type ActionState string

const (
	ActionSent      ActionState = "sent"
	ActionConfirmed ActionState = "confirmed"
)

type Action struct{ State ActionState }

type Domain struct{ ID, CurrentConfigurationID string }

type Configuration struct {
	ID              string
	Instructions    string
	ActiveLessonIDs []string
}

type Snapshot struct {
	ID          string
	EvidenceIDs []string
	Frozen      bool
}

type Proposal struct{ ID, CaseID, SnapshotID, ConfigurationID string }
