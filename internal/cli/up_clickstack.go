package cli

import (
	"bytes"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/clickstack"
	"github.com/reliant-labs/forge/pkg/deploy"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// frontendOTLPEnv is the collector address a frontend dev server gets: the
// BASE URL only, from the env's typed observability declaration (the loopback
// port its collector publishes). The dev server's /_otel proxy forwards the
// browser's OTLP/HTTP to it; the wire protocol is not the proxy's to choose.
// Nil when the env declares no observability or has no local collector.
func frontendOTLPEnv(e *KCLEntities) map[string]string {
	if e == nil || e.Observability == nil || !e.Observability.Enabled || e.Observability.LocalEndpoint == "" {
		return nil
	}
	out := map[string]string{clickstack.EnvOTLPEndpoint: e.Observability.LocalEndpoint}
	// A hosted dev stack (up_devtelemetry.go): the endpoint is the hosted
	// edge, and the proxy attaches the browser token from this file on
	// each request. One unit with the endpoint, so a developer's own
	// endpoint never gets forge's token sent to it.
	if f := e.Observability.DevBrowserHeadersFile; f != "" {
		out[frontendOTLPHeadersFileEnv] = f
	}
	return out
}

// withFrontendTelemetryEnv gives a frontend dev server what its browser
// telemetry needs from `forge env up`, each unless already set:
//
//   - OTEL_EXPORTER_OTLP_ENDPOINT, this project's collector base URL (the port
//     compose actually published). The dev server's /_otel proxy forwards the
//     browser's OTLP/HTTP there; without it the proxy guesses 127.0.0.1:4318,
//     which after a port step-off is ANOTHER project's ClickStack.
//   - <NEXT_PUBLIC_|VITE_|EXPO_PUBLIC_>ENVIRONMENT, the forge env name, which
//     the browser reports as deployment.environment.name exactly as the
//     backend does. An explicit config.environment already arrives through the
//     frontend's env_vars and is kept.
//   - <prefix>OTEL_ENDPOINT=off on a container-free env whose telemetry is
//     local (envHasNoTelemetryStore): there is no collector for the /_otel
//     proxy to forward to, so the browser sends nothing instead of a failed
//     proxy request per batch. A declared endpoint still wins.
func withFrontendTelemetryEnv(env []string, e *KCLEntities, fe FrontendEntity, envName string) []string {
	// Only the endpoint is injected, so only the endpoint can be a decision to
	// respect: a protocol exported for some other process is not one.
	env = withDefaultEnv(env, frontendOTLPEnv(e))
	if isNativeFrontend(fe.Type) {
		// This is server-only configuration, not a client opt-in. Override even
		// inherited values so hosted/off runs cannot retain an old local relay.
		upstream := ""
		for _, kv := range env {
			if kv == "FORGE_NATIVE_OTEL_RELAY=1" {
				upstream = nativeOTLPUpstream(e)
			}
		}
		env = withForcedEnv(env, "FORGE_NATIVE_OTEL_UPSTREAM", upstream)
	}
	if envHasNoTelemetryStore(e) {
		env = withDefaultEnv(env, map[string]string{frontendOTELEnvVar(fe.Type): "off"})
	}
	return withDefaultEnv(env, map[string]string{frontendEnvironmentEnvVar(fe.Type): envName})
}

// nativeOTLPUpstream enables only this run's local ClickStack, never a hosted
// edge or a forwarder. Accept only a numeric loopback base URL with a port.
func nativeOTLPUpstream(e *KCLEntities) string {
	if e == nil || e.Observability == nil || !e.Observability.Enabled || !e.HasLocalStore() {
		return ""
	}
	o := e.Observability
	if o.DevBrowserHeadersFile != "" || o.Destination != nil {
		return ""
	}
	u, err := url.Parse(o.LocalEndpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return ""
	}
	return u.String()
}

// envHasNoTelemetryStore reports a container-free env (no ClickStack, no
// collector port) whose telemetry this run keeps local: nothing on this
// machine can store it, so nothing is exported. A hosted run (dev_telemetry
// hosted, signed in) has rewired LocalEndpoint to the hosted edge and is
// not this case.
func envHasNoTelemetryStore(e *KCLEntities) bool {
	if e == nil || e.Observability == nil || !e.Observability.Enabled {
		return false
	}
	o := e.Observability
	return o.LocalEndpoint == "" && o.LocalPort == 0 && o.Destination == nil && !e.HasLocalStore()
}

// nonEmptyEnvKeys is the set of keys env carries a NON-EMPTY value for. Empty
// counts as unset on purpose: the project-config projection emits one entry per
// config field, so an unset otlp_endpoint arrives as
// OTEL_EXPORTER_OTLP_ENDPOINT="" and must not shadow a default.
func nonEmptyEnvKeys(env []string) map[string]bool {
	have := make(map[string]bool, len(env))
	for _, kv := range env {
		if i := strings.IndexByte(kv, '='); i > 0 && kv[i+1:] != "" {
			have[kv[:i]] = true
		}
	}
	return have
}

// withDefaultEnv adds defaults to env as ONE UNIT: if env already carries a
// non-empty value for any key of defaults, nothing is added. A value the user
// exported, declared in KCL or pinned in config.k always wins, and wins whole.
//
// All-or-nothing is the point. An endpoint and the protocol that speaks to it
// are a pair; filling in only the missing half pairs a user's own endpoint
// with a protocol they never chose (their gRPC :4317 with our http/protobuf),
// and export then fails with nothing on screen saying why.
func withDefaultEnv(env []string, defaults map[string]string) []string {
	have := nonEmptyEnvKeys(env)
	for k := range defaults {
		if have[k] {
			return env
		}
	}
	for _, k := range sortedKeys(defaults) {
		env = withForcedEnv(env, k, defaults[k])
	}
	return env
}

func composeServiceName(w WorkloadEntity) string {
	if w.Runtime.Compose != nil && w.Runtime.Compose.Service != "" {
		return w.Runtime.Compose.Service
	}
	return w.Name
}

// clickstackRowLabel names a clickstack port for the env-up summary. The
// service publishes three, and ":8080" alone does not say which one is the UI.
func clickstackRowLabel(service string, targetPort int) (string, bool) {
	if service == clickstack.ProfilesService && targetPort == 4318 {
		return "OTLP/HTTP profiles", true
	}
	if service != clickstack.Service {
		return "", false
	}
	switch targetPort {
	case 8080:
		return "HyperDX UI", true
	case 4318:
		return "OTLP/HTTP", true
	case 4317:
		return "OTLP/gRPC", true
	}
	return "", false
}

// withoutDerivedOTLPIfShellSet lets a developer's own exported transport win
// over the one the declaration derives. Declared env beats the shell in
// general, but the endpoint and protocol are a pair the developer may have
// pointed elsewhere on purpose (their gRPC :4317), and filling in half of it
// is how export fails with nothing on screen. Only the derived pair is
// dropped: an endpoint the author wrote in KCL is not this env's local one.
//
// The derived profiles endpoint goes with it: profiles then follow the rest of
// the developer's telemetry (the SDK appends the profiles path to their base
// endpoint) instead of reaching a collector they did not pick. A profiles
// endpoint exported in the shell displaces only the derived one.
func withoutDerivedOTLPIfShellSet(declared map[string]string, shell []string) map[string]string {
	shellSet := nonEmptyEnvKeys(shell)
	transportSet := false
	for _, suffix := range []string{"ENDPOINT", "PROTOCOL"} {
		for _, sig := range []string{"", "TRACES_", "METRICS_", "LOGS_"} {
			if shellSet[clickstack.EnvOTLPPrefix+sig+suffix] {
				transportSet = true
			}
		}
	}
	drop := map[string]bool{}
	if isLoopbackDerived(declared[clickstack.EnvOTLPEndpoint]) && transportSet {
		drop[clickstack.EnvOTLPEndpoint] = true
		drop[clickstack.EnvOTLPProtocol] = true
	}
	if isLoopbackDerived(declared[clickstack.EnvOTLPProfilesEndpoint]) && (transportSet || shellSet[clickstack.EnvOTLPProfilesEndpoint]) {
		drop[clickstack.EnvOTLPProfilesEndpoint] = true
	}
	if len(drop) == 0 {
		return declared
	}
	out := make(map[string]string, len(declared))
	for k, v := range declared {
		if !drop[k] {
			out[k] = v
		}
	}
	return out
}

// isLoopbackDerived reports whether an endpoint is one the declaration derived
// for this machine's collector, as opposed to one an author wrote.
func isLoopbackDerived(endpoint string) bool {
	return strings.HasPrefix(endpoint, "http://127.0.0.1:")
}

// localCollectorService is the compose service that is this env's local
// collector: the ClickStack that stores telemetry, or the forwarder that sends
// it to the env's declared destination. "" when the env runs neither.
func localCollectorService(e *KCLEntities) string {
	if e == nil {
		return ""
	}
	for _, w := range e.WorkloadsOn(RuntimeCompose) {
		switch composeServiceName(w) {
		case clickstack.Service, clickstack.ForwarderService:
			return composeServiceName(w)
		}
	}
	return ""
}

// prepareLocalCollector gets the host ready for the local collector before
// compose starts it:
//
//   - .forge/logs exists. The collector bind-mounts it read-only to tail the
//     host processes' logs, and docker creates a missing bind source as ROOT,
//     after which forge could not write the very logs the collector is there
//     to read.
//   - the declared log parsing (forge.Telemetry `logs`) is rendered: for
//     ClickStack into the include files its collector file loads
//     (clickstack.TelemetryIncludeDir), for the forwarder into its pipelines.
//   - for the forwarder, its pipeline file is rendered from the typed
//     declaration into .forge/observability/forwarder.yaml. The destination's
//     headers never touch it: the collector reads them from its environment.
//
// It reports whether a file a running collector loaded changed (one written
// for the first time is read when the collector starts), so the caller can
// make it reload.
func prepareLocalCollector(projectDir string, e *KCLEntities) (bool, error) {
	svc := localCollectorService(e)
	if svc == "" {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Join(projectDir, ".forge", "logs"), 0o755); err != nil {
		return false, err
	}
	logs, err := localTelemetryLogs(e)
	if err != nil {
		return false, fmt.Errorf("declared telemetry: %w", err)
	}
	if svc != clickstack.ForwarderService {
		return writeTelemetryIncludes(projectDir, logs)
	}
	cfg, err := forwarderConfig(e.Observability, logs.forwarderLogs())
	if err != nil {
		return false, err
	}
	dir := filepath.Join(projectDir, clickstack.ForwarderConfigDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, err
	}
	p := filepath.Join(dir, clickstack.ForwarderConfigFile)
	cur, readErr := os.ReadFile(p) // #nosec G304 -- forge's own file
	if readErr == nil && string(cur) == cfg {
		return false, nil
	}
	return readErr == nil, atomicfile.WriteFile(p, []byte(cfg), 0o644)
}

// forwarderConfig renders the local forwarder's pipelines for o, with the
// declared log parsing spliced into its logs path.
func forwarderConfig(o *ObservabilityEntity, logs deploy.ForwarderLogs) (string, error) {
	if o == nil || o.Destination == nil {
		return "", fmt.Errorf("the local forwarder needs Bundle.observability.destination")
	}
	// The local forwarder has no mounted file and no control plane writing a
	// Secret next to it. Building its spec from headers alone would start a
	// collector that sends no credential, refused by the backend with nothing
	// on screen saying why.
	if o.Destination.TokenSecret != nil {
		return "", fmt.Errorf("destination %s authenticates with a token the node agent reads from a mounted Secret (token_secret / token_from_control_plane), and the local forwarder has none. "+
			"Use headers_secret for the host side of this env (forge secret set --env <env> <key>), or declare observability only on the cluster env", o.Destination.Endpoint)
	}
	spec := deploy.ObservabilityAgentSpec{
		Endpoint: hostReachableEndpoint(o.Destination.Endpoint),
		Protocol: o.Destination.Protocol,
		Signals:  deploy.ObservabilitySignals{Traces: o.Signals.Traces, Metrics: o.Signals.Metrics, Logs: o.Signals.Logs, Profiles: o.Signals.Profiles},
	}
	if h := o.Destination.HeadersSecret; h != nil {
		spec.HeadersSecret = &deploy.ObservabilitySecretKey{Name: h.Name, Key: h.Key}
	}
	if exports := forwarderExports(o); len(exports) > 0 {
		spec.Exports = &exports
		spec = spec.WithExportCredentialFiles(exportCredentialMount)
	}
	return spec.ForwarderConfigWith(logs)
}

// forwarderExports is Observability.exports as the forwarder renders them. An
// otlp export on this machine is reached through the host alias, like the
// destination.
func forwarderExports(o *ObservabilityEntity) []deploy.TelemetryExport {
	var out []deploy.TelemetryExport
	for _, x := range o.Exports {
		e := deploy.TelemetryExport{
			Name: x.Name, Kind: x.Kind, Signals: x.Signals, Protocol: x.Protocol, Endpoint: x.Endpoint,
			OrgSlug: x.OrgSlug, URL: x.URL, AutoCreateProjects: x.AutoCreateProjects, Site: x.Site,
		}
		if x.Kind == deploy.ExportKindOTLP {
			e.Endpoint = hostReachableEndpoint(x.Endpoint)
		}
		if x.Credential != nil {
			e.Credential = &deploy.ObservabilitySecretKey{Name: x.Credential.Name, Key: x.Credential.Key}
		}
		out = append(out, e)
	}
	return out
}

// forwarderHostAlias is the name the forwarder container reaches the host by
// (compose maps it to the host gateway, see docker-compose.yml's extra_hosts).
const forwarderHostAlias = "host.docker.internal"

// hostReachableEndpoint rewrites a destination on the developer's own machine.
// "localhost" and 127.0.0.1 name the HOST to whoever wrote the endpoint, but
// inside the forwarder's container they name the container itself, where
// nothing listens: every export would fail with "connection refused" while the
// declaration looked right. Any other host is returned untouched.
func hostReachableEndpoint(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return endpoint
	}
	switch u.Hostname() {
	case "localhost", "127.0.0.1", "::1", "0.0.0.0":
		if p := u.Port(); p != "" {
			u.Host = forwarderHostAlias + ":" + p
		} else {
			u.Host = forwarderHostAlias
		}
		return u.String()
	}
	return endpoint
}

