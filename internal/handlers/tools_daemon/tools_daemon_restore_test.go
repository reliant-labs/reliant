// Copyright (c) 2025 Reliant Labs
package tools_daemon

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

type restoreStore struct {
	labels    map[string]string
	pools     []*core.MachinePool
	rows      []*core.ProjectDaemon
	repos     map[string][]*core.Repo
	installed []string          // projects recorded installed (verified) again
	failed    map[string]string // projectID -> install error
	movedOut  map[string]string // projectID -> the org it moved to while being cloned
}

func (s *restoreStore) GetDaemon(_ context.Context, id string) (*db.Daemon, error) {
	return &db.Daemon{ID: id, Labels: s.labels}, nil
}

func (s *restoreStore) ListMachinePoolsForUser(context.Context, string) ([]*core.MachinePool, error) {
	return s.pools, nil
}

func (s *restoreStore) ListProjectDaemonsForDaemon(context.Context, string) ([]*core.ProjectDaemon, error) {
	return s.rows, nil
}

func (s *restoreStore) ListReposByProject(_ context.Context, projectID string) ([]*core.Repo, error) {
	return s.repos[projectID], nil
}

func (s *restoreStore) RecordObservedProjectDaemonInScope(_ context.Context, projectID, _, _ string, _ *string, scope *core.OrgScope) (bool, error) {
	// The locked re-read of the project's org: movedOut is a move that
	// committed while the clone ran.
	if org, moved := s.movedOut[projectID]; moved && !scope.Includes(&org) {
		return false, nil
	}
	s.installed = append(s.installed, projectID)
	return true, nil
}

func (s *restoreStore) RecordFailedProjectDaemonRestoreInScope(_ context.Context, projectID, _, _ string, _ *string, installErr string, scope *core.OrgScope) (bool, error) {
	// The same locked re-read as RecordObservedProjectDaemonInScope.
	if org, moved := s.movedOut[projectID]; moved && !scope.Includes(&org) {
		return false, nil
	}
	if s.failed == nil {
		s.failed = map[string]string{}
	}
	s.failed[projectID] = installErr
	return true, nil
}

func strp(s string) *string { return &s }

// newRestoreWorld is a cicd pool member whose disk came up empty: project
// p-multi (three nested repositories, no root remote) and p-single (a root
// remote only) are installed, p-other is not installed here.
func newRestoreWorld() (*restoreStore, []*db.Project) {
	s := &restoreStore{
		labels: map[string]string{"pool": "cicd"},
		pools:  []*core.MachinePool{{Name: "cicd", Selector: map[string]string{"pool": "cicd"}}},
		rows: []*core.ProjectDaemon{
			{ProjectID: "p-multi", Path: "/home/workspace/projects/reliant-labs", InstallState: core.ProjectInstallInstalled},
			{ProjectID: "p-single", Path: "/home/workspace/projects/app", InstallState: core.ProjectInstallInstalled, DefaultBranch: strp("trunk")},
			{ProjectID: "p-other", Path: "/home/workspace/projects/other", InstallState: core.ProjectInstallFailed},
		},
		repos: map[string][]*core.Repo{
			"p-multi": {
				{Name: "reliant", RelativePath: "reliant", RemoteURL: strp("https://github.com/reliant-labs/reliant.git")},
				{Name: "control-plane", RelativePath: "control-plane", RemoteURL: strp("https://github.com/reliant-labs/control-plane.git")},
				{Name: "scratch", RelativePath: "scratch"}, // no remote: nothing to clone
			},
		},
	}
	missing := []*db.Project{
		{ID: "p-multi", Path: "/home/workspace/projects/reliant-labs"},
		{ID: "p-single", Path: "/home/workspace/projects/app", RemoteURL: strp("https://github.com/acme/app.git")},
		{ID: "p-other", Path: "/home/workspace/projects/other", RemoteURL: strp("https://github.com/acme/other.git")},
	}
	return s, missing
}

