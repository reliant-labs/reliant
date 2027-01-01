package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the generation pipeline, not the lower-level renderer: adopted
// workspaces must never manufacture a default origin or leave local hooks
// behind when their production seam is missing.
func TestImportedWorkspacePipelineRequiresOwnedSeam(t *testing.T) {
	resetCleanupRunState(t)
	dir, cfg, _ := importedHooksFixture(t)
	cfg.Frontends[0].Adopted = true
	ws := cfg.WithFrontendWorkspaces(true)
	ctx := &pipelineContext{Cfg: &ws, ProjectDir: dir, Strict: true}
	err := stepFrontendHooks(ctx)
	if err == nil {
		t.Fatal("missing seam accepted")
	}
	for _, text := range []string{"frontends/web/src/lib/connect.ts", "connectClient", "origin", "will not invent"} {
		if !strings.Contains(err.Error(), text) {
			t.Errorf("diagnostic %q lacks %q", err, text)
		}
	}
	for _, rel := range []string{"frontends/web/src/lib/connect.ts", "frontends/web/src/lib/test-utils.tsx", "frontends/web/src/hooks/other"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); !os.IsNotExist(err) {
			t.Errorf("missing seam case wrote %s: %v", rel, err)
		}
	}
}

func TestImportedWorkspacePipelineRefusesScaffoldedFrontend(t *testing.T) {
	resetCleanupRunState(t)
	dir, cfg, _ := importedHooksFixture(t)
	ws := cfg.WithFrontendWorkspaces(true)
	seam := filepath.Join(dir, "frontends/web/src/lib/connect.ts")
	const content = "// owned, but existence alone does not establish compatibility\n"
	writeHookFixture(t, seam, content)
	err := stepFrontendHooks(&pipelineContext{Cfg: &ws, ProjectDir: dir, Strict: true})
	if err == nil || !strings.Contains(err.Error(), "not supported with frontend workspaces") {
		t.Fatalf("expected guard, got %v", err)
	}
	got, err := os.ReadFile(seam)
	if err != nil || string(got) != content {
		t.Fatalf("owned seam changed: %q %v", got, err)
	}
}
