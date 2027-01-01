package generator

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/reliant-labs/forge/internal/codegen"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/naming"
	"github.com/reliant-labs/forge/internal/templates"
)

// The env main.k templates, by the shape of env they render.
const (
	devEnvTemplate          = "kcl/dev/main.k.tmpl"
	cloudEnvTemplate        = "kcl/cloud/main.k.tmpl"
	frontendOnlyEnvTemplate = "kcl/frontend-only/main.k.tmpl"
	envBaseTemplate         = "kcl/base/env.k.tmpl"
)

// envShape is what the env templates need to know about a project. Two lanes
// derive it: the scaffold, from what the ProjectGenerator is about to write
// (ProjectGenerator.envShape), and an existing project, from its tree
// (envShapeFromTree), so `forge env new` renders a deployed env exactly as
// `forge project new` would have.
type envShape struct {
	Name   string
	Module string
	// Born is the project's component set: what each env binds.
	Born       codegen.Inventory
	Migrations bool
	// HasDatabase: the envs declare a database and `_api` reads its URL.
	HasDatabase bool
	// Roots: the project composes with the graph (base/env.k's config env).
	Roots          bool
	FrontendName   string
	FrontendRoutes []string
	// Identity: the project declares users (deploy/kcl/identity.k).
	Identity      bool
	Observability bool
	// Claimable sizes prod for an anonymous deploy (`project new --claimable`).
	Claimable bool
}

func (s envShape) hasBackend() bool { return len(s.Born) > 0 || s.Migrations }

// template is the main.k template env renders from: the local loop for dev,
// the deployed (hosted-first) shape for any other env, and the static-site
// shape for a project with neither a backend nor a database.
func (s envShape) template(env string) string {
	switch {
	case !s.hasBackend() && !s.HasDatabase:
		return frontendOnlyEnvTemplate
	case env == codegen.DevEnvName:
		return devEnvTemplate
	default:
		return cloudEnvTemplate
	}
}

// data is the template payload for env.
func (s envShape) data(env string) templates.EnvTemplateData {
	hasFrontend := s.FrontendName != ""
	return templates.EnvTemplateData{
		// A graph-composed project's API is bound to the `server` root,
		// and its env is what that root reaches.
		Roots:       s.Roots,
		ProjectName: s.Name,
		EnvName:     env,
		// The API holds the dev env's `-api` port key in every project,
		// born with a service or not: the frontend's dev config reads that
		// key, and `_api` is what serves it.
		PrimaryWorkload: codegen.APIWorkloadName,
		IngressEnabled:  s.hasBackend(),
		HasFrontend:     hasFrontend,
		NoIdentity:      !s.Identity,
		// The dev env's `_observability` follows the feature, as
		// docker-compose.yml's telemetry services do.
		NoObservability:  !s.Observability,
		SessionReplay:    hasFrontend,
		FrontendName:     s.FrontendName,
		FrontendIdent:    naming.KCLIdentifier(s.FrontendName),
		FrontendRoutes:   s.FrontendRoutes,
		Bindings:         scaffoldEnvBindings(env, s.Born, s.Migrations),
		APIWorkload:      codegen.APIWorkloadStanzaFor(s.Module, s.Name, s.HasDatabase),
		DatabaseDisabled: !s.HasDatabase,
		// Only prod is the anonymous env: an anonymous deploy is the
		// project's one public deploy, and staging stays an ordinary
		// signed-in env.
		Claimable: s.Claimable && env == "prod",
	}
}

// DeployedFrontend is a frontend the deployed env template can declare: the
// scaffold's own shape — a static Next.js export at frontends/<Name>,
// published from out/ — named and routed as the env it is derived from
// declares it. The caller reads it off that env and refuses what this shape
// cannot carry (another path, type or public_dir, a source pin).
type DeployedFrontend struct {
	Name   string
	Routes []string
}

