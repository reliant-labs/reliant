// Package cli — `forge generate --explain` provenance log.
//
// Explain mode runs the normal generate pipeline and then prints a per-file
// traceability log: for each forge-tracked output, which source files /
// proto descriptors / contract.go inputs drove its generation, plus a
// "reason" field saying whether the file was rewritten or skipped because
// the input was unchanged.
//
// Implementation choice: rather than instrument every individual generator
// (mock_gen, middleware_gen, crud_gen, …) with a callback, we read the
// post-generate state from gen/forge_descriptor/, the project filesystem,
// and the embedded forge:hash markers. The derived provenance is "approximate but
// useful" — exactly what the LLM caller wants. We can tighten it later by
// threading a callback through the codegen package, but we don't need to
// pay that cost up front to ship the most-useful 80%.
package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/contractsrc"
	"github.com/reliant-labs/forge/internal/naming"
)

// ExplainEntry is one row in the per-file provenance log.
type ExplainEntry struct {
	OutputPath string   `json:"output_path"`
	Sources    []string `json:"sources,omitempty"`
	Kind       string   `json:"kind"` // "service-handler", "service-mock", "entity-orm", "config", "contract", "frontend"
	Notes      []string `json:"notes,omitempty"`
	Skipped    bool     `json:"skipped,omitempty"`
}

// printExplainLog walks the post-generate project, computes provenance for
// every certified output (embedded forge:hash marker), and prints a
// human-readable log. Called from generate's RunE only when --explain
// is set.
//
// preChecksums is the path→body-hash map captured BEFORE the pipeline
// ran (captureExplainBaseline). We diff it against the post-generate
// state to label each entry as written or skipped (idempotent no-op).
func printExplainLog(projectDir string, preChecksums map[string]string) error {
	markers := checksums.ScanMarkers(projectDir)

	// Pull descriptor data. If the descriptor doesn't exist (degenerate
	// project) we just skip the proto-driven explain section.
	desc, _ := loadForgeDescriptor(projectDir)

	// Build a service-name → ServiceDef index keyed by both proto name and
	// snake-case package name (for handlers/<svc>/).
	svcByName := map[string]codegen.ServiceDef{}
	if desc != nil {
		for _, s := range desc.Services {
			svcByName[s.Name] = s
			svcByName[naming.ServicePackage(s.GenName())] = s
		}
	}

	// Walk every certified file, classify it, attach sources.
	tracked := make([]string, 0, len(markers))
	for k := range markers {
		tracked = append(tracked, k)
	}
	sort.Strings(tracked)

	var entries []ExplainEntry
	for _, rel := range tracked {
		entry := ExplainEntry{OutputPath: rel}
		entry.Kind, entry.Sources, entry.Notes = classifyGeneratedFile(rel, projectDir, svcByName, desc)

		// Was this file rewritten this run? Compare pre vs post body hash.
		if pre, hadPre := preChecksums[rel]; hadPre && pre == markers[rel].Body {
			entry.Skipped = true
			entry.Notes = append(entry.Notes, "no input change since last gen (idempotent skip)")
		} else if markers[rel].Status == checksums.Pristine {
			entry.Notes = append(entry.Notes, "rewritten this run")
		}
		entries = append(entries, entry)
	}

	// Render to stdout. Group by kind so the output stays scannable.
	fmt.Println()
	fmt.Println("📋 Generation provenance:")
	fmt.Println()
	if len(entries) == 0 {
		fmt.Println("  (no tracked outputs — nothing to explain)")
		return nil
	}

	groups := map[string][]ExplainEntry{}
	for _, e := range entries {
		groups[e.Kind] = append(groups[e.Kind], e)
	}
	groupKeys := make([]string, 0, len(groups))
	for k := range groups {
		groupKeys = append(groupKeys, k)
	}
	sort.Strings(groupKeys)

	for _, k := range groupKeys {
		fmt.Printf("── %s ──\n", k)
		for _, e := range groups[k] {
			icon := "✅"
			if e.Skipped {
				icon = "⏭️ "
			}
			fmt.Printf("  %s %s\n", icon, e.OutputPath)
			for _, src := range e.Sources {
				fmt.Printf("     ← from %s\n", src)
			}
			for _, n := range e.Notes {
				fmt.Printf("     ← reason: %s\n", n)
			}
		}
		fmt.Println()
	}
	fmt.Printf("(%d output(s) tracked, generated at %s)\n", len(entries), time.Now().UTC().Format(time.RFC3339))
	return nil
}

// loadForgeDescriptor reads gen/forge_descriptor/ into a typed value through
// codegen.LoadDescriptor, which refuses a descriptor that does not match the
// protos on disk. Returns (nil, nil) when the descriptor doesn't exist —
// caller treats that as "no proto data, skip proto-driven explain".
//
// The refusal matters here too: this is the loader `forge project graph` /
// `introspect` use, the inspection commands an agent actually reads.
func loadForgeDescriptor(projectDir string) (*ForgeDescriptor, error) {
	return codegen.LoadDescriptor(projectDir)
}

