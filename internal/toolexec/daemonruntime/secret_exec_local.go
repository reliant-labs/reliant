// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"context"
	"os"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// DescribeLocalSecretExec applies the daemon's strict executable-input grammar
// to a standalone CLI approval, without requiring a running daemon.
func DescribeLocalSecretExec(ctx context.Context, argv []string, dir string) (secretexec.PrepareResponse, error) {
	return describeSecretExec(ctx, argv, dir)
}

// SnapshotLocalSecretExec captures the approved bytes for a standalone CLI run.
// The caller owns the returned files and must close them. Pass both the files
// and the mount descriptions to credsandbox.WrapSecret before starting a child.
func SnapshotLocalSecretExec(argv []string, dir, digest string) ([]string, []*os.File, []credsandbox.Snapshot, error) {
	return snapshotApprovedInputs(argv, dir, digest)
}
