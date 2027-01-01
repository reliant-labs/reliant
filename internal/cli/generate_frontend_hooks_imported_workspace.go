package cli

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/naming"
)

type workspaceImportedModule struct {
	frontend string
	imp      config.ImportedHooks
	subRel   string
	hooks    []workspaceImportedHook
}

type workspaceImportedHook struct {
	rel      string
	service  string
	data     codegen.FrontendHookTemplateData
	preserve bool
}

type workspaceImportedPaths struct {
	files map[string]string
	dirs  map[string]bool
}

// Record both files and their directories: a nested gen_dir must not turn a
// previous planned file into a directory (in either order). Fold the path as
// a checkout can later be used on a case- or normalization-insensitive disk.
func (p workspaceImportedPaths) claim(rel, service string) error {
	key := norm.NFC.String(cases.Fold().String(rel))
	if previous, ok := p.files[key]; ok {
		return fmt.Errorf("imported hook %s for %s collides with %s; choose distinct gen_dir values or service codegen names", rel, service, previous)
	}
	if p.dirs[key] {
		return fmt.Errorf("imported hook %s for %s is also a planned hooks directory; choose a different gen_dir", rel, service)
	}
	for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
		if previous, ok := p.files[dir]; ok {
			return fmt.Errorf("imported hook %s for %s has a parent directory also planned as file %s; choose a different gen_dir", rel, service, previous)
		}
		p.dirs[dir] = true
	}
	p.files[key] = fmt.Sprintf("%s for %s", rel, service)
	return nil
}

func generateWorkspaceImportedHooks(cfg *config.ProjectConfig, projectDir string, cs *checksums.FileChecksums, extract func(string, string) ([]codegen.ServiceDef, error)) error {
	// This preflight is scoped to imported hooks. Independent shared workspace
	// generation can already have run; it is not part of this write plan.
	plan, err := planWorkspaceImportedHooks(cfg, projectDir, cs, extract)
	if err != nil {
		return err
	}
	tmpl, err := parseHooksTemplate()
	if err != nil {
		return err
	}
	for _, m := range plan {
		n := 0
		for _, hook := range m.hooks {
			if hook.preserve {
				checksums.MarkTier1Target(hook.rel)
				continue
			}
			var buf bytes.Buffer
			if err := tmpl.Execute(&buf, hook.data); err != nil {
				return fmt.Errorf("render hooks for %s: %w", hook.service, err)
			}
			reportHookFlips(projectDir, hook.rel, hook.data)
			// The protobuf is the source: refresh a pristine older render, but
			// do not force over edits. The opt-in preflight refuses unowned files.
			out, err := checksums.WriteDerivedFileOutcome(projectDir, hook.rel, buf.Bytes(), cs, false)
			if err != nil {
				return fmt.Errorf("write hooks file %s: %w", hook.rel, err)
			}
			if out.Wrote {
				n++
			}
		}
		fmt.Printf("  ✅ Generated %d imported hook file(s) for frontend %s (%s → %s/)\n", n, m.frontend, m.imp.ProtoRoot, filepath.ToSlash(m.subRel))
		if n > 0 {
			fmt.Printf("  ℹ️  frontend %s: imported starter tests are not scaffolded in adopted workspaces; write app-owned tests using your own transport and test utilities\n", m.frontend)
		}
	}
	return nil
}

func workspaceImportedModules(cfg *config.ProjectConfig, projectDir, realRoot string) ([]workspaceImportedModule, error) {
	var modules []workspaceImportedModule
	for _, fe := range cfg.Frontends {
		if len(fe.ImportedHooks) == 0 {
			continue
		}
		feDir, ok := fe.Dir(projectDir)
		if !ok {
			return nil, fmt.Errorf("frontend %s: imported_hooks requires a frontend directory inside the project", fe.Name)
		}
		hooksRel := filepath.Join(feDir, "src", "hooks")
		if skipExcludedDir(projectDir, hooksRel) {
			continue
		}
		start := len(modules)
		for _, imp := range fe.ImportedHooks {
			genDir := filepath.FromSlash(imp.GenDir)
			if !filepath.IsLocal(genDir) || filepath.Clean(genDir) == "." {
				return nil, fmt.Errorf("frontend %s: gen_dir %q must name a directory under %s", fe.Name, imp.GenDir, filepath.ToSlash(hooksRel))
			}
			subRel := filepath.Join(hooksRel, genDir)
			if !skipExcludedDir(projectDir, subRel) {
				modules = append(modules, workspaceImportedModule{frontend: fe.Name, imp: imp, subRel: subRel})
			}
		}
		if len(modules) == start {
			continue
		}
		if !fe.Adopted || !strings.EqualFold(fe.Type, "vite-spa") {
			return nil, fmt.Errorf("package.json forge.imported_hooks is not supported with frontend workspaces for frontend %s: only adopted Vite frontends are supported", fe.Name)
		}
		if err := requireWorkspaceImportedSeam(realRoot, fe.Name, feDir); err != nil {
			return nil, err
		}
	}
	return modules, nil
}

func requireWorkspaceImportedSeam(realRoot, frontend, feDir string) error {
	seam := filepath.ToSlash(filepath.Join(feDir, "src", "lib", "connect.ts"))
	_, err := workspaceImportedRegularFile(realRoot, seam)
	if os.IsNotExist(err) {
		return fmt.Errorf("frontend %s: imported_hooks requires an existing owned %s exporting connectClient and routing each imported service to its own origin; forge will not invent an origin", frontend, seam)
	}
	if err != nil {
		return fmt.Errorf("frontend %s: inspect owned connect seam %s: %w", frontend, seam, err)
	}
	return nil
}

