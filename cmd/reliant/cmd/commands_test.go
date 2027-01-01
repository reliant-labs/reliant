// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"testing"

	"github.com/reliant-labs/reliant/internal/config"
)

// `reliant preview-url` reads the template the workspace operator injects
// through its own config, in the tree the binary runs.
func TestPreviewURLCommandReadsTheInjectedTemplate(t *testing.T) {
	const template = "https://{port}-d1.workspaces.example.com"
	t.Setenv("RELIANT_PREVIEW_URL_TEMPLATE", template)
	cmd, _, err := NewRootCmd().Find([]string{"preview-url"})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadPreviewURLConfig(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.GetUrlTemplate(); got != template {
		t.Fatalf("url template = %q, want %q", got, template)
	}
}
