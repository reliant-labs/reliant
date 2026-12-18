package cli

import (
	"fmt"
	"path/filepath"
	"sort"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/generator"
	"github.com/reliant-labs/forge/pkg/adminaction"
)

// stepAdminActions writes the admin actions manifest under
// gen/forge_admin_actions/ (adminaction.ManifestDir): one file per proto
// service declaring an action, each listing the rpcs declaring
// `(forge.v1.method).admin` with their policy and the JSON Schemas of their
// request and response, projected by the pinned protoc-gen-connect-openapi
// exactly as the MCP tool table's are (projectServiceSchemas).
// codegen.AdminActions decides the set and refuses an action on a streaming
// rpc.
//
// A project that declares no action gets no manifest and runs no plugin. A
// service that no longer declares one leaves its file unwritten; the
// stale-codegen sweep removes it at the end of the run.
//
// It reads DeclaredServices, as the MCP tool table does: what an rpc offers
// operators is part of the API contract, whoever mounts the handler.
func stepAdminActions(ctx *pipelineContext) error {
	actions, err := codegen.AdminActions(ctx.DeclaredServices)
	if err != nil {
		return err
	}
	if len(actions) == 0 {
		return nil
	}
	services := make([]codegen.ServiceDef, 0, len(actions))
	for _, a := range actions {
		services = append(services, a.Service)
	}
	doc, err := projectServiceSchemas(ctx.ProjectDir, services)
	if err != nil {
		return fmt.Errorf("admin actions: %w", err)
	}
	files, err := codegen.RenderAdminManifests(actions, doc)
	if err != nil {
		return err
	}
	rels := make([]string, 0, len(files))
	for rel := range files {
		rels = append(rels, rel)
	}
	sort.Strings(rels)
	for _, rel := range rels {
		relPath := filepath.FromSlash(rel)
		if _, err := generator.WriteGeneratedFileTier1(ctx.ProjectDir, relPath, files[rel], ctx.Checksums, true); err != nil {
			return fmt.Errorf("write %s: %w", relPath, err)
		}
	}
	fmt.Printf("  ✅ Generated %s/ (%d admin actions in %d service file(s))\n", filepath.FromSlash(adminaction.ManifestDir), len(actions), len(files))
	return nil
}
