// Copyright (c) 2026 Reliant Labs

package daemon

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// The limits an org or a run puts on a client keep the refusal and its reason.
func TestRefused_KeepsItsReasonUnderEveryWrapper(t *testing.T) {
	t.Parallel()
	why := errors.New("not this project's")

	for name, c := range map[string]Client{
		"alone":            Refused(why),
		"file scope":       WithFileScope(Refused(why), &daemonpolicy.FileScope{}),
		"credentials none": ForceCredentialsNone(WithFileScope(Refused(why), &daemonpolicy.FileScope{})),
	} {
		assert.ErrorIs(t, RefusalOf(c), why, name)
		_, err := c.WriteBinaryFile(t.Context(), "/tmp/x", nil)
		assert.ErrorIs(t, err, why, name)
		_, err = c.RunCommand(t.Context(), &RunCommandRequest{Command: "true"})
		assert.ErrorIs(t, err, why, name)
	}
	assert.NoError(t, RefusalOf(nil))
	assert.NoError(t, RefusalOf(ForceCredentialsNone(NewLocalClient())))
}
