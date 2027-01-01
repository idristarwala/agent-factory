package runtime

import (
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func decodeArtifact(raw map[string]any) (model.ToolArtifact, error) {
	return store.Decode[model.ToolArtifact](raw)
}
