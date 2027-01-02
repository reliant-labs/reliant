// Copyright (c) 2027 Reliant Labs
package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// A move drops everyone on the project, so a second owner, who may not be in
// the target org, refuses it in the transaction that would move it. The row is
// written with SQL: nothing in the product writes it yet.
func TestMoveProjectOrg_RefusesWhileTheProjectHasASecondOwner(t *testing.T) {
	f := newMoveFixture(t)
	ctx := context.Background()
	f.project("p-owners", strp(moveSrc))
	f.exec(`INSERT INTO project_members (project_id, user_id, granted_by, role) VALUES ('p-owners', 'sam', $1, 'owner')`, moveOwner)
	move := f.prepared("p-owners")

	_, err := f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.ErrorContains(t, err, "another owner")
	assert.Equal(t, strp(moveSrc), f.org("projects", "p-owners"), "nothing moved")
	var left int
	require.NoError(t, f.raw.QueryRow(`SELECT count(*) FROM project_members WHERE project_id = 'p-owners'`).Scan(&left))
	assert.Equal(t, 1, left, "the owner keeps the project")

	// Once they are a viewer the move goes through and takes the row.
	f.exec(`UPDATE project_members SET role = 'viewer' WHERE project_id = 'p-owners'`)
	_, err = f.commit(ctx, core.ProjectOrgMoveCommit{MoveID: move.ID})
	require.NoError(t, err)
	assert.Equal(t, strp(moveDst), f.org("projects", "p-owners"))
}
