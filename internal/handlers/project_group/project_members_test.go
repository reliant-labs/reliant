// Copyright (c) 2027 Reliant Labs
package project_group

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/ptr"
)

// Losing the org share after authorization must not let a remaining named
// grant authorize deletion. Change the project at the transaction boundary,
// after the initial decision and before the locked re-read.
func TestDeleteProjectGroupRechecksNamedOnlyAccess(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
	require.NoError(t, err)
	o := f.Repo.ORM()
	_, err = o.Bun().NewRaw(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.ProjectID, f.AdminID, f.OwnerID).Exec(context.Background())
	require.NoError(t, err)
	before, err := e.get(f.Admin, g.GetId())
	require.NoError(t, err)
	require.True(t, before.GetGroup().GetCanEdit())

	deleting := *e.svc
	entered := false
	deleting.deps.Tx = &StubTx{RunTxFunc: func(ctx context.Context, policy orm.TxPolicy, write func(context.Context) error) error {
		entered = true
		_, err := o.Bun().NewRaw(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID).Exec(ctx)
		require.NoError(t, err)
		return o.RunTx(ctx, policy, write)
	}}
	_, err = deleting.DeleteProjectGroup(f.Admin, connect.NewRequest(&pb.DeleteProjectGroupRequest{GroupId: g.GetId()}))
	require.True(t, entered, "the initial authorization allowed deletion")
	require.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%v", err)

	kept, err := e.get(f.Admin, g.GetId())
	require.NoError(t, err, "the named grant still makes the undeleted folder visible")
	assert.False(t, kept.GetGroup().GetCanEdit())
	assert.Equal(t, []string{f.ProjectID}, kept.GetGroup().GetMemberProjectIds())
}

// Being named on a private project (project_members; the rows are written
// with SQL, as nothing in the product writes them yet) shows the org folder
// holding it and gives no say in that folder: an admin of the org who reads
// nothing else in it may not rename, change or delete it.
func TestPersonNamedOnAProjectSeesItsFolderAndCannotChangeIt(t *testing.T) {
	e := newGroupEnv(t)
	f := e.f
	g, err := e.create(f.Owner, explicit("Team", orgWide, f.ProjectID))
	require.NoError(t, err)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := f.Repo.ORM().Bun().NewRaw(query, args...).Exec(context.Background())
		require.NoError(t, err)
	}
	exec(`UPDATE projects SET visibility = NULL, shared_at = NULL WHERE id = ?`, f.ProjectID)
	_, err = e.get(f.Admin, g.GetId())
	require.Equal(t, connect.CodeNotFound, svcerr.Code(err), "not named yet: %v", err)
	for _, userID := range []string{f.ViewerID, f.AdminID} {
		exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES (?, ?, ?)`, f.ProjectID, userID, f.OwnerID)
	}

	for who, ctx := range map[string]context.Context{"a member": f.Viewer, "an admin": f.Admin} {
		got, err := e.get(ctx, g.GetId())
		require.NoError(t, err, who)
		assert.Equal(t, []string{f.ProjectID}, got.GetGroup().GetMemberProjectIds(), who)
		assert.False(t, got.GetGroup().GetCanEdit(), who)

		_, err = e.update(ctx, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), Name: ptr.Of("Renamed")})
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%s renaming: %v", who, err)
		_, err = e.update(ctx, &pb.UpdateProjectGroupRequest{GroupId: g.GetId(), FolderRules: true, Members: &pb.ProjectGroupMembers{}})
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%s emptying it: %v", who, err)
		_, err = e.svc.DeleteProjectGroup(ctx, connect.NewRequest(&pb.DeleteProjectGroupRequest{GroupId: g.GetId()}))
		assert.Equal(t, connect.CodePermissionDenied, svcerr.Code(err), "%s deleting: %v", who, err)
	}
	kept, err := e.get(f.Owner, g.GetId())
	require.NoError(t, err)
	assert.Equal(t, "Team", kept.GetGroup().GetName())
	assert.Equal(t, []string{f.ProjectID}, kept.GetGroup().GetMemberProjectIds())

	// Shared with the org, the project gives the admin what it always did.
	exec(`UPDATE projects SET visibility = 'org', shared_at = NOW() WHERE id = ?`, f.ProjectID)
	shared, err := e.get(f.Admin, g.GetId())
	require.NoError(t, err)
	assert.True(t, shared.GetGroup().GetCanEdit())
}