// A pool member whose checkouts are gone (its disk is the pod's own) gets
// each installed project re-cloned, every repository at its path, and the
// row recorded installed (verified) again, so placement can use it.
func TestRestorePoolMemberCheckouts_ReclonesInstalledProjects(t *testing.T) {
	s, missing := newRestoreWorld()
	var ran []cloneStep
	run := func(_ context.Context, step cloneStep) error { ran = append(ran, step); return nil }

	restorePoolMemberCheckouts(context.Background(), s, s, run, "d-1", "user-1", nil, missing)

	want := []cloneStep{
		{Repo: "https://github.com/reliant-labs/control-plane.git", Path: "/home/workspace/projects/reliant-labs/control-plane"},
		{Repo: "https://github.com/reliant-labs/reliant.git", Path: "/home/workspace/projects/reliant-labs/reliant"},
		{Repo: "https://github.com/acme/app.git", Branch: "trunk", Path: "/home/workspace/projects/app"},
	}
	if !reflect.DeepEqual(ran, want) {
		t.Fatalf("clones = %+v\nwant     %+v", ran, want)
	}
	if !reflect.DeepEqual(s.installed, []string{"p-multi", "p-single"}) {
		t.Fatalf("recorded installed = %v, want p-multi and p-single (not p-other, which was never installed here)", s.installed)
	}
	if len(s.failed) != 0 {
		t.Fatalf("failed = %v, want none", s.failed)
	}
}

// A machine in no pool is the owner's: a missing checkout there is their
// doing, and nothing is re-cloned behind their back.
func TestRestorePoolMemberCheckouts_LeavesNonMembersAlone(t *testing.T) {
	s, missing := newRestoreWorld()
	s.labels = map[string]string{"pool": "gpu"}
	ran := 0
	restorePoolMemberCheckouts(context.Background(), s, s, func(context.Context, cloneStep) error { ran++; return nil }, "d-1", "user-1", nil, missing)
	if ran != 0 || len(s.installed) != 0 || len(s.failed) != 0 {
		t.Fatalf("ran %d clones, installed %v, failed %v on a machine in no pool; want nothing", ran, s.installed, s.failed)
	}
}

// A clone that fails marks the row failed with why, so the member's install
// state (and placement's reason) say so instead of waiting forever; the other
// projects are still restored.
func TestRestorePoolMemberCheckouts_FailureIsRecorded(t *testing.T) {
	s, missing := newRestoreWorld()
	run := func(_ context.Context, step cloneStep) error {
		if strings.Contains(step.Repo, "control-plane") {
			return errors.New("authentication failed")
		}
		return nil
	}
	restorePoolMemberCheckouts(context.Background(), s, s, run, "d-1", "user-1", nil, missing)
	if got := s.failed["p-multi"]; !strings.Contains(got, "authentication failed") {
		t.Fatalf("p-multi failure = %q, want the clone's error", got)
	}
	if !reflect.DeepEqual(s.installed, []string{"p-single"}) {
		t.Fatalf("installed = %v, want p-single restored despite p-multi failing", s.installed)
	}
}

// A project whose checkout is gone and that has no remote anywhere cannot be
// restored; that is recorded, not silently waited on.
func TestRestorePoolMemberCheckouts_NoRemoteIsAFailure(t *testing.T) {
	s, _ := newRestoreWorld()
	s.repos = map[string][]*core.Repo{}
	restorePoolMemberCheckouts(context.Background(), s, s, func(context.Context, cloneStep) error { return nil }, "d-1", "user-1", nil,
		[]*db.Project{{ID: "p-multi", Path: "/home/workspace/projects/reliant-labs"}})
	if got := s.failed["p-multi"]; !strings.Contains(got, "no remote") {
		t.Fatalf("failure = %q, want it to say there is no remote", got)
	}
}

// A checkout an earlier restore recorded failed is restored again on the next
// connect (prod 2026-11-29: four of a pool member's checkouts recorded failed
// with a recovery finalization's refusal stayed failed, and off the member,
// after the finalization was long over). A checkout whose own clone failed
// for its user is not the restore's to retry.
func TestRestorePoolMemberCheckouts_RetriesACheckoutAnEarlierRestoreFailed(t *testing.T) {
	s, missing := newRestoreWorld()
	s.rows[1].InstallState = core.ProjectInstallFailed
	s.rows[1].InstallError = restoreFailurePrefix + "clone https://github.com/acme/app.git into /home/workspace/projects/app: workspace recovery finalization in progress; retry this operation"
	s.rows[2].InstallError = "clone failed: authentication failed" // p-other: the user's own clone
	var ran []cloneStep
	run := func(_ context.Context, step cloneStep) error { ran = append(ran, step); return nil }

	restorePoolMemberCheckouts(context.Background(), s, s, run, "d-1", "user-1", nil, missing)

	if !reflect.DeepEqual(s.installed, []string{"p-multi", "p-single"}) {
		t.Fatalf("recorded installed = %v, want p-multi and p-single (p-single's earlier restore failed; p-other's clone was the user's)", s.installed)
	}
	for _, step := range ran {
		if strings.Contains(step.Repo, "acme/other") {
			t.Fatalf("cloned %+v: a checkout whose own clone failed is not restored", step)
		}
	}
	if len(s.failed) != 0 {
		t.Fatalf("failed = %v, want none", s.failed)
	}
}

