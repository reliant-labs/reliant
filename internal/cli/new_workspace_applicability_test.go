package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestProjectNewFrontendWorkspacesApplicability(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		warn    bool
		wantErr string
		app     bool
	}{
		{name: "bare service", args: []string{"--frontend-workspaces"}, warn: true},
		{name: "omitted"},
		{name: "false", args: []string{"--frontend-workspaces=false"}},
		{name: "service frontend", args: []string{"--frontend-workspaces", "--frontend", "web"}},
		{name: "site frontend", args: []string{"--kind", "site", "--frontend", "web", "--frontend-workspaces"}, warn: true},
		{name: "cli", args: []string{"--kind", "cli", "--frontend-workspaces"}, warn: true},
		{name: "app", args: []string{"--kind", "app", "--in-place", "--frontend-workspaces"}, warn: true, app: true},
		{name: "conflict", args: []string{"--frontend", "web", "--disable", "frontend", "--frontend-workspaces"}, wantErr: "--disable frontend"},
		{name: "unknown kind", args: []string{"--kind", "unknown", "--frontend-workspaces"}, wantErr: "invalid --kind"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.app {
				root = nodeExpressApp(t)
			}
			cmd := newNewCmd()
			var stderr bytes.Buffer
			cmd.SetErr(&stderr)
			cmd.SilenceUsage, cmd.SilenceErrors = true, true
			args := append([]string{"demo", "--path", root, "--dry-run", "--harness", "none"}, tc.args...)
			cmd.SetArgs(args)
			err := cmd.ExecuteContext(t.Context())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("want error %q, got %v", tc.wantErr, err)
				}
			} else if err != nil {
				t.Fatalf("project new: %v", err)
			}
			got := stderr.String()
			if tc.warn {
				for _, want := range []string{"--frontend-workspaces was not applied", "service project with --frontend <name>", "skill load frontend-workspaces"} {
					if !strings.Contains(got, want) {
						t.Errorf("stderr %q missing %q", got, want)
					}
				}
			} else if got != "" {
				t.Errorf("unexpected stderr: %q", got)
			}
		})
	}
}
