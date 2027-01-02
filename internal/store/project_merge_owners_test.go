// Copyright (c) 2027 Reliant Labs

package store_test

import (
	"context"
	"errors"
	"testing"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
)

// A merge and a project's added owners (project_members, role 'owner'). The
// rows are written with SQL: nothing in the product writes them yet.

const (
	addOwner  = `INSERT INTO project_members (project_id, user_id, granted_by, role) VALUES ($1, $2, $3, 'owner')`
	addViewer = `INSERT INTO project_members (project_id, user_id, granted_by) VALUES ($1, $2, $3)`

	otherOwnersSentence = `"shop" has an owner who doesn't own "shop-2". Make them an owner of "shop-2", or remove them from "shop", then merge`
)

// A merge is refused while someone owns the project that disappears and not
// the one that stays, and the preview says so.
func TestMergeProjectsRefusesWhileAnOwnerWouldLoseTheProject(t *testing.T) {
	for name, onTarget := range map[string]string{
		"not on the target":      "",
		"a viewer of the target": addViewer,
	} {
		t.Run(name, func(t *testing.T) {
			f := newMergeFixture(t, "org-a", "org-a")
			f.exec(addOwner, mergeSource, "sam", mergeOwner)
			if onTarget != "" {
				f.exec(onTarget, mergeTarget, "sam", mergeOwner)
			}

			preview, err := store.PreviewProjectMerge(context.Background(), f.env.ORM, mergeSource, mergeTarget)
			if err != nil {
				t.Fatalf("PreviewProjectMerge: %v", err)
			}
			if len(preview.Blockers) != 1 || preview.Blockers[0].Message != otherOwnersSentence {
				t.Errorf("preview blockers = %+v, want the owner's alone", preview.Blockers)
			}

			result, err := f.merge()
			if !errors.Is(err, core.ErrProjectMergeBlocked) {
				t.Fatalf("MergeProjects = %v, want it blocked", err)
			}
			if len(result.Blockers) != 1 || result.Blockers[0].Message != otherOwnersSentence {
				t.Errorf("blockers = %+v", result.Blockers)
			}
			if n := f.count(`SELECT count(*) FROM project_members WHERE project_id = $1 AND user_id = 'sam'`, mergeSource); n != 1 {
				t.Errorf("the refused merge removed the owner's row")
			}
		})
	}
}

// A merge whose owners own both projects drops the source's viewers and keeps
// its owner rows, so a restore brings the source back with its owners.
func TestMergeProjectsKeepsTheSourcesOwners(t *testing.T) {
	f := newMergeFixture(t, "org-a", "org-a")
	f.exec(addOwner, mergeSource, "sam", mergeOwner)
	f.exec(addOwner, mergeTarget, "sam", mergeOwner)
	// Owning the target and not the source blocks nothing.
	f.exec(addOwner, mergeTarget, "una", mergeOwner)
	f.exec(addViewer, mergeSource, "tess", mergeOwner)

	org := f.sourceOrg()
	if _, err := f.merge(); err != nil {
		t.Fatalf("MergeProjects: %v", err)
	}
	onSource := func() string {
		return f.str(`SELECT string_agg(user_id || ':' || role, ',' ORDER BY user_id) FROM project_members WHERE project_id = $1`, mergeSource)
	}
	if got := onSource(); got != "sam:owner" {
		t.Errorf("project_members of the source = %q, want its owner alone", got)
	}
	if n := f.count(`SELECT count(*) FROM share_events WHERE resource_id = $1 AND action = 'revoke' AND target_user_id = 'sam'`, mergeSource); n != 0 {
		t.Errorf("%d removals recorded for an owner who keeps their row", n)
	}

	if err := f.env.ORM.RunTx(context.Background(), orm.ReadCommitted, func(ctx context.Context) error {
		_, err := store.RestoreProjectDeletion(ctx, f.env.ORM, mergeSource, core.ProjectDecision{OwnerUserID: mergeOwner, OrgID: org})
		return err
	}); err != nil {
		t.Fatalf("RestoreProjectDeletion: %v", err)
	}
	if got := onSource(); got != "sam:owner" {
		t.Errorf("after the restore, project_members = %q", got)
	}
}
