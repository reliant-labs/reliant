package templates

import (
	"fmt"
	"strings"

	"github.com/reliant-labs/forge/internal/claimablecaps"
)

// EnvTemplateData is the payload of the env main.k templates
// (deploy/kcl/dev/main.k.tmpl for the local loop, deploy/kcl/cloud/main.k.tmpl
// for staging and prod, which are hosted on the forge control plane). An env
// is a list of per-workload bindings, so the templates hold every binder and
// per-env value; this carries only what they cannot know — including
// Bindings, the one line per workload the generator derives from the
// project's components.
type EnvTemplateData struct {
	// Roots is a composition-graph project: a workload's config env comes
	// from config_gen.workloadEnvMap, which gives one bound to a root
	// (`root = "server"`) exactly what the root reaches.
	Roots       bool
	ProjectName string
	EnvName     string
	// PrimaryWorkload names the workload holding the dev env's
	// `<project>-<env>-api` port key — the port the frontend's dev config
	// reads. The API, `_api` (codegen.APIWorkloadName), unless a caller says
	// otherwise.
	PrimaryWorkload string
	// IngressEnabled wires the dev env's Gateway. A hosted env has no
	// ingress of its own (the platform allocates every public hostname), so
	// the cloud template only points at its ingress.k for a cluster you
	// operate.
	IngressEnabled bool
	HasFrontend    bool
	// NoIdentity leaves out the env's sign-in wiring though it has a
	// frontend: the `identity` declaration and its import, and in dev the
	// identity provider and the mail catcher. Credentialed CORS stays: the
	// frontend's transport sends credentials either way. Set for a project
	// that declares no users (`forge project new --auth-mode none`, or a
	// frontend with no backend).
	// Negative so the zero value keeps every caller's existing render.
	NoIdentity bool
	// NoObservability scaffolds the dev env's local telemetry switched off
	// (`_observability = False`): forge.yaml's `observability` feature is
	// off, so docker-compose.yml carries no ClickStack for it to bind. The
	// dev template only. Negative so the zero value keeps every render.
	NoObservability bool
	// DatabaseDisabled omits database infrastructure in a database-free project.
	DatabaseDisabled bool
	// DatabaseName is the cloud env's ManagedDatabase name. withDefaults
	// derives it from ProjectName (scaffoldDatabaseName).
	DatabaseName string
	FrontendName string
	// FrontendIdent is the KCL identifier of that frontend: the cloud env
	// declares it once as `_<ident>_frontend` and binds it on one line
	// (`_hosted_frontend(_<ident>_frontend)`), the line `forge env new
	// --bind` rewrites.
	FrontendIdent  string
	FrontendRoutes []string
	// FrontendPath is the frontend's directory relative to the project root:
	// frontends/<name> for a scaffolded one, "." for a site adopted in place
	// (`forge project new --in-place --kind site`), whose app IS the root.
	FrontendPath string
	// FrontendType is the KCL forge.Frontend.type to declare ("vite",
	// "nextjs"); empty leaves the schema default (nextjs) implicit.
	FrontendType string
	// FrontendPublicDir is where the static build lands, relative to
	// FrontendPath: "out" for a Next.js static export, "dist" for Vite.
	FrontendPublicDir string
	// SessionReplay opts a newly generated browser starter into recording.
	// False for an existing application adopted without changing its source.
	SessionReplay bool
	// FrontendDevPort, when set, is the fixed port the dev env declares for
	// a frontend whose dev server ignores PORT (an adopted stock Vite app
	// listens on its vite.config `server.port`, or 5173). Zero keeps the
	// resolved, per-checkout port `forge env up` passes as PORT.
	FrontendDevPort int
	// FrontendBuildCmd and FrontendDevCmd are a "static" frontend's
	// build_cmd and dev_cmd as KCL list literals ("" declares none).
	// FrontendDevCmd may reference `_<ident>_port`, which the dev template
	// declares when it is set.
	FrontendBuildCmd string
	FrontendDevCmd   string
	// SiteURL declares the frontend's SITE_URL build variable as a
	// forge.FrontendURL to itself: the origin a static site writes into its
	// canonical link, og:url, robots.txt and sitemap. Set for a static site
	// (WriteSiteScaffold); an app frontend does not read it.
	SiteURL bool
	// Bindings is the body of the env's `_workloads = [...]` list: one
	// `        _<binder>(wl.<ident>)` line per workload. EnvBinding renders one.
	Bindings string
	// APIWorkload is a hosted env's `_api` declaration — the project
	// binary's `server` as the one workload serving every service
	// (codegen.APIWorkloadStanza). The cloud template only.
	APIWorkload string
	// Claimable is a prod env scaffolded for an anonymous deploy (`forge
	// project new --claimable`): `control_plane` declares `claimable = True`
	// and the hosted binder sizes services and jobs to the claimable plan.
	// The cloud template only.
	Claimable bool
	// ClaimableResources is the body of that plan's largest shape as a KCL
	// fw.Resources block (deploy.ClaimableLimitsFallback), filled by withDefaults
	// so the template states no number of its own.
	ClaimableResources string
	// ClaimableShape is that shape for prose ("125m / 256 MiB"), and
	// ClaimableDatabaseStorageGiB the database storage it declares.
	ClaimableShape              string
	ClaimableDatabaseStorageGiB int32
	// ClaimableDBConnections is that database's max_connections, and
	// ClaimableDBPool the pool each workload is held to inside it.
	ClaimableDBConnections int
	ClaimableDBPool        int
	// Capacity floor of the cloud envs' (unused as scaffolded) `_on_cluster`
	// binder.
	Replicas         int
	CPURequest       string
	CPULimit         string
	MemoryRequestMiB int
	MemoryLimitMiB   int
}

