// Copyright (c) 2026 Reliant Labs
//go:build !linux

package daemonruntime

import (
	"errors"
	"os"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/daemon"
)

func snapshotSecretExec(req daemon.RunCommandRequest) ([]string, []*os.File, []credsandbox.Snapshot, error) {
	return snapshotApprovedInputs(req.Argv, req.WorkingDir, req.SecretEnv.ScriptSHA256)
}

func snapshotApprovedInputs([]string, string, string) ([]string, []*os.File, []credsandbox.Snapshot, error) {
	return nil, nil, nil, errors.New("secret exec requires Linux sealed files and PID namespace containment")
}

func closeSecretSnapshots(files []*os.File) {
	for _, f := range files {
		_ = f.Close()
	}
}
