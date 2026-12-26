// Copyright (c) 2025 Reliant Labs
//go:build linux

package credsandbox_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/credsandbox"
	"github.com/reliant-labs/reliant/internal/mergequeue/candidate"
)

// A command refused because the probe ran out of time stays refused: it does
// not run once the probe succeeds after all. Through a real caller of Wrap.
func TestProbe_ACommandRefusedAfterTheLimitNeverRuns(t *testing.T) {
	succeed := credsandbox.LateProbe(t, 20*time.Millisecond)
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	runner := candidate.SandboxRunner{}

	out, err := runner.Run(context.Background(), dir, "echo x > ran")
	var refused *candidate.CommandError
	require.True(t, errors.As(err, &refused), "%v", err)
	assert.Equal(t, credsandbox.RefusedExitCode, refused.ExitCode)
	assert.Contains(t, out, "has not finished")

	succeed()
	_, err = os.Stat(ran)
	assert.True(t, os.IsNotExist(err), "the refused command ran once the probe had succeeded: %v", err)

	// The same command, sent again, does run: the check above can fail.
	out, err = runner.Run(context.Background(), dir, "echo x > ran")
	require.NoError(t, err, "%s", out)
	assert.FileExists(t, ran)
}