// DeclaresIdentity reports whether the env wires sign-in: it has a frontend
// and the project declares users (deploy/kcl/identity.k). The env templates
// gate the identity import, the `identity` line and the dev IdP on it, and
// the frontend itself on HasFrontend.
func (d EnvTemplateData) DeclaresIdentity() bool { return d.HasFrontend && !d.NoIdentity }

// withDefaults fills the capacity floor (prod-shaped, halved for an env
// named staging) and the example workload, so a caller states only what it
// knows.
func (d EnvTemplateData) withDefaults() interface{} {
	if d.PrimaryWorkload == "" {
		d.PrimaryWorkload = "api" // codegen.APIWorkloadName; codegen imports this package
	}
	if d.DatabaseName == "" {
		d.DatabaseName = scaffoldDatabaseName(d.ProjectName, d.PrimaryWorkload)
	}
	if d.FrontendIdent == "" {
		d.FrontendIdent = strings.NewReplacer("-", "_", ".", "_").Replace(d.FrontendName)
	}
	if d.FrontendPath == "" {
		d.FrontendPath = "frontends/" + d.FrontendName
	}
	if d.FrontendPublicDir == "" {
		d.FrontendPublicDir = "out"
	}
	if d.Claimable && d.ClaimableResources == "" {
		// The compiled-in copy of the control plane's caps: a scaffold is
		// written offline, and every deploy check re-reads the published ones.
		// deploy.ClaimableLimitsFallback's numbers, read from the leaf it
		// reads (pkg/deploy would put k8s and the OTLP exporters into every
		// binary that renders a template). The plan has no burst, so the
		// request and the limit are both the cap (ClaimableLimits.Resources).
		caps := claimablecaps.Fallback()
		cpu, mem := caps.WorkloadCPUMillicores, caps.WorkloadMemoryBytes
		d.ClaimableShape = fmt.Sprintf("%dm / %d MiB", cpu, mem>>20)
		d.ClaimableDatabaseStorageGiB = caps.DatabaseDeclaredStorageGiB
		d.ClaimableDBConnections = caps.DatabaseMaxConnections
		d.ClaimableDBPool = claimableDBPool(caps.DatabaseMaxConnections)
		d.ClaimableResources = fmt.Sprintf("    cpuRequestMillicores = %d\n    cpuLimitMillicores = %d\n"+
			"    memoryRequestBytes = forge.mib(%d)\n    memoryLimitBytes = forge.mib(%d)",
			cpu, cpu, mem>>20, mem>>20)
	}
	if d.Replicas == 0 {
		d.Replicas, d.CPURequest, d.CPULimit, d.MemoryRequestMiB, d.MemoryLimitMiB = 3, "0.5", "2.0", 512, 1024
		if d.EnvName == "staging" {
			d.Replicas, d.CPURequest, d.CPULimit, d.MemoryRequestMiB, d.MemoryLimitMiB = 2, "0.25", "1.0", 256, 512
		}
	}
	return d
}

// scaffoldDatabaseName names a cloud env's managed database: the project,
// unless that is the name of a workload the same env scaffolds — the API
// (`api`, codegen.APIWorkloadName, or the caller's primary workload) or the
// migration job (`migrate`, codegen.MigrateWorkloadName). A Workload and a
// ManagedDatabase of one name would share a ServiceAccount, and the platform
// refuses the pair (deploy.CheckDatabaseIdentityNames), so a project named
// `api` gets the database `api-db`.
func scaffoldDatabaseName(project, primaryWorkload string) string {
	switch project {
	case "api", "migrate", primaryWorkload:
		return project + "-db"
	}
	return project
}

// claimableDBPool is the pool a workload of an anonymous deploy may hold
// against its database's max_connections: half of them, since Postgres
// reserves three for the superuser (the platform's instance manager) and the
// migration job needs its own. Measured on the claimable plan (10
// connections): the default pool of 25 failed 2% of creates under 40-way
// load with "too many clients"; 5 failed none.
func claimableDBPool(maxConnections int) int {
	return max(1, maxConnections/2)
}
