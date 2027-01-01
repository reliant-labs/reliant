package obsbackend

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/devtelemetry"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
	"github.com/reliant-labs/forge/pkg/releasehealth"
)

// Facts are what an env's resolved KCL says about where its telemetry goes
// (`forge env shape`): the whole input of [Resolve]. The CLI extracts them from
// the rendered entities, so this package never learns the render's types.
type Facts struct {
	Env string
	// Declared is false when the env has no observability block at all;
	// Enabled is the block's own switch.
	Declared, Enabled bool
	// Destination is the env's declared telemetry destination; nil sends
	// host processes to the local ClickStack.
	Destination *Destination
	// HasHosted is true when anything in the env is bound to forge.OnHosted.
	HasHosted bool
	// HasLocal is true when a workload of the env runs on this machine (host
	// process or docker compose): only then can the local ClickStack hold its
	// telemetry. An env whose workloads all deploy to a cluster has none.
	HasLocal bool
	// HasCluster is true when a workload deploys to a declared cluster.
	// Without local workloads, its services are reached through ControlPlane,
	// not through this machine's ClickStack. It does not imply hosted runtime.
	HasCluster bool
	// NoLocalStore is true for a container-free env: it declares no local
	// ClickStack and no collector port (host processes and forge.HostInfra
	// only), so nothing on this machine holds its telemetry. Its local
	// fallback exports nothing, and a local query has nothing to read.
	NoLocalStore bool
	// LocalLifecycle is the env's explicit local/ephemeral lifecycle. Local
	// host processes may share that scratch env with a developer's cluster.
	LocalLifecycle bool
	// ControlPlane is the env's control_plane endpoint; "" when it declares none.
	ControlPlane string
	// ReleaseHealth is the env's recorded release-health policy; nil means
	// every default.
	ReleaseHealth *release.ShapeReleaseHealth
	// SelfInstrumented names the env's services forge did not build (a
	// DockerBuild or ShellBuild of an app in any language, a third-party
	// image): their traces, logs and metrics exist only if the app exports
	// them. `forge obs check` names them when it saw no request telemetry.
	SelfInstrumented []string
	// RPCHosts are the env's long-running workloads, with whose code each runs. `forge obs
	// removed-rpcs` reads it to tell a silent service that could have served
	// an rpc from one that could not. Empty for an env declared without
	// workloads.
	RPCHosts []RPCHost
	// RPCUnread names what else the env runs ("Deployment/temporal",
	// "HelmChart/redis") that the declaration does not tie to the project's
	// code either way.
	RPCUnread []string
	// RunWorkloads names the env's crons and jobs when they are all it runs
	// (no service, worker, operator or frontend): such an env serves no
	// requests, so `forge obs check` judges it by their runs
	// (pkg/releasehealth runs.go). Empty for every other env.
	RunWorkloads []string
	// ClientApps are the mobile apps the env declares (forge.ClientApp):
	// their service names, platforms and app ids.
	ClientApps []ClientApp
	// DevTelemetry is where `forge env up` decided this env's telemetry goes
	// (.forge/obs/backend-<env>.json); nil when it recorded nothing. A
	// recorded "cloud" is read back rather than re-derived from whoever is
	// signed in now.
	DevTelemetry *devtelemetry.Record
	// Read is Observability.read: a store the env's operators run that
	// `forge obs` queries directly; nil when none is declared.
	Read *ReadSource
	// Namespaces are the namespaces the env's cluster workloads run in,
	// sorted: where a read source's workload restarts are read.
	Namespaces []string
	// UptimeRead is true when the env's KCL declaration was read, so
	// UptimeChecks is its whole list of uptime checks (the declared ones and
	// the ones forge derives for a hosted env) and an empty one means none.
	// `forge obs uptime` lists a declared check that has no probe yet.
	UptimeRead   bool
	UptimeChecks []release.ShapeUptimeCheck
}

// RPCHost is a service of an env and what its declaration says about the code
// it runs. With none of Foreign, Repo and Context set, it may run
// anything of the project.
type RPCHost struct {
	// Service is the service.name its telemetry carries.
	Service string `json:"service"`
	// Hosted is true when the control plane runs it (forge.OnHosted).
	Hosted bool `json:"hosted,omitempty"`
	// Foreign is true when it runs no Go code: its image is built by a stack
	// recipe of another language.
	Foreign bool `json:"foreign,omitempty"`
	// Main is the main package it runs, a project-relative directory, when
	// forge builds it (GoBuild).
	Main string `json:"main,omitempty"`
	// Repo is the repository it is built from, "github.com/acme/api".
	Repo string `json:"repo,omitempty"`
	// Context is the project subdirectory its image is built from: the docker
	// context, or the frontend whose Dockerfile it is.
	Context string `json:"context,omitempty"`
	// Dockerfile is the selected project-relative Dockerfile. Empty means its
	// contents are unavailable (for example, a separately sourced Dockerfile).
	Dockerfile string `json:"dockerfile,omitempty"`
	// BuildArgs is true when the docker build is handed build arguments,
	// which may change the images its Dockerfile starts from.
	BuildArgs bool `json:"build_args,omitempty"`
	// Object is the raw object it is a container of, "Deployment/admin", when
	// it is not a forge.Workload.
	Object string `json:"object,omitempty"`
}

