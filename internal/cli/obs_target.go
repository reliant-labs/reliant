package cli

// What `forge obs` needs to know about an env before its first request: which
// control plane it declares, which env var names the credential, and the few
// facts backend resolution reads. All of it comes from the env's rendered KCL,
// and a render of a large env is tens of seconds — so a `--backend cloud` read
// that the control plane was going to refuse with a 403 used to spend those
// seconds first (and, in openObsCloud, spend them a second time).
//
// The answer is remembered in .forge/state/obs-target-<env>.json, stamped with
// a fingerprint of everything that decides it: the stat of every file under
// deploy/kcl, forge.yaml and this forge build. A matching stamp is the same
// declaration the render would produce, so the render is skipped; any edit
// changes the stamp and the next command renders (once) and rewrites the file.
// The cache can only cost a render, never a wrong answer: a fingerprint that
// cannot be computed (render options, a fixture render, an unreadable tree)
// disables it.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/buildinfo"
	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/envdoc"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	obsTargetVersion = 12
	// obsTargetMaxAge bounds how long a stamp is trusted even when every input
	// it names is unchanged: a main.k may read a file outside deploy/kcl, which
	// the stamp cannot see.
	obsTargetMaxAge = 6 * time.Hour
	// obsTargetMaxFiles bounds the fingerprint walk: a deploy/kcl tree this
	// large is not a declaration, and hashing it would cost what it saves.
	obsTargetMaxFiles = 4000
)

// obsTarget is an env's observability-relevant declaration.
type obsTarget struct {
	Facts    obsbackend.Facts
	TokenEnv string
}

// Declaration is the control-plane declaration the target carries; nil when the
// env declares none.
func (t obsTarget) Declaration() *cloud.Declaration {
	if strings.TrimSpace(t.Facts.ControlPlane) == "" {
		return nil
	}
	return &cloud.Declaration{Endpoint: t.Facts.ControlPlane, TokenEnv: t.TokenEnv}
}

// obsTargetFromEntities reads the target out of a render.
func obsTargetFromEntities(env string, e *KCLEntities) obsTarget {
	f := obsbackend.Facts{Env: env, HasHosted: e.HasHosted(), HasLocal: e.HasLocal(), ReleaseHealth: e.ReleaseHealth,
		LocalLifecycle: e.Lifecycle == lifecycleLocal || e.Lifecycle == lifecycleEphemeral}
	// The KCL declaration was read, so its uptime checks are the whole list.
	f.UptimeRead, f.UptimeChecks = true, e.UptimeChecks
	serves := len(e.Frontends) > 0
	var runs []string
	namespaces := map[string]bool{}
	for _, w := range e.Workloads {
		if w.OnRuntime(RuntimeCluster) {
			f.HasCluster = true
			if c := w.Runtime.Cluster; c != nil && c.Namespace != "" {
				namespaces[c.Namespace] = true
			} else if e.ClusterTarget != nil && e.ClusterTarget.Namespace != "" {
				namespaces[e.ClusterTarget.Namespace] = true
			}
		}
		switch w.Kind {
		case "cron", "job":
			runs = append(runs, w.Name)
		case "tool":
			// a CLI the project ships, not something the env runs
		default:
			serves = true
		}
		// forge instruments what it builds (serverkit); anything else
		// exports telemetry only if the app does.
		if w.Kind == "service" && w.GoBuild() == nil {
			f.SelfInstrumented = append(f.SelfInstrumented, w.Name)
		}
	}
	f.RPCHosts, f.RPCUnread = rpcHostsOf(e), rpcHostsUnread(e)
	if !serves {
		f.RunWorkloads = runs
	}
	f.Namespaces = slices.Sorted(maps.Keys(namespaces))
	if o := e.Observability; o != nil {
		f.Declared, f.Enabled = true, o.Enabled
		// Container-free: it runs on this machine, with no cluster, no
		// ClickStack declared and no collector port, so nothing here can
		// hold the env's telemetry.
		f.NoLocalStore = f.HasLocal && !f.HasCluster && !e.HasLocalStore() && o.LocalPort == 0
		if d := o.Destination; d != nil {
			f.Destination = &obsbackend.Destination{Endpoint: d.Endpoint, TokenFromControlPlane: d.TokenFromControlPlane}
		}
		f.Read = readSourceOf(o.Read)
	}
	for _, a := range e.AllClientApps() {
		f.ClientApps = append(f.ClientApps, obsbackend.ClientApp{Name: a.Name, Platform: a.Platform, AppID: a.AppID, ReleaseHealth: a.ReleaseHealth, Attestation: a.Attestation})
	}
	t := obsTarget{Facts: f}
	if e.ControlPlane != nil {
		t.Facts.ControlPlane = e.ControlPlane.Endpoint
		t.TokenEnv = e.ControlPlane.TokenEnv
	}
	return t
}

