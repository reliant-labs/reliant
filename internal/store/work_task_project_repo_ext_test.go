// Copyright (c) 2026 Reliant Labs

package store_test

import (
	"context"
	"testing"

	"github.com/reliant-labs/reliant/internal/store"
)

// taskOn makes a task of org "acme" linked to projects.
func (f *mergeFixture) taskOn(id string, number int, projects ...string) {
	f.exec(`INSERT INTO work_lanes (id, org_id, name, category, position) VALUES ('lane', 'acme', 'Ready', 'ready', 0)
		ON CONFLICT DO NOTHING`)
	f.exec(`INSERT INTO work_tasks (id, org_id, number, title, lane_id, created_by_kind, created_by_user_id)
		VALUES ($1, 'acme', $2, $1, 'lane', 'person', $3)`, id, number, mergeOwner)
	for _, p := range projects {
		f.exec(`INSERT INTO work_task_projects (org_id, task_id, project_id) VALUES ('acme', $1, $2)`, id, p)
	}
}

func (f *mergeFixture) taskProjects(id string) string {
	return f.str(`SELECT string_agg(project_id, ',' ORDER BY project_id) FROM work_task_projects WHERE task_id = $1`, id)
}

// A merged project's tasks are the target's, once each.
func TestMergeProjectsMovesTaskProjectLinks(t *testing.T) {
	f := newMergeFixture(t, nil, nil)
	f.taskOn("source-only", 1, mergeSource)
	f.taskOn("both", 2, mergeSource, mergeTarget)

	if _, err := f.merge(); err != nil {
		t.Fatalf("MergeProjects: %v", err)
	}
	for _, id := range []string{"source-only", "both"} {
		if got := f.taskProjects(id); got != mergeTarget {
			t.Errorf("%s: projects = %s, want %s", id, got, mergeTarget)
		}
	}
}

// A deleted project is unlinked from its tasks, which are the org's and stay.
func TestDeleteUserProjectUnlinksItsTasks(t *testing.T) {
	f := newMergeFixture(t, nil, nil)
	f.taskOn("linked", 1, mergeSource, mergeTarget)
	f.taskOn("only", 2, mergeSource)

	if err := store.DeleteUserProject(context.Background(), f.env.ORM, mergeSource, mergeOwner); err != nil {
		t.Fatalf("DeleteUserProject: %v", err)
	}
	if got := f.taskProjects("linked"); got != mergeTarget {
		t.Errorf("linked: projects = %s, want %s", got, mergeTarget)
	}
	if got := f.taskProjects("only"); got != "<nil>" {
		t.Errorf("only: projects = %s, want none", got)
	}
	if n := f.count(`SELECT count(*) FROM work_tasks`); n != 2 {
		t.Errorf("tasks = %d, want 2", n)
	}
}