// A checkout with nothing to clone it from, already recorded failed for that,
// is not recorded again on every connect.
func TestRestorePoolMemberCheckouts_NoRemoteIsRecordedOnce(t *testing.T) {
	s, _ := newRestoreWorld()
	s.repos = map[string][]*core.Repo{}
	s.rows[0].InstallState = core.ProjectInstallFailed
	s.rows[0].InstallError = restoreFailurePrefix + restoreNoRemoteReason
	restorePoolMemberCheckouts(context.Background(), s, s, func(context.Context, cloneStep) error { return nil }, "d-1", "user-1", nil,
		[]*db.Project{{ID: "p-multi", Path: "/home/workspace/projects/reliant-labs"}})
	if len(s.failed) != 0 || len(s.installed) != 0 {
		t.Fatalf("failed %v, installed %v; want the recorded failure left as it is", s.failed, s.installed)
	}
}

// The root repository is cloned before anything nested inside it (a clone
// needs an empty target), with the branch the machine's row records.
func TestRestorePlan_RootFirst(t *testing.T) {
	row := &core.ProjectDaemon{Path: "/p", DefaultBranch: strp("main")}
	got := restorePlan(&db.Project{ID: "p"}, row, []*core.Repo{
		{RelativePath: "libs/inner", RemoteURL: strp("u-inner")},
		{RelativePath: "", RemoteURL: strp("u-root")},
		{RelativePath: "libs", RemoteURL: strp("u-libs")},
	})
	want := []cloneStep{
		{Repo: "u-root", Branch: "main", Path: "/p"},
		{Repo: "u-libs", Path: "/p/libs"},
		{Repo: "u-inner", Path: "/p/libs/inner"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("plan = %+v\nwant %+v", got, want)
	}
}

// A pool member restores only its org's projects, and records a clone only
// while the project is still in that org: one that moved out of it while the
// clone ran (the store's locked re-read sees the move) is not recorded, and
// one already of another org is not cloned at all.
func TestRestorePoolMemberCheckouts_KeepsToTheMachinesOrg(t *testing.T) {
	s, missing := newRestoreWorld()
	acme, globex := "acme", "globex"
	for _, p := range missing {
		p.OrgID = &globex
	}
	missing[0].OrgID = &acme // p-multi: another org's from the start
	s.movedOut = map[string]string{"p-single": acme}
	var ran []string
	run := func(_ context.Context, step cloneStep) error { ran = append(ran, step.Repo); return nil }

	restorePoolMemberCheckouts(context.Background(), s, s, run, "d-1", "user-1", &core.OrgScope{OrgID: globex}, missing)

	if !reflect.DeepEqual(ran, []string{"https://github.com/acme/app.git"}) {
		t.Fatalf("cloned %v, want only p-single's repository (p-multi is another org's)", ran)
	}
	if len(s.installed) != 0 {
		t.Fatalf("recorded %v; p-single moved out of the machine's org while it was cloned", s.installed)
	}
}

// A restore that fails after the project moved out of the machine's org
// records no failure on it: the clone ran for minutes, and the write
// re-decides the org under the project's lock, as the success path does.
func TestRestorePoolMemberCheckouts_FailureOfAProjectMovedOutIsNotRecorded(t *testing.T) {
	s, missing := newRestoreWorld()
	acme, globex := "acme", "globex"
	for _, p := range missing {
		p.OrgID = &globex
	}
	s.movedOut = map[string]string{"p-single": acme}
	run := func(context.Context, cloneStep) error { return errors.New("authentication failed") }

	restorePoolMemberCheckouts(context.Background(), s, s, run, "d-1", "user-1", &core.OrgScope{OrgID: globex}, missing)

	if _, ok := s.failed["p-single"]; ok {
		t.Fatalf("failed = %v; p-single moved out of the machine's org while it was cloned", s.failed)
	}
	if !strings.Contains(s.failed["p-multi"], "authentication failed") {
		t.Fatalf("p-multi failure = %q, want the clone's error (it is still the machine's org's)", s.failed["p-multi"])
	}
}
