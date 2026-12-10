// Copyright (c) 2025 Reliant Labs

package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
)

// An integration tool call is an attended agent's only when the turn's
// recorded capability set says a person is attending; a call with no set is
// judged unattended, so a path that forgot to record one can only under-claim.
func TestMayBeUnattended(t *testing.T) {
	bg := context.Background()
	assert.True(t, mayBeUnattended(bg), "no capability set")
	assert.True(t, mayBeUnattended(WithCapabilities(bg, &Capabilities{Unattended: true})), "an unattended run")
	assert.False(t, mayBeUnattended(WithCapabilities(bg, &Capabilities{Permission: PermissionMutating})), "an attended turn")
}
