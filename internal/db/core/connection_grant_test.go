// Copyright (c) 2025 Reliant Labs

package core

import "testing"

func TestGrantPrincipalValidateProjectPaths(t *testing.T) {
	t.Parallel()
	project := func(path string) GrantPrincipal {
		return GrantPrincipal{Kind: GrantPrincipalWorkflow, Source: WorkflowSourceProject, ProjectID: "p", Path: path, Digest: "wfc1:a"}
	}
	for _, ok := range []string{"x.yaml", "wf/x.yaml", ".reliant/workflows/sync.yaml", "a/b/c.yml"} {
		if err := project(ok).Validate(); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"./wf/x.yaml", "wf/../wf/x.yaml", "../x.yaml", "/abs/x.yaml", `wf\x.yaml`, `C:\x.yaml`,
		"wf//x.yaml", "wf/x.yaml/", "wf/./x.yaml", ".", "..", "wf/..",
	} {
		if err := project(bad).Validate(); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