// forwarderHeadersEnv is the compose-process env that hands the forwarder its
// destination headers: the value of the declared key in the env's secret
// store. nil when the destination declares none.
func forwarderHeadersEnv(e *KCLEntities, store map[string]string) map[string]string {
	if e == nil || e.Observability == nil || e.Observability.Destination == nil || e.Observability.Destination.HeadersSecret == nil {
		return nil
	}
	v, ok := store[e.Observability.Destination.HeadersSecret.Key]
	if !ok || v == "" {
		return nil
	}
	return map[string]string{deploy.ForwarderHeadersEnv: v}
}

// exportCredentialMount is where the forwarder container sees the export
// credential files: inside the .forge/logs mount it already has (so a
// docker-compose.yml that predates exports needs no new mount).
const exportCredentialMount = clickstack.TelemetryIncludeMount + "/exports"

// reconcileLocalExportCredentials also runs when exports or the collector have
// been removed. Cleanup must not depend on a secret provider still being present.
func reconcileLocalExportCredentials(projectDir string, e *KCLEntities) (bool, error) {
	var store map[string]string
	if e != nil && e.Observability != nil && localCollectorService(e) == clickstack.ForwarderService && len(e.Observability.Exports) > 0 {
		prov, err := secretProviderFromEntities(e, projectDir)
		if err != nil {
			return false, fmt.Errorf("secret provider: %w", err)
		}
		store = prov.All()
	}
	return writeExportCredentials(projectDir, e, store)
}

