// Copyright (c) 2026 Reliant Labs
//go:build !windows

package shell

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A command that opens its own output by name (`> /dev/stdout`, `tee
// /dev/stderr`) keeps everything it wrote before, whether or not the daemon
// updates itself.
func TestOutputReopenedByNameKeepsWhatCameBefore(t *testing.T) {
	const script = `echo one; echo e1 >&2; sleep 0.4; echo two > /dev/stdout; echo e2 > /dev/stderr; echo three; echo e3 >&2`
	for name, updatesItself := range map[string]bool{"any daemon": false, "auto-updating daemon": true} {
		t.Run(name, func(t *testing.T) {
			m := newTestBGManager()
			j := NewBackgroundJournal(filepath.Join(t.TempDir(), "journal"))
			_, err := j.Install(m, time.Now())
			require.NoError(t, err)
			if updatesItself {
				m.EnableHandOver()
			}
			p, err := m.StartProcess(context.Background(), StartProcessOptions{Command: script, WorkingDir: t.TempDir()})
			require.NoError(t, err)
			select {
			case <-p.done:
				m.flushProcessOutput(p) // so nothing writes the journal while it is removed
			case <-time.After(20 * time.Second):
				t.Fatal("the command did not finish")
			}
			stdout, stderr, err := m.GetOutput(p.ID)
			require.NoError(t, err)
			assert.Equal(t, "one\ntwo\nthree\n", stdout)
			assert.Equal(t, "e1\ne2\ne3\n", stderr)
		})
	}
}
