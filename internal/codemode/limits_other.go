//go:build !linux

package codemode

import "os/exec"

func applyProcAttr(cmd *exec.Cmd) {}

func applyChildLimits(cpuSeconds, memoryMB int) {}
