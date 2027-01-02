package versions

import "internal/model"

func load() model.Configuration { return model.Configuration{} }

func bad(snap model.Snapshot, prop model.Proposal) model.Proposal {
	cfg := load()
	cfg.ActiveLessonIDs = nil      // want `changes ActiveLessonIDs of a Configuration that already exists`
	snap.EvidenceIDs = nil         // want `changes EvidenceIDs of a Snapshot that already exists`
	prop.ConfigurationID = "other" // want `changes ConfigurationID of a Proposal that already exists`
	return model.Proposal{         // want `must name the configuration that made it`
		ID: "p", CaseID: "c",
	}
}

func good(snap model.Snapshot) model.Proposal {
	cfg := model.Configuration{ID: "new"}
	cfg.ActiveLessonIDs = []string{"l"}
	prompt := load()
	prompt.Instructions = "only for this call"
	snap.Frozen = true
	return model.Proposal{ID: "p", CaseID: "c", SnapshotID: snap.ID, ConfigurationID: cfg.ID}
}
