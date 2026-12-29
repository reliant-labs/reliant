// Copyright (c) 2026 Reliant Labs

package credsandboxtest

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/credsandbox"
)

// outcome records how a test it stands in for would end.
type outcome struct {
	testing.TB
	skipped, failed string
}

func (o *outcome) Helper()                   {}
func (o *outcome) Skipf(f string, a ...any)  { o.skipped = fmt.Sprintf(f, a...) }
func (o *outcome) Fatalf(f string, a ...any) { o.failed = fmt.Sprintf(f, a...) }

func TestRefusalSkipsUnlessTheRunRequiresTheSandbox(t *testing.T) {
	refusal := errors.New("making mounts private: permission denied")
	for name, c := range map[string]struct {
		required      string
		refusal       error
		skips, breaks bool
	}{
		"allowed":               {"", nil, false, false},
		"allowed and required":  {"1", nil, false, false},
		"refused":               {"", refusal, true, false},
		"refused, 0 set":        {"0", refusal, true, false},
		"refused, but required": {"1", refusal, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(credsandbox.RequiredEnv, c.required)
			o := &outcome{TB: t}
			check(o, c.refusal)
			require.Equal(t, c.skips, o.skipped != "", o.skipped)
			require.Equal(t, c.breaks, o.failed != "", o.failed)
			if c.refusal != nil {
				require.Contains(t, o.skipped+o.failed, c.refusal.Error())
			}
		})
	}
}