// Destination is Observability.destination.
type Destination struct {
	Endpoint string
	// TokenFromControlPlane marks the destination as the Reliant control
	// plane's own telemetry intake.
	TokenFromControlPlane bool
}

// ReadSource is Observability.read (forge.ObservabilityRead): where `forge
// obs check` reads an env's telemetry when no Reliant control plane stores
// it. It names where a credential comes from, never its value.
type ReadSource struct {
	// Prometheus is a PromQL HTTP API (forge.PrometheusRead).
	Prometheus *PrometheusSource `json:"prometheus,omitempty"`
	// FailOnExplicit are the finding codes the env's release_health.fail_on
	// names itself rather than by default: a check the source cannot answer
	// holds the verdict only when it is one of them (selfhosted-metrics
	// decision 4).
	FailOnExplicit []string `json:"fail_on_explicit,omitempty"`
}

// PrometheusSource is forge.PrometheusRead.
type PrometheusSource struct {
	// URL is the server's base URL.
	URL string `json:"url"`
	// TokenEnv names the environment variable holding the bearer token; ""
	// sends none.
	TokenEnv string `json:"token_env,omitempty"`
	// Tenant is sent as X-Scope-OrgID (Mimir, Cortex); "" sends none.
	Tenant string `json:"tenant,omitempty"`
	// Selector are label = value matchers every query carries.
	Selector map[string]string `json:"selector,omitempty"`
	// ServiceLabel and VersionLabel name the labels carrying a series'
	// service and release version.
	ServiceLabel string `json:"service_label"`
	VersionLabel string `json:"version_label"`
	// JudgeBy is JudgeByVersion or JudgeByTime: what a series without the
	// version label is judged by.
	JudgeBy string `json:"judge_by"`
}

// What a series without the version label is judged by
// (forge.PrometheusRead.judge_by, selfhosted-metrics decision 5).
const (
	// JudgeByVersion: a version-scoped check is not evaluated for it.
	JudgeByVersion = "version"
	// JudgeByTime: it is judged by the time window alone, and the report
	// says so.
	JudgeByTime = "time"
)

// ReadPrometheus is the read source kind of a declared
// Observability.read.prometheus; it is also the backend that reads it.
const ReadPrometheus = BackendPrometheus

// Kind is the declared source's kind; "" when none is.
func (r *ReadSource) Kind() string {
	if r != nil && r.Prometheus != nil {
		return ReadPrometheus
	}
	return ""
}

// Host is the declared source's host[:port], for a header or an error
// message: never a path, query or user info.
func (r *ReadSource) Host() string {
	if r == nil || r.Prometheus == nil {
		return ""
	}
	u, err := url.Parse(r.Prometheus.URL)
	if err != nil {
		return ""
	}
	return u.Host
}

// Decision is the backend an env resolves to and why.
type Decision struct {
	Backend string
	// Reason is one line a human header can show: "no destination: host
	// processes feed the local ClickStack".
	Reason string
	// HostedDev is set when a local env's telemetry goes to the hosted store
	// (`forge env up` recorded dev_telemetry=hosted): the record names the
	// org, the environment id and the instance the reads are bound to, so the
	// cloud backend is built from it rather than from a hosted-env lookup.
	HostedDev *devtelemetry.Record
}

// recordedCloud is what devtelemetry.Record.Backend says for the hosted store.
const recordedCloud = "cloud"

// hostedDevRecord is f's recorded hosted-dev decision, or nil: a record
// counts only for an env that still runs on this machine.
func hostedDevRecord(f Facts) *devtelemetry.Record {
	if r := f.DevTelemetry; r != nil && r.Backend == recordedCloud && f.HasLocal {
		return r
	}
	return nil
}

// hostedDev resolves an env whose `forge env up` sent its telemetry to the
// hosted store: the cloud backend, bound to the record's org, environment and
// instance.
func hostedDev(f Facts, r *devtelemetry.Record, prefix string) (Decision, error) {
	if f.ControlPlane == "" {
		return Decision{}, Undetermined("env %s's telemetry goes to the hosted store (as `forge env up` recorded it) but the env declares no control_plane to query it through", f.Env)
	}
	// Every field the reads are bound by is required: a record without its
	// instance would read every instance of the env instead of this one.
	if r.OrgID == "" || r.EnvironmentID == "" || r.InstanceID == "" {
		return Decision{}, Undetermined("the hosted-telemetry record of env %s (%s) names no org, environment or instance", f.Env, ".forge/obs/backend-"+f.Env+".json").
			With(Cmd("forge", "env", "up", f.Env))
	}
	who := r.InstanceLabel
	if who == "" {
		who = r.InstanceID
	}
	return Decision{Backend: BackendCloud, Reason: prefix + "dev_telemetry=hosted: instance " + who, HostedDev: r}, nil
}