func planWorkspaceImportedHooks(cfg *config.ProjectConfig, projectDir string, cs *checksums.FileChecksums, extract func(string, string) ([]codegen.ServiceDef, error)) ([]workspaceImportedModule, error) {
	realRoot, err := filepath.EvalSymlinks(projectDir)
	if err != nil {
		return nil, err
	}
	modules, err := workspaceImportedModules(cfg, projectDir, realRoot)
	if err != nil {
		return nil, err
	}
	descriptors := map[string][]codegen.ServiceDef{}
	paths := workspaceImportedPaths{files: map[string]string{}, dirs: map[string]bool{}}
	for i := range modules {
		m := &modules[i]
		services, seen := descriptors[m.imp.ProtoRoot]
		if !seen {
			services, err = extract(projectDir, m.imp.ProtoRoot)
			if err != nil {
				return nil, fmt.Errorf("frontend %s: imported_hooks %s: %w", m.frontend, m.imp.ProtoRoot, err)
			}
			descriptors[m.imp.ProtoRoot] = services
		}
		reportUnknownImportedServices(config.FrontendConfig{Name: m.frontend}, m.imp, services)
		for _, svc := range services {
			hook, err := planWorkspaceImportedHook(projectDir, realRoot, m, svc, cs, paths)
			if err != nil {
				return nil, fmt.Errorf("frontend %s: %w", m.frontend, err)
			}
			if hook.rel != "" {
				m.hooks = append(m.hooks, hook)
			}
		}
	}
	return modules, nil
}

func planWorkspaceImportedHook(projectDir, realRoot string, m *workspaceImportedModule, svc codegen.ServiceDef, cs *checksums.FileChecksums, paths workspaceImportedPaths) (workspaceImportedHook, error) {
	service := qualifiedServiceName(svc)
	if !m.imp.WantsService(service) {
		return workspaceImportedHook{}, nil
	}
	fileName := naming.ServiceHookFile(svc.GenName())
	if !filepath.IsLocal(fileName) || filepath.Base(fileName) != fileName {
		return workspaceImportedHook{}, fmt.Errorf("imported service %s has invalid hook file name %q", service, fileName)
	}
	rel := filepath.ToSlash(filepath.Join(m.subRel, fileName))
	if checksums.SkipExcluded(projectDir, rel) {
		return workspaceImportedHook{}, nil
	}
	data, err := importedServiceHookData(svc, projectDir, m.imp)
	if err != nil || len(data.Methods) == 0 {
		return workspaceImportedHook{}, err
	}
	if err := paths.claim(rel, service); err != nil {
		return workspaceImportedHook{}, err
	}
	preserve, err := preflightWorkspaceImportedOutput(projectDir, realRoot, rel, cs)
	if err != nil {
		return workspaceImportedHook{}, fmt.Errorf("imported hook %s: %w", rel, err)
	}
	return workspaceImportedHook{rel: rel, service: service, data: data, preserve: preserve}, nil
}

func preflightWorkspaceImportedOutput(projectDir, realRoot, rel string, cs *checksums.FileChecksums) (preserve bool, err error) {
	if checksums.WriteBlocked(rel) {
		return true, nil
	}
	abs, err := workspaceImportedRegularFile(realRoot, rel)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if err == nil && cs.IsDisowned(rel) {
		return true, nil
	}
	if checksums.ScaffoldRecorded(projectDir, rel) {
		return false, fmt.Errorf("path is app-owned (recorded as scaffold-once); choose a different gen_dir")
	}
	if os.IsNotExist(err) {
		return false, nil // new file, or a deleted disown handed back to Forge
	}
	content, err := os.ReadFile(abs)
	if err != nil {
		return false, err
	}
	switch checksums.ClassifyPath(projectDir, rel, content) {
	case checksums.Pristine:
		return false, nil
	case checksums.Modified:
		return false, fmt.Errorf("file has edits or an unverified Forge stamp; move it aside or disown it before regenerating")
	default:
		return false, fmt.Errorf("file is app-owned (no Forge stamp); move it aside or choose a different gen_dir")
	}
}

// workspaceImportedRegularFile checks every existing path component from the
// canonical project root, rejecting aliases even when they point inside the
// project: the declared frontend owns its own paths, not a sibling's. It
// returns an fs.ErrNotExist error for an absent leaf or ancestor. Like other
// generate preflights it checks the on-disk layout, not concurrent file moves.
func workspaceImportedRegularFile(realRoot, rel string) (string, error) {
	local := filepath.FromSlash(rel)
	if !filepath.IsLocal(local) || filepath.Clean(local) == "." {
		return "", fmt.Errorf("not a project-relative file")
	}
	parts := strings.Split(filepath.Clean(local), string(filepath.Separator))
	p := realRoot
	for i, part := range parts {
		p = filepath.Join(p, part)
		info, err := os.Lstat(p)
		if os.IsNotExist(err) {
			return "", fs.ErrNotExist
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%s must not contain a symlink (%s)", rel, filepath.ToSlash(filepath.Join(parts[:i+1]...)))
		}
		if i < len(parts)-1 && !info.IsDir() {
			return "", fmt.Errorf("%s has a non-directory parent (%s)", rel, filepath.ToSlash(filepath.Join(parts[:i+1]...)))
		}
		if i == len(parts)-1 && !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s must be a regular file", rel)
		}
	}
	return p, nil
}