// writeExportCredentials writes each export's credential, from the env's
// secret store, to <TelemetryIncludeDir>/exports/<name>: the file the
// forwarder's config reads it from, never the config itself. No newline is
// added. Only the host owner can traverse the directory and read the files;
// compose runs the forwarder with that owner's UID/GID (FORGE_OTEL_USER).
// A file whose export was removed is deleted. It reports
// whether a file a running forwarder had read changed.
func writeExportCredentials(projectDir string, e *KCLEntities, store map[string]string) (bool, error) {
	dir := filepath.Join(projectDir, clickstack.TelemetryIncludeDir, "exports")
	if e == nil || e.Observability == nil || localCollectorService(e) != clickstack.ForwarderService || len(e.Observability.Exports) == 0 {
		_, err := os.Stat(dir)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		return true, os.RemoveAll(dir)
	}
	want := map[string][]byte{}
	for _, x := range e.Observability.Exports {
		if x.Credential == nil {
			continue
		}
		v := store[x.Credential.Key]
		if v == "" {
			return false, fmt.Errorf("export %q: the secret store has no value for %q (forge secret set --env <env> %s)", x.Name, x.Credential.Key, x.Credential.Key)
		}
		want[x.Name] = []byte(v)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	// Tighten directories left by older versions before examining any files.
	if err := os.Chmod(dir, 0o700); err != nil {
		return false, err
	}
	changed := false
	for name, b := range want {
		p := filepath.Join(dir, name)
		cur, readErr := os.ReadFile(p) // #nosec G304 -- forge's own file
		if readErr == nil && bytes.Equal(cur, b) {
			if err := os.Chmod(p, 0o600); err != nil {
				return false, err
			}
			continue
		}
		if err := atomicfile.WriteFile(p, b, 0o600); err != nil {
			return false, err
		}
		changed = changed || readErr == nil
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return changed, err
	}
	for _, de := range ents {
		if _, keep := want[de.Name()]; !keep {
			if err := os.Remove(filepath.Join(dir, de.Name())); err != nil {
				return changed, err
			}
			changed = true
		}
	}
	return changed, nil
}
