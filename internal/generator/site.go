package generator

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/internal/templates"
)

// SiteFrontend is the frontend a static site is made of: the app at the
// project root (`forge project new --in-place --kind site`).
type SiteFrontend struct {
	// Name is the forge.Frontend name every env declares it under.
	Name string
	// Type is the KCL forge.Frontend.type: "vite" or "nextjs".
	Type string
	// PublicDir is where its build lands, relative to the root ("dist" for
	// Vite, "out" for a Next.js static export).
	PublicDir string
	// SessionReplay is set only for a freshly generated starter. Adopting
	// existing application code preserves its prior capture intent (off).
	SessionReplay bool
	// DevPort is the fixed port the dev env declares, for an adopted app
	// whose dev server ignores PORT (templates.EnvTemplateData.FrontendDevPort).
	// Zero keeps the resolved port `forge env up` passes as PORT.
	DevPort int
	// BuildCmd is a "static" site's build argv (forge.Frontend.build_cmd),
	// nil for the default `npm run build` or a folder that needs none.
	BuildCmd []string
	// DevCmd is a "static" site's dev server argv (forge.Frontend.dev_cmd);
	// a DevPortToken entry is the dev env's resolved port.
	DevCmd []string
	// Framework names a "static" site's generator for a person ("Astro").
	Framework string
}

// Label is the frontend's framework for a person.
func (fe SiteFrontend) Label() string {
	if fe.Framework != "" {
		return fe.Framework
	}
	return fe.Type
}

// DevPortToken in SiteFrontend.DevCmd stands for the dev env's resolved port.
const DevPortToken = "{port}"

// kclArgv is argv as a KCL list literal; a DevPortToken entry becomes
// portExpr.
func kclArgv(argv []string, portExpr string) string {
	if len(argv) == 0 {
		return ""
	}
	items := make([]string, len(argv))
	for i, a := range argv {
		if a == DevPortToken && portExpr != "" {
			items[i] = portExpr
			continue
		}
		items[i] = fmt.Sprintf("%q", a)
	}
	return "[" + strings.Join(items, ", ") + "]"
}

// WriteSiteScaffold writes a static site's forge files into dir: forge.yaml,
// deploy/kcl/kcl.mod and the dev / staging / prod envs, each declaring the
// root frontend (`path = "."`) and binding it — to its dev server in dev, to
// Reliant Cloud static hosting (forge.OnHosted) in staging and prod.
//
// That is the whole project. A site has no Go module, so there is no
// cmd/, go.mod, proto/, Dockerfile or server to scaffold; every forge
// command reads the absent go.mod (config.ProjectConfig.HasGoModule) and
// skips its Go steps. The frontend's own files are never touched: the app
// was there first and stays exactly as it was.
//
// dir is normally a staging directory the caller merges into the project
// (the in-place rule that an existing file is kept unless --force).
func WriteSiteScaffold(dir, projectName string, harness Harness, fe SiteFrontend) error {
	cfg := config.ProjectConfig{
		Name:         projectName,
		ForgeVersion: buildinfo.Version(),
		Harness:      string(harness.Normalized()),
	}
	data, err := yaml.Marshal(config.NormalizeForWrite(&cfg))
	if err != nil {
		return fmt.Errorf("marshal project config: %w", err)
	}
	header := []byte("# Forge project manifest — see https://github.com/reliant-labs/forge.\n" +
		"# A static site: the frontend at this directory's root and its deploy envs\n" +
		"# (deploy/kcl/<env>/main.k). There is no Go module, so there is no\n" +
		"# module_path (it is required again once the project has a go.mod).\n" +
		"# Everything else is derived from the tree.\n\n")
	if err := writeSiteFile(dir, "forge.yaml", append(header, data...)); err != nil {
		return err
	}

	// The framework memory, for every tool that reads a file (reliant renders
	// it live from the forge binary instead): AGENTS.md is rendered as a
	// SITE's memory — the frontend-only quick reference, not the Go one.
	if err := writeAgentSurfaces(dir, projectName, harness, true); err != nil {
		return err
	}

	// The machine-local state a site's forge commands write (the subset of
	// the service scaffold's .gitignore a site can produce). An in-place
	// adoption merges it into the app's own .gitignore.
	if err := appendSiteGitignore(dir); err != nil {
		return err
	}

	// Secret scanning on every commit, the same gitleaks hook (and pin) a
	// service project's .pre-commit-config.yaml carries. A site has no other
	// guard: no Go lint, and often no CI. An adopted app that already has a
	// .pre-commit-config.yaml keeps its own (the in-place merge never
	// overwrites a file without --force).
	if err := writeSiteFile(dir, ".pre-commit-config.yaml", []byte(sitePreCommitConfig())); err != nil {
		return err
	}

	kclMod, err := templates.DeployTemplates().Render("kcl/kcl.mod.tmpl", struct{ ProjectName string }{projectName})
	if err != nil {
		return fmt.Errorf("render kcl.mod template: %w", err)
	}
	if err := writeSiteFile(dir, filepath.Join("deploy", "kcl", "kcl.mod"), kclMod); err != nil {
		return err
	}
	if err := writeSiteFile(dir, filepath.FromSlash(kclModLockPath), nil); err != nil {
		return err
	}

	envs := append([]string{codegen.DevEnvName}, hostedEnvNames()...)
	for _, env := range envs {
		content, err := templates.DeployTemplates().Render("kcl/frontend-only/main.k.tmpl", templates.EnvTemplateData{
			ProjectName:       projectName,
			EnvName:           env,
			HasFrontend:       true,
			DatabaseDisabled:  true,
			FrontendName:      fe.Name,
			FrontendIdent:     naming.KCLIdentifier(fe.Name),
			FrontendRoutes:    []string{config.RoutesNone},
			FrontendPath:      ".",
			FrontendType:      fe.Type,
			FrontendPublicDir: fe.PublicDir,
			SessionReplay:     fe.SessionReplay,
			FrontendDevPort:   fe.DevPort,
			FrontendBuildCmd:  kclArgv(fe.BuildCmd, ""),
			FrontendDevCmd:    devCmdFor(env, fe),
			SiteURL:           true,
		})
		if err != nil {
			return fmt.Errorf("render %s env: %w", env, err)
		}
		if err := writeSiteFile(dir, filepath.Join("deploy", "kcl", env, "main.k"), content); err != nil {
			return err
		}
	}
	return nil
}