// readSourceOf lowers a rendered Observability.read into the fact Resolve
// reads; nil when none is declared.
func readSourceOf(r *ObservabilityReadEntity) *obsbackend.ReadSource {
	if r == nil || r.Prometheus == nil {
		return nil
	}
	p := r.Prometheus
	src := &obsbackend.PrometheusSource{URL: p.URL, TokenEnv: p.TokenEnv, Tenant: p.Tenant, Selector: p.Selector,
		ServiceLabel: p.Labels.Service, VersionLabel: p.Labels.Version, JudgeBy: p.JudgeBy}
	if src.JudgeBy == "" {
		src.JudgeBy = obsbackend.JudgeByVersion
	}
	return &obsbackend.ReadSource{Prometheus: src, FailOnExplicit: r.FailOnExplicit}
}

// obsTargetFile is the on-disk record. Its own type, so the cache format does
// not move when obsbackend.Facts grows a field.
type obsTargetFile struct {
	Version        int                         `json:"version"`
	At             time.Time                   `json:"at"`
	Fingerprint    string                      `json:"fingerprint"`
	Env            string                      `json:"env"`
	Declared       bool                        `json:"declared,omitempty"`
	Enabled        bool                        `json:"enabled,omitempty"`
	Destination    *obsbackend.Destination     `json:"destination,omitempty"`
	HasHosted      bool                        `json:"has_hosted,omitempty"`
	HasLocal       bool                        `json:"has_local,omitempty"`
	HasCluster     bool                        `json:"has_cluster,omitempty"`
	LocalLifecycle bool                        `json:"local_lifecycle,omitempty"`
	NoLocalStore   bool                        `json:"no_local_store,omitempty"`
	ControlPlane   string                      `json:"control_plane,omitempty"`
	TokenEnv       string                      `json:"token_env,omitempty"`
	Health         *release.ShapeReleaseHealth `json:"release_health,omitempty"`
	// SelfInstrumented is Facts.SelfInstrumented.
	SelfInstrumented []string `json:"self_instrumented,omitempty"`
	// RPCHosts is Facts.RPCHosts.
	RPCHosts []obsbackend.RPCHost `json:"rpc_hosts,omitempty"`
	// RPCUnread is Facts.RPCUnread.
	RPCUnread []string `json:"rpc_unread,omitempty"`
	// RunWorkloads is Facts.RunWorkloads.
	RunWorkloads []string `json:"run_workloads,omitempty"`
	// ClientApps is Facts.ClientApps.
	ClientApps []obsbackend.ClientApp `json:"client_apps,omitempty"`
	// Read is Facts.Read: where its credential comes from, never its value.
	Read *obsbackend.ReadSource `json:"read,omitempty"`
	// Namespaces is Facts.Namespaces.
	Namespaces []string `json:"namespaces,omitempty"`
	// UptimeRead is Facts.UptimeRead.
	UptimeRead bool `json:"uptime_read,omitempty"`
	// UptimeChecks is Facts.UptimeChecks.
	UptimeChecks []release.ShapeUptimeCheck `json:"uptime_checks,omitempty"`
}

func obsTargetPath(projectDir, env string) string {
	return filepath.Join(projectDir, ".forge", "state", "obs-target-"+env+".json")
}

// obsTargetFingerprint stamps the inputs that decide an env's target. "" means
// they cannot be stamped, and the cache must not be used.
func obsTargetFingerprint(projectDir, env string) string {
	if os.Getenv("FORGE_KCL_RENDER_FIXTURE") != "" || len(activeRenderOptionDArgs()) > 0 {
		return ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "v%d\x00%s\x00%s\x00", obsTargetVersion, env, buildinfo.Identity())
	stat := func(path, rel string) bool {
		fi, err := os.Stat(path)
		if err != nil {
			return false
		}
		fmt.Fprintf(h, "%s\x00%d\x00%d\x00", rel, fi.Size(), fi.ModTime().UnixNano())
		return true
	}
	if !stat(filepath.Join(projectDir, "forge.yaml"), "forge.yaml") {
		return ""
	}
	// kcl.mod's forge_projects resolve through go.mod's pins.
	stat(filepath.Join(projectDir, "go.mod"), "go.mod")
	stat(filepath.Join(projectDir, "go.sum"), "go.sum")
	// An env document (deploy/envs/<env>.yaml|.json) declares the env instead
	// of KCL: its presence and its bytes are inputs too, so editing its
	// endpoint, token_env or destination, or adding or removing it,
	// invalidates the cached target.
	for _, p := range envdoc.Candidates(projectDir, env) {
		rel, _ := filepath.Rel(projectDir, p)
		if !stat(p, filepath.ToSlash(rel)) {
			fmt.Fprintf(h, "%s\x00absent\x00", filepath.ToSlash(rel))
		}
	}
	root := filepath.Join(projectDir, "deploy", "kcl")
	// A path dependency (the sibling forge checkout) is KCL the stamp cannot see.
	if mod, err := os.ReadFile(filepath.Join(root, "kcl.mod")); err != nil || kclModHasPathDependency(string(mod)) {
		return ""
	}
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules":
				return fs.SkipDir
			}
			return nil
		}
		if files++; files > obsTargetMaxFiles {
			return fmt.Errorf("deploy/kcl has more than %d files", obsTargetMaxFiles)
		}
		rel, rerr := filepath.Rel(projectDir, path)
		if rerr != nil || !stat(path, filepath.ToSlash(rel)) {
			return fmt.Errorf("cannot stat %s", path)
		}
		return nil
	})
	if err != nil || files == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