// envShapeFromTree derives an existing project's envShape from its tree and
// forge.yaml, with the scaffold's own rules (generateKCLDeploy). The frontend
// is the one the env it derives from declares, not forge.yaml's inventory,
// which is codegen's view of the frontends rather than where they deploy.
func envShapeFromTree(projectDir string, cfg *config.ProjectConfig, frontends []DeployedFrontend) envShape {
	s := envShape{
		Name:          cfg.Name,
		Module:        cfg.ModulePath,
		Born:          codegen.DiscoverProjectComponents(projectDir, cfg.Name),
		Migrations:    cfg.Features.MigrationsEnabled(),
		Roots:         codegen.GraphComposition(projectDir),
		Observability: cfg.Features.ObservabilityEnabled(),
	}
	if len(frontends) > 0 {
		s.FrontendName = frontends[0].Name
		s.FrontendRoutes = slices.Clone(frontends[0].Routes)
	}
	hasFrontend := s.FrontendName != ""
	s.HasDatabase = s.Migrations || cfg.Features.ORMEnabled() || (len(s.Born) > 0 && hasFrontend)
	s.Identity = hasFrontend && s.hasBackend() && codegen.ProjectDeclaresIdentity(projectDir)
	return s
}

// EnvFile is one file of a rendered env, relative to deploy/kcl/.
type EnvFile struct {
	Rel     string
	Content []byte
	// Shared marks a file every deployed env imports (deploy/kcl/base/env.k):
	// written only when absent, since the project owns the one it has.
	Shared bool
}

// RenderDeployedEnv renders a NEW deployed env named env for an existing
// project: the files `forge project new` writes for staging and prod — its
// main.k, the ingress overrides when the scaffold has them for that name, and
// the shared deploy/kcl/base/env.k it binds through — derived from the
// project's tree rather than copied from a sibling. Every workload binds
// hosted, as a scaffolded deployed env does; rebinding is a line edit.
// frontends are the env's frontends (at most one: the template declares one).
//
// It is how `forge env new --shape deployed` makes a deployed env from a
// local one (a project born with `forge project new --envs dev`): a copy of
// dev would carry its local lifecycle, its k3d cluster and its host-process
// infrastructure.
func RenderDeployedEnv(projectDir string, cfg *config.ProjectConfig, env string, frontends []DeployedFrontend) ([]EnvFile, error) {
	if env == codegen.DevEnvName {
		return nil, fmt.Errorf("%s is the local loop, not a deployed env", env)
	}
	if len(frontends) > 1 {
		return nil, fmt.Errorf("the deployed env template declares one frontend, and %d were given", len(frontends))
	}
	s := envShapeFromTree(projectDir, cfg, frontends)
	data := s.data(env)
	tmpl := s.template(env)
	main, err := templates.DeployTemplates().Render(tmpl, data)
	if err != nil {
		return nil, fmt.Errorf("render %s for %s: %w", tmpl, env, err)
	}
	files := []EnvFile{{Rel: filepath.Join(env, "main.k"), Content: main}}
	if s.hasBackend() && slices.Contains(hostedEnvNames(), env) {
		ing, err := templates.DeployTemplates().Render("kcl/"+env+"/ingress.k.tmpl", struct{ ProjectName string }{s.Name})
		if err != nil {
			return nil, fmt.Errorf("render %s/ingress.k: %w", env, err)
		}
		files = append(files, EnvFile{Rel: filepath.Join(env, "ingress.k"), Content: ing})
	}
	if tmpl == cloudEnvTemplate {
		base, err := templates.DeployTemplates().Render(envBaseTemplate, data)
		if err != nil {
			return nil, fmt.Errorf("render base/env.k: %w", err)
		}
		files = append(files, EnvFile{Rel: filepath.Join("base", "env.k"), Content: base, Shared: true})
	}
	return files, nil
}

// LocalEnvLifecycle reports whether an env's main.k declares itself the local
// loop (`lifecycle = "local"`): an env forge applies directly to a cluster it
// created on this machine, with its infrastructure run as host processes.
// Such an env is no template for a deployed one.
func LocalEnvLifecycle(mainK string) bool { return localLifecycleRe.MatchString(mainK) }

var localLifecycleRe = regexp.MustCompile(`(?m)^\s*lifecycle\s*=\s*"local"`)