// devCmdFor is the dev env's dev_cmd literal (the port is the env's
// resolved `_<ident>_port`); "" in every other env, which runs no dev server.
func devCmdFor(env string, fe SiteFrontend) string {
	if env != codegen.DevEnvName {
		return ""
	}
	return kclArgv(fe.DevCmd, "str(_"+naming.KCLIdentifier(fe.Name)+"_port)")
}

// sitePreCommitConfig is a static site's .pre-commit-config.yaml: the
// gitleaks hook alone. The site's formatter and linter are the app's own
// (package.json), so forge does not pick them.
func sitePreCommitConfig() string {
	return `# See https://pre-commit.com. Run locally with:
#     pip install pre-commit && pre-commit install
# gitleaks refuses a commit that adds a secret (an API key, a token, a private
# key). Everything in a static site is public once deployed, so a secret
# committed here is a secret published. A false positive: add its fingerprint
# to .gitleaksignore, or a ` + "`gitleaks:allow`" + ` comment on the line.
# ` + "`forge ci secret-scan`" + ` runs the same scan, at the same version, over the
# whole history.
repos:
  - repo: https://github.com/gitleaks/gitleaks
    rev: ` + templates.GitleaksVersion + `
    hooks:
      - id: gitleaks
`
}

// kclModLockPath is the lock KCL's package manager writes beside
// deploy/kcl/kcl.mod when it resolves the module (forge v1.14 and earlier did
// on the first render; the `kcl` CLI still does). A scaffold's kcl.mod has
// no dependencies, so that lock is byte-empty and the same every time; writing
// it with the scaffold puts it in the user's first commit, where a tool that
// would otherwise create it after that commit makes the checkout look dirty
// to the next deploy.
const kclModLockPath = "deploy/kcl/kcl.mod.lock"

// siteGitignore keeps forge's per-developer state out of a site's commits
// while keeping the ledger and ownership records that are shared: the same
// `.forge/*` + re-include shape the service scaffold uses (a `.forge/`
// directory pattern would make the re-includes impossible).
const siteGitignore = `# forge: machine-local state (never committed)
.forge-kcl/
secrets/
.forge/*
!.forge/disowned.json
!.forge/hashes/
!.forge/scaffolded/
!.forge/releases/
!.forge/releases/*.json
!.forge/promotions/
!.forge/promotions/*.jsonl
`

// appendSiteGitignore writes siteGitignore as dir's .gitignore, or appends it
// to the one already there (a greenfield site's starter writes its own first).
func appendSiteGitignore(dir string) error {
	content := []byte(siteGitignore)
	if existing, err := os.ReadFile(filepath.Join(dir, ".gitignore")); err == nil {
		if len(existing) > 0 && existing[len(existing)-1] != '\n' {
			existing = append(existing, '\n')
		}
		content = append(append(existing, '\n'), content...)
	}
	return writeSiteFile(dir, ".gitignore", content)
}

func writeSiteFile(dir, rel string, content []byte) error {
	dest := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if err := atomicfile.WriteFile(dest, content, 0o644); err != nil {
		return fmt.Errorf("write %s: %w", rel, err)
	}
	return nil
}
