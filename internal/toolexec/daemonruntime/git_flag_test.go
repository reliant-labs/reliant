// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckoutIsGitRepo(t *testing.T) {
	t.Parallel()
	plain := t.TempDir()
	rooted := t.TempDir()
	if err := os.Mkdir(filepath.Join(rooted, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		path     string
		nested   []string
		complete bool
		want     *bool
	}{
		{"a .git at the root", rooted, nil, true, ptrTo(true)},
		{"a .git at the root, walk cut short", rooted, nil, false, ptrTo(true)},
		{"a nested repository", plain, []string{"api"}, true, ptrTo(true)},
		{"no repository, whole tree walked", plain, nil, true, ptrTo(false)},
		{"no repository found, walk cut short: unknown", plain, nil, false, nil},
	} {
		got := checkoutIsGitRepo(tc.path, tc.nested, tc.complete)
		switch {
		case tc.want == nil && got != nil:
			t.Errorf("%s: got %v, want unknown (nil)", tc.name, *got)
		case tc.want != nil && (got == nil || *got != *tc.want):
			t.Errorf("%s: got %v, want %v", tc.name, got, *tc.want)
		}
	}
}

// The flag is part of the snapshot's version, so `git init` (or a removed
// .git) pushes a snapshot even when nothing else in the checkout changed.
func TestBuildProjectSnapshotReportsTheGitFlag(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()

	before, err := buildProjectSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if before.IsGitRepo == nil || before.GetIsGitRepo() {
		t.Fatalf("is_git_repo = %v, want false for a folder with no repository", before.IsGitRepo)
	}

	if err := os.Mkdir(filepath.Join(dir, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	after, err := buildProjectSnapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !after.GetIsGitRepo() {
		t.Fatal("is_git_repo = false after a .git appeared at the root")
	}
	if after.ConfigVersion == before.ConfigVersion {
		t.Fatal("the snapshot's version did not change with the git flag, so no snapshot would be pushed")
	}
	if !bytes.Equal(gitRepoVersion(nil), []byte("git:unknown")) {
		t.Fatal("unknown must hash apart from true and false")
	}
}

func ptrTo(b bool) *bool { return &b }
