// Copyright (c) 2025 Reliant Labs
package connection

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestConnectionToProtoCarriesHostsAndMode(t *testing.T) {
	t.Parallel()
	pinned := connectionToProto(&core.Connection{ID: "c1", AllowedHosts: []string{"api.example.com"}, AccessMode: core.ConnectionAccessGrants})
	assert.Equal(t, []string{"api.example.com"}, pinned.AllowedHosts)
	assert.Equal(t, reliantv1.ConnectionAccessMode_CONNECTION_ACCESS_MODE_GRANTS, pinned.AccessMode)

	// A row from before the columns, or one that names no mode, is owner-mode.
	for _, mode := range []string{"", core.ConnectionAccessOwner} {
		legacy := connectionToProto(&core.Connection{ID: "c2", AccessMode: mode})
		assert.Empty(t, legacy.AllowedHosts)
		assert.Equal(t, reliantv1.ConnectionAccessMode_CONNECTION_ACCESS_MODE_OWNER, legacy.AccessMode)
	}
}

func TestConnectionEventToProtoCarriesAuditFields(t *testing.T) {
	t.Parallel()
	ev := connectionEventToProto(core.ConnectionEvent{
		ID: 7, ConnectionID: "c1", Kind: core.ConnectionEventSent, At: time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC),
		Host: "api.example.com", Method: "POST", HTTPStatus: 201, Outcome: core.ConnectionOutcomeSent, GrantID: "g1",
		Principal: &core.GrantPrincipal{Kind: core.GrantPrincipalWorkflow, Source: core.WorkflowSourceProject, ProjectID: "p1", Path: "a.yaml", Digest: "wfc1:aa"},
	})
	assert.Equal(t, "api.example.com", ev.Host)
	assert.Equal(t, "POST", ev.Method)
	assert.EqualValues(t, 201, ev.HttpStatus)
	assert.Equal(t, "g1", ev.GrantId)
	assert.Equal(t, reliantv1.WorkflowSource_WORKFLOW_SOURCE_PROJECT, ev.Principal.Source)
	assert.Equal(t, "wfc1:aa", ev.Principal.DefinitionDigest)

	// An attended agent has no workflow to name.
	agent := connectionEventToProto(core.ConnectionEvent{Principal: &core.GrantPrincipal{Kind: core.GrantPrincipalAttendedAgent}})
	assert.Nil(t, agent.Principal)
	assert.Nil(t, connectionEventToProto(core.ConnectionEvent{}).Principal)
}