// classifyGeneratedFile returns (kind, sources, notes) for one tracked
// output file. The pattern matching is intentionally string-shaped — we
// follow forge's directory conventions (handlers/<svc>/_gen.go,
// internal/<pkg>/mock_gen.go, gen/services/<svc>/...) rather than
// re-deriving the call graph through the generators.
func classifyGeneratedFile(rel, projectDir string, svcByName map[string]codegen.ServiceDef, desc *ForgeDescriptor) (kind string, sources []string, notes []string) {
	relSlash := filepath.ToSlash(rel)

	switch {
	// Before the handler case: a mock is also a *_gen.go under internal/handlers/.
	case strings.HasPrefix(relSlash, "internal/handlers/mocks/") && strings.HasSuffix(relSlash, "_mock_gen.go"):
		kind = "service-mock"
		base := strings.TrimSuffix(filepath.Base(relSlash), "_mock_gen.go")
		if svc, ok := svcByName[base]; ok {
			sources = append(sources, svc.ProtoFile)
		}

	case strings.HasPrefix(relSlash, "internal/handlers/") && strings.HasSuffix(relSlash, "_gen.go"):
		kind = "service-handler"
		// internal/handlers/<pkg>/<file>_gen.go → look up the service
		parts := strings.Split(relSlash, "/")
		if len(parts) >= 3 {
			svcPkg := parts[2]
			if svc, ok := svcByName[svcPkg]; ok {
				sources = append(sources, svc.ProtoFile)
				if len(svc.Methods) > 0 {
					rpcs := make([]string, 0, len(svc.Methods))
					for _, m := range svc.Methods {
						rpcs = append(rpcs, m.Name)
					}
					notes = append(notes, fmt.Sprintf("%d RPC(s) declared (%s)", len(rpcs), strings.Join(rpcs, ", ")))
				}
			}
		}

	case strings.HasPrefix(relSlash, "gen/services/"):
		kind = "service-stub"
		// gen/services/<svc>/v1/foo.pb.go → buf-generated from proto
		parts := strings.Split(relSlash, "/")
		if len(parts) >= 3 {
			svcPkg := parts[2]
			if svc, ok := svcByName[svcPkg]; ok {
				sources = append(sources, svc.ProtoFile)
			}
		}

	case strings.HasSuffix(relSlash, "_orm_gen.go") || (strings.HasPrefix(relSlash, "internal/db/") && strings.HasSuffix(relSlash, "_gen.go")):
		kind = "entity-orm"
		// <orm package>/<entity>_orm_gen.go is a projection of the APPLIED
		// schema: db/migrations is the source.
		sources = append(sources, "db/migrations/")
		notes = append(notes, "entity ORM projected from the applied schema (shadow-introspected db/migrations)")

	case strings.HasPrefix(relSlash, "internal/") && (strings.HasSuffix(relSlash, "/mock_gen.go") || strings.HasSuffix(relSlash, "/middleware_gen.go") ||
		strings.HasSuffix(relSlash, "/tracing_gen.go") || strings.HasSuffix(relSlash, "/metrics_gen.go") ||
		strings.HasSuffix(relSlash, "/"+contractsrc.DerivedFileName)):
		kind = "contract"
		// driven by sibling contract.go, or by the //forge:contract type the
		// package's contract_gen.go is derived from
		dir := filepath.Dir(relSlash)
		abs := filepath.Join(projectDir, dir)
		if marked := contractsrc.MarkedTypes(abs); len(marked) > 0 {
			sources = append(sources, filepath.ToSlash(filepath.Join(dir, marked[0].File)))
			notes = append(notes, fmt.Sprintf("contract derived from the //forge:contract type %s", marked[0].Name))
		}
		if _, err := os.Stat(filepath.Join(abs, contractsrc.FileName)); err == nil {
			sources = append(sources, filepath.ToSlash(filepath.Join(dir, contractsrc.FileName)))
		}

	case (strings.HasPrefix(relSlash, config.ConfigPackageInternal+"/") || strings.HasPrefix(relSlash, config.ConfigPackageLegacy+"/")) && strings.HasSuffix(relSlash, "_gen.go"):
		kind = "config"
		if desc != nil {
			for _, c := range desc.Configs {
				notes = append(notes, fmt.Sprintf("config message %s (%d field(s))", c.Name, len(c.Fields)))
			}
		}

	case strings.HasPrefix(relSlash, "frontends/"):
		kind = "frontend"
		// e.g. frontends/web/src/hooks/<svc>-hooks.ts
		base := filepath.Base(relSlash)
		base = strings.TrimSuffix(base, "-hooks.ts")
		base = strings.TrimSuffix(base, ".ts")
		base = strings.TrimSuffix(base, ".tsx")
		for k, svc := range svcByName {
			if strings.Contains(strings.ToLower(base), strings.ToLower(k)) {
				sources = append(sources, svc.ProtoFile)
				break
			}
		}

	case strings.HasPrefix(relSlash, "pkg/app/") && strings.HasSuffix(relSlash, "bootstrap.go"):
		kind = "bootstrap"
		notes = append(notes, "wires every service + every package contract")

	default:
		kind = "other"
	}
	return kind, sources, notes
}
