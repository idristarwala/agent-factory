package allow

import "internal/model"

func allowed(snap model.Snapshot) {
	//invariant:allow versionwrites -- fixture
	snap.EvidenceIDs = nil
	snap.ID = "" //invariant:allow versionwrites -- fixture
}

func anotherRule(snap model.Snapshot) {
	//invariant:allow strictwrites -- this names a different rule
	snap.EvidenceIDs = nil // want `changes EvidenceIDs`
}