// Resolve applies the §4.2 table. override is --backend: "", "local",
// "cloud" or "prometheus". An override skips the table's refusals (the caller
// said which backend), but "cloud" still needs a control plane to talk to and
// "prometheus" a declared read source.
func Resolve(f Facts, override string) (Decision, error) {
	switch override {
	case "", BackendLocal, BackendCloud, BackendPrometheus:
	default:
		return Decision{}, Wrong("--backend %q is not a backend; use %s, %s or %s", override, BackendLocal, BackendCloud, BackendPrometheus)
	}
	switch override {
	case BackendPrometheus:
		if f.Read.Kind() != ReadPrometheus {
			return Decision{}, Undetermined("--backend prometheus: env %q declares no observability.read.prometheus to query", f.Env).
				With("forge skill load observability")
		}
		return Decision{Backend: BackendPrometheus, Reason: "--backend prometheus: observability.read: prometheus " + f.Read.Host()}, nil
	case BackendLocal:
		return Decision{Backend: BackendLocal, Reason: "--backend local"}, nil
	case BackendCloud:
		if r := hostedDevRecord(f); r != nil {
			return hostedDev(f, r, "--backend cloud: ")
		}
		if f.ControlPlane == "" {
			return Decision{}, Undetermined("--backend cloud: env %q declares no control_plane, so there is no control plane to query", f.Env)
		}
		return Decision{Backend: BackendCloud, Reason: "--backend cloud"}, nil
	}

	// Hosted observability is opt-out: the platform collects a hosted env's
	// telemetry unless the env declares `forge.Observability {enabled =
	// False}`, and a scaffolded prod/staging declares no block at all. So an
	// undeclared block means off only for an env nothing hosted runs in.
	if f.Declared && !f.Enabled {
		return Decision{}, Undetermined("telemetry is off for %s: its observability is disabled", f.Env).
			With("forge skill load observability")
	}
	// `forge env up` sent this env's telemetry to the hosted store.
	if r := hostedDevRecord(f); r != nil {
		return hostedDev(f, r, "")
	}
	// A declared read source answers for the env's telemetry, ahead of every
	// row that would refuse a destination or a cluster forge cannot query. A
	// hosted env is read through its control plane: a second read path would
	// give a second answer (the render refuses it; this holds for a stale
	// cache too).
	if r := f.Read; r.Kind() != "" {
		if f.HasHosted || (f.Destination != nil && f.Destination.TokenFromControlPlane) {
			return Decision{}, Wrong("env %s declares observability.read, but its telemetry is stored by the control plane (forge.OnHosted or destination.token_from_control_plane), which is its read path: drop read", f.Env)
		}
		return Decision{Backend: r.Kind(), Reason: "observability.read: " + r.Kind() + " " + r.Host()}, nil
	}
	if !f.Declared && !f.HasHosted {
		return Decision{}, Undetermined("telemetry is off for %s: its observability is not declared; "+
			"add `observability = forge.Observability {dev_telemetry = \"auto\"}` to the env, with a `control_plane` "+
			"to send it to the hosted store (without one it goes to a local ClickStack), then run `forge env up %s`", f.Env, f.Env).
			With("forge skill load observability")
	}
	if d := f.Destination; d != nil && !d.TokenFromControlPlane {
		return Decision{}, Undetermined("telemetry for %s goes to %s; forge can query the local ClickStack or the Reliant control plane only", f.Env, d.Endpoint)
	}
	toCloud := f.Destination != nil || f.HasHosted
	if toCloud {
		if f.ControlPlane == "" {
			return Decision{}, Undetermined("env %s sends telemetry to the Reliant control plane but declares no control_plane to query it through", f.Env)
		}
		why := "destination.token_from_control_plane"
		if f.Destination == nil {
			why = "a workload is bound to forge.OnHosted"
		}
		return Decision{Backend: BackendCloud, Reason: why + ": telemetry is stored by the control plane"}, nil
	}
	if f.HasLocal && f.NoLocalStore && !f.HasCluster {
		return Decision{}, noLocalStore(f)
	}
	if f.HasLocal && f.LocalLifecycle {
		return Decision{Backend: BackendLocal, Reason: "local lifecycle: host processes feed the env's ClickStack"}, nil
	}
	if f.HasCluster {
		if f.HasLocal {
			return Decision{}, Undetermined("env %s mixes local and cluster workloads but declares no telemetry destination; declare observability.destination so forge can query the whole env", f.Env).
				With("forge skill load observability/destination")
		}
		if f.ControlPlane == "" {
			return Decision{}, Undetermined("env %s runs on a cluster but declares no control_plane or telemetry destination forge can query", f.Env).
				With("forge skill load observability/destination")
		}
		return Decision{Backend: BackendCloud, Reason: "cluster workloads: query the env's declared control plane"}, nil
	}
	if !f.HasLocal {
		return Decision{}, Undetermined("env %s declares no runtime or telemetry destination forge can query; refusing to guess the local ClickStack", f.Env)
	}
	return Decision{Backend: BackendLocal, Reason: "no destination: host processes feed the local ClickStack"}, nil
}

