package engine

import "github.com/idristarwala/agent-factory/internal/model"

func normalizeCodeMode(cfg model.CodeModeConfig) model.CodeModeConfig {
	if cfg.TimeoutMS < 0 {
		cfg.TimeoutMS = 0
	}
	if cfg.CPUSeconds < 0 {
		cfg.CPUSeconds = 0
	}
	if cfg.MemoryMB < 0 {
		cfg.MemoryMB = 0
	}
	return cfg
}