var kclPathDependency = regexp.MustCompile(`(^|[\s{,])path\s*=`)

// kclModHasPathDependency reports whether kcl.mod names a dependency by local
// path.
func kclModHasPathDependency(mod string) bool {
	for _, line := range strings.Split(mod, "\n") {
		if line = strings.TrimSpace(line); !strings.HasPrefix(line, "#") && kclPathDependency.MatchString(line) {
			return true
		}
	}
	return false
}

func obsTargetCacheable(env string) bool {
	return env != "" && !strings.ContainsAny(env, `/\`) && env != "." && env != ".."
}

func readObsTarget(projectDir, env, fingerprint string) (obsTarget, bool) {
	if fingerprint == "" || !obsTargetCacheable(env) {
		return obsTarget{}, false
	}
	data, err := os.ReadFile(obsTargetPath(projectDir, env))
	if err != nil {
		return obsTarget{}, false
	}
	var f obsTargetFile
	if json.Unmarshal(data, &f) != nil || f.Version != obsTargetVersion || f.Fingerprint != fingerprint || f.Env != env {
		return obsTarget{}, false
	}
	if age := time.Since(f.At); age < 0 || age > obsTargetMaxAge {
		return obsTarget{}, false
	}
	return obsTarget{
		TokenEnv: f.TokenEnv,
		Facts: obsbackend.Facts{
			Env: env, Declared: f.Declared, Enabled: f.Enabled, Destination: f.Destination,
			HasHosted: f.HasHosted, HasLocal: f.HasLocal, HasCluster: f.HasCluster, LocalLifecycle: f.LocalLifecycle, NoLocalStore: f.NoLocalStore, ControlPlane: f.ControlPlane, ReleaseHealth: f.Health,
			SelfInstrumented: f.SelfInstrumented, RPCHosts: f.RPCHosts, RPCUnread: f.RPCUnread, RunWorkloads: f.RunWorkloads, ClientApps: f.ClientApps, Read: f.Read,
			Namespaces: f.Namespaces, UptimeRead: f.UptimeRead, UptimeChecks: f.UptimeChecks,
		},
	}, true
}

// writeObsTarget records t. Best-effort: a cache that cannot be written costs
// the next command a render, and must never fail this one.
func writeObsTarget(projectDir, env, fingerprint string, t obsTarget) {
	if fingerprint == "" || !obsTargetCacheable(env) {
		return
	}
	data, err := json.Marshal(obsTargetFile{
		Version: obsTargetVersion, At: time.Now().UTC(), Fingerprint: fingerprint, Env: env,
		Declared: t.Facts.Declared, Enabled: t.Facts.Enabled, Destination: t.Facts.Destination,
		HasHosted: t.Facts.HasHosted, HasLocal: t.Facts.HasLocal, HasCluster: t.Facts.HasCluster, LocalLifecycle: t.Facts.LocalLifecycle, NoLocalStore: t.Facts.NoLocalStore, ControlPlane: t.Facts.ControlPlane, TokenEnv: t.TokenEnv,
		Health: t.Facts.ReleaseHealth, SelfInstrumented: t.Facts.SelfInstrumented, RPCHosts: t.Facts.RPCHosts, RPCUnread: t.Facts.RPCUnread, RunWorkloads: t.Facts.RunWorkloads, ClientApps: t.Facts.ClientApps,
		Read: t.Facts.Read, Namespaces: t.Facts.Namespaces, UptimeRead: t.Facts.UptimeRead, UptimeChecks: t.Facts.UptimeChecks,
	})
	if err != nil {
		return
	}
	path := obsTargetPath(projectDir, env)
	if os.MkdirAll(filepath.Dir(path), 0o755) != nil {
		return
	}
	_ = atomicfile.WriteFile(path, data, 0o644)
}

// obsTargetLast shares one process's answers, keyed by the fingerprint they were
// read under.
var (
	obsTargetMu    sync.Mutex
	obsTargetLast  = map[string]obsTarget{}
	obsTargetKeyOf = func(projectDir, env, fingerprint string) string {
		return projectDir + "\x00" + env + "\x00" + fingerprint
	}
)

// resolveObsTarget returns env's target: from the stamped cache when the
// declaration has not changed, else by rendering it (and stamping the result).
// Within a process the answer is shared, so a verb that asks twice — backend
// resolution, then opening the backend — renders at most once.
func resolveObsTarget(ctx context.Context, env string) (obsTarget, error) {
	dir, cfg, err := loadDeclarationConfig()
	return resolveObsTargetOf(ctx, dir, cfg, err, env)
}

// resolveObsTargetIn is resolveObsTarget for the project at projectDir (the
// directory holding its forge.yaml), whatever directory forge runs from: a
// verb acting on a tree it was named resolves that tree's envs, never the
// caller's.
func resolveObsTargetIn(ctx context.Context, projectDir, env string) (obsTarget, error) {
	cfg, err := loadProjectConfigFrom(filepath.Join(projectDir, defaultProjectConfigFile))
	return resolveObsTargetOf(ctx, projectDir, cfg, err, env)
}

// resolveObsTargetOf is env's target in the project at dir ("" when there is
// no forge.yaml), whose forge.yaml loaded as cfg or failed with loadErr.
func resolveObsTargetOf(ctx context.Context, dir string, cfg *config.ProjectConfig, loadErr error, env string) (obsTarget, error) {
	// An env forge.yaml (or --project, in a repo with no forge files)
	// declares has no KCL to render: the seam lowers it into the same target.
	if t, ok, err := declaredObsTargetOf(dir, cfg, loadErr, env); err != nil || ok {
		return t, err
	}
	projectDir := dir
	if projectDir == "" {
		projectDir = "." // no forge.yaml: as projectDirForKCL
	}
	fp := obsTargetFingerprint(projectDir, env)
	key := obsTargetKeyOf(projectDir, env, fp)
	if fp != "" {
		obsTargetMu.Lock()
		t, ok := obsTargetLast[key]
		obsTargetMu.Unlock()
		if ok {
			return t, nil
		}
		if t, ok := readObsTarget(projectDir, env, fp); ok {
			remember(key, t)
			return t, nil
		}
	}
	// Not stamped: this command's render may carry options of its own (a dev
	// stack's), which the fingerprint does not name.
	if e := renderedEnvFrom(ctx, env); e != nil {
		return obsTargetFromEntities(env, e), nil
	}
	e, err := RenderKCL(ctx, projectDir, env)
	if err != nil {
		return obsTarget{}, err
	}
	t := obsTargetFromEntities(env, e)
	if fp != "" {
		writeObsTarget(projectDir, env, fp, t)
		remember(key, t)
	}
	return t, nil
}

type renderedEnvKey struct{ env string }

// withRenderedEnv returns ctx carrying the project's env as this command has
// already rendered it, for resolveObsTarget to read instead of rendering it
// again.
func withRenderedEnv(ctx context.Context, env string, e *KCLEntities) context.Context {
	if e == nil {
		return ctx
	}
	return context.WithValue(ctx, renderedEnvKey{env}, e)
}

func renderedEnvFrom(ctx context.Context, env string) *KCLEntities {
	e, _ := ctx.Value(renderedEnvKey{env}).(*KCLEntities)
	return e
}

func remember(key string, t obsTarget) {
	obsTargetMu.Lock()
	obsTargetLast[key] = t
	obsTargetMu.Unlock()
}

// declaredObsTarget answers env from the env-declaration seam
// (env_declaration.go) when forge.yaml `envs:` or `forge obs --project`
// declares it; ok=false leaves it to the KCL render. A forge.yaml that does not
// load is left to the render too, which reports it the way it always has.
func declaredObsTarget(env string) (obsTarget, bool, error) {
	dir, cfg, err := loadDeclarationConfig()
	return declaredObsTargetOf(dir, cfg, err, env)
}

// declaredObsTargetOf is declaredObsTarget for the project at dir, whose
// forge.yaml loaded as cfg or failed with err (loadDeclarationConfig's
// results).
func declaredObsTargetOf(dir string, cfg *config.ProjectConfig, err error, env string) (obsTarget, bool, error) {
	if err != nil && strings.TrimSpace(obsProjectFlag) == "" {
		return obsTarget{}, false, nil
	}
	if err != nil {
		return obsTarget{}, false, err
	}
	d, err := declareEnv(dir, cfg, env)
	if err != nil {
		return obsTarget{}, false, err
	}
	switch d.Source {
	case envDeclYAML, envDeclFlags:
		return yamlObsTarget(d), true, nil
	}
	return obsTarget{}, false, nil
}
