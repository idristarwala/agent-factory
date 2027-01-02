package evidence

import "internal/model"

func lookup() (string, error) { return "", nil }

func absentLookup() model.EvidenceStatus { return model.EvidenceAbsent }

func badSwitch(s model.EvidenceStatus) string {
	switch s { // want `no case for EvidenceFailed`
	case model.EvidencePresent:
		return "yes"
	case model.EvidenceAbsent, model.EvidenceUnknown: // want `this case treats absent evidence like unknown`
		return "no"
	}
	return ""
}

func badCase(s model.EvidenceStatus) model.EvidenceStatus {
	switch s {
	case model.EvidencePresent, model.EvidenceAbsent:
		return s
	case model.EvidenceUnknown, model.EvidenceFailed:
		return model.EvidenceAbsent // want `unknown or failed here, so the result must not be absent`
	}
	return s
}

func badCondition(s model.EvidenceStatus) bool {
	return s == model.EvidenceAbsent || s == model.EvidenceFailed // want `treats absent evidence like unknown or failed`
}

func badIf(s model.EvidenceStatus) model.EvidenceStatus {
	if s == model.EvidenceUnknown {
		return model.EvidenceAbsent // want `unknown or failed here`
	}
	return s
}

func badError() model.EvidenceStatus {
	if _, err := lookup(); err != nil {
		return absentLookup() // want `the lookup returned an error here`
	}
	return model.EvidencePresent
}

func good(s model.EvidenceStatus) model.EvidenceStatus {
	if s == model.EvidenceAbsent || s == model.EvidenceUnknown || s == model.EvidenceFailed {
		return s // no value, whatever the reason
	}
	switch s {
	case model.EvidencePresent:
	case model.EvidenceAbsent:
		return model.EvidenceAbsent
	case model.EvidenceUnknown, model.EvidenceFailed:
		return model.EvidenceUnknown
	}
	if value, err := lookup(); err != nil {
		return model.EvidenceFailed
	} else if value == "" {
		return model.EvidenceAbsent
	}
	return model.EvidencePresent
}
