// Copyright (c) 2025 Reliant Labs
//go:build windows

package diskwatch

import (
	"os"
	"os/exec"
	"syscall"
)

func prepareReaperCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// inheritFiles gives cmd each file's handle, which its opener made inheritable
// (ExtraFiles is not supported here). After prepareReaperCmd.
func inheritFiles(cmd *exec.Cmd, files []*os.File) {
	for _, f := range files {
		cmd.SysProcAttr.AdditionalInheritedHandles = append(cmd.SysProcAttr.AdditionalInheritedHandles, syscall.Handle(f.Fd()))
	}
}
