//go:build linux

package codemode

import (
	"os/exec"
	"syscall"
)

func applyProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func applyChildLimits(cpuSeconds, memoryMB int) {
	if cpuSeconds <= 0 {
		cpuSeconds = 1
	}
	if memoryMB <= 0 {
		memoryMB = 2048
	}
	_ = syscall.Setrlimit(syscall.RLIMIT_CPU, &syscall.Rlimit{Cur: uint64(cpuSeconds), Max: uint64(cpuSeconds)})
	bytes := uint64(memoryMB) * 1024 * 1024
	_ = syscall.Setrlimit(syscall.RLIMIT_AS, &syscall.Rlimit{Cur: bytes, Max: bytes})
	_ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &syscall.Rlimit{Cur: 32, Max: 32})
}