// noLocalStore is the answer for a container-free env whose telemetry is
// local: there is nothing to query, and saying "start the ClickStack" would
// send the developer to a container `forge env up` never starts. So it says
// why it is local (the recorded reason, when `forge env up` wrote one), how
// to ship it to the hosted store, and how to opt into a local store instead.
func noLocalStore(f Facts) *Error {
	why := ""
	if r := f.DevTelemetry; r != nil && r.Reason != "" {
		why = " (" + r.Reason + ")"
	}
	// Under a host application `forge login` is refused: its sign-in is made
	// there, so no command is suggested for it.
	signIn, next := "sign in to Reliant (`forge login`)", []string{Cmd("forge", "login")}
	if cloud.HostSignsIn() {
		signIn, next = cloud.SignInHint(), nil
	}
	hosted := signIn + " and re-run `forge env up " + f.Env + "` to ship it to your org's hosted store"
	if f.ControlPlane == "" {
		hosted = "declare a `control_plane = forge.ControlPlane {}` on the env, " + hosted
	}
	return Undetermined("telemetry for %s is local%s, and this env has no local store: it runs no container, so no ClickStack holds it and nothing was collected. "+
		"To read it, %s. Or opt into a local store where Docker runs: declare the scaffold's `clickstack` compose workload and set observability.local_port "+
		"(`forge skill load observability`), then `forge env up %s` (with --telemetry=local to keep it local while signed in)",
		f.Env, why, hosted, f.Env).
		With(append(next, Cmd("forge", "env", "up", f.Env))...)
}

// LocalScope is the scope of every local query: the project's own ClickStack
// (`default` database), narrowed to the env by deployment.environment.name.
// The env is a filter, not an environment restriction: local telemetry carries
// no reliant.env.id.
func LocalScope(n Narrow, env string) obsquery.Scope {
	sc := obsquery.Scope{
		Database: obsquery.LocalDatabase,
		Local:    true,
		Services: n.Services,
		Start:    n.Range.From,
		End:      n.Range.To,
	}
	if env != "" {
		sc.Filters = append(sc.Filters, obsquery.AttrFilter{Key: "deployment.environment.name", Op: "eq", Value: env})
	}
	for _, f := range n.Filters {
		op := "eq"
		if f.Not {
			op = "neq"
		}
		sc.Filters = append(sc.Filters, obsquery.AttrFilter{Key: f.Key, Op: op, Value: f.Value})
	}
	return sc
}

// ParseFilter reads a --filter value: key=value or key!=value.
func ParseFilter(s string) (Filter, error) {
	if k, v, ok := strings.Cut(s, "!="); ok && k != "" {
		return Filter{Key: k, Value: v, Not: true}, nil
	}
	if k, v, ok := strings.Cut(s, "="); ok && k != "" && !strings.HasSuffix(k, "!") {
		return Filter{Key: k, Value: v}, nil
	}
	return Filter{}, Wrong("--filter %q: use key=value or key!=value (keys: %s; or any attribute as span.attr.<k>, log.attr.<k> or resource.attr.<k>)", s, filterKeysHint())
}

func filterKeysHint() string {
	keys := obsquery.AllowedKeys()
	const max = 8
	if len(keys) > max {
		return fmt.Sprintf("%s, … %d more; see `forge obs query --help`", strings.Join(keys[:max], ", "), len(keys)-max)
	}
	return strings.Join(keys, ", ")
}

// ClientApp is one forge.ClientApp: a mobile app that reports into the env
// under its own service.name.
type ClientApp struct {
	Name     string `json:"name"`
	Platform string `json:"platform"`
	AppID    string `json:"app_id"`
	// ReleaseHealth is how `forge obs check --client` judges a build; nil
	// means releasehealth.DefaultClientPolicy.
	ReleaseHealth *releasehealth.ClientPolicy `json:"release_health,omitempty"`
	// Attestation is forge.ClientApp.attestation, nil when off.
	Attestation *ClientAppAttestation `json:"attestation,omitempty"`
}
