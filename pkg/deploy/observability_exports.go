package deploy

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
)

// Telemetry exports (kcl/schema.k TelemetryExport): extra places the env's
// telemetry is sent besides the destination, as exporters added to the
// collector pipelines that carry their signals. Both renderers (the node agent
// and the local forwarder) take them from ObservabilityAgentSpec.Exports.
//
// The destination stays the one forge reads back (forge obs); an export is
// fire-and-forget on a bounded in-memory queue, so a slow or failing backend
// loses its own data after a while and never holds back the destination.

// Export kinds.
const (
	ExportKindOTLP    = "otlp"
	ExportKindSentry  = "sentry"
	ExportKindDatadog = "datadog"
)

const (
	// exportQueueSize and exportRetryMaxElapsed bound an export's queue: a few
	// minutes of a small pipeline, then drop (the isolated exporter's bound).
	exportQueueSize       = 200
	exportRetryMaxElapsed = "120s"
	exportDefaultSentry   = "https://sentry.io"
	exportCredentialEnvFx = "FORGE_EXPORT_"
)

var exportNameRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$`)

// TelemetryExport is one Observability.exports entry, as the
// ObservabilityAgent record carries it.
type TelemetryExport struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	// Signals are the signals this export carries: "traces", "metrics" and
	// "logs", already resolved by the render.
	Signals []string `json:"signals"`
	// Endpoint and Protocol are an otlp export's backend.
	Endpoint string `json:"endpoint,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	// Credential names the Secret key holding the export's credential: a JSON
	// object of headers (otlp), an auth token (sentry) or the API key
	// (datadog). A reference, never a value.
	Credential *ObservabilitySecretKey `json:"credential,omitempty"`
	// OrgSlug, URL and AutoCreateProjects are a sentry export's.
	OrgSlug            string `json:"orgSlug,omitempty"`
	URL                string `json:"url,omitempty"`
	AutoCreateProjects bool   `json:"autoCreateProjects,omitempty"`
	// Site is a datadog export's region host.
	Site string `json:"site,omitempty"`
}

// ExportCredentialEnv is the environment variable the collector reads export
// name's credential from: set from a Secret key on the node agent, from the
// env's secret store on the local forwarder.
func ExportCredentialEnv(name string) string {
	return exportCredentialEnvFx + strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
}

// exportComponentID is the exporter's component id in the collector config.
func (e TelemetryExport) componentID() string {
	switch e.Kind {
	case ExportKindSentry:
		return "sentry/export_" + e.Name
	case ExportKindDatadog:
		return "datadog/export_" + e.Name
	}
	if e.Protocol == "grpc" {
		return "otlp/export_" + e.Name
	}
	return "otlphttp/export_" + e.Name
}

func (e TelemetryExport) carries(signal string) bool {
	for _, s := range e.Signals {
		if s == signal {
			return true
		}
	}
	return false
}

// kindSignals are the signals an export of each kind can carry.
func exportKindSignals(kind string) []string {
	if kind == ExportKindSentry {
		return []string{"traces", "logs"}
	}
	return []string{"traces", "metrics", "logs"}
}

// credentialRef is how the collector config names export e's credential: an
// environment variable (the node agent's secretKeyRef), or a file under dir
// (the local forwarder, whose container is handed no per-export variable).
func (e TelemetryExport) credentialRef(dir string) string {
	if dir != "" {
		return "${file:" + dir + "/" + e.Name + "}"
	}
	return "${env:" + ExportCredentialEnv(e.Name) + "}"
}

func (e TelemetryExport) config(credentialDir string) map[string]any {
	// Batching stays the pipeline's batch processor's: contrib 0.167 turned the
	// sentry and datadog exporters' own batching on by default, which would
	// batch every request a second time and resize what queue_size counts.
	queue := map[string]any{"enabled": true, "queue_size": exportQueueSize, "batch": map[string]any{"enabled": false}}
	retry := map[string]any{"enabled": true, "initial_interval": "5s", "max_interval": "30s", "max_elapsed_time": exportRetryMaxElapsed}
	cred := e.credentialRef(credentialDir)
	switch e.Kind {
	case ExportKindSentry:
		// The sentry exporter has no retry: a batch can route to several
		// projects, so a retry would resend what some already accepted.
		url := e.URL
		if url == "" {
			url = exportDefaultSentry
		}
		cfg := map[string]any{"url": url, "org_slug": e.OrgSlug, "auth_token": cred, "sending_queue": queue}
		if e.AutoCreateProjects {
			cfg["auto_create_projects"] = true
		}
		return cfg
	case ExportKindDatadog:
		api := map[string]any{"key": cred}
		if e.Site != "" {
			api["site"] = e.Site
		}
		return map[string]any{"api": api, "sending_queue": queue, "retry_on_failure": retry}
	}
	cfg := map[string]any{"endpoint": e.Endpoint, "sending_queue": queue, "retry_on_failure": retry}
	if e.Credential != nil {
		cfg["headers"] = cred
	}
	if e.Protocol == "grpc" && strings.HasPrefix(e.Endpoint, "http://") {
		cfg["tls"] = map[string]any{"insecure": true}
	}
	return cfg
}

// WithExportCredentialFiles returns s with each export's credential read from
// the file dir/<name> instead of an environment variable: the local forwarder
// mounts a directory and has no per-export variable to be handed.
func (s ObservabilityAgentSpec) WithExportCredentialFiles(dir string) ObservabilityAgentSpec {
	s.exportCredentialDir = dir
	return s
}

func (s ObservabilityAgentSpec) exports() []TelemetryExport {
	if s.Exports == nil {
		return nil
	}
	return *s.Exports
}

// exportExporters are the exporter definitions to merge into the config's
// exporters map.
func (s ObservabilityAgentSpec) exportExporters() map[string]any {
	out := map[string]any{}
	for _, e := range s.exports() {
		out[e.componentID()] = e.config(s.exportCredentialDir)
	}
	return out
}

// exportersFor is the exporter list of a pipeline carrying signal: the
// destination, then every export that carries the signal.
func (s ObservabilityAgentSpec) exportersFor(signal string) []any {
	names := []string{s.exporterName()}
	for _, e := range s.exports() {
		if e.carries(signal) {
			names = append(names, e.componentID())
		}
	}
	return strs(names...)
}

func (s ObservabilityAgentSpec) validateExports() error {
	var errs []error
	seen := map[string]bool{}
	for _, e := range s.exports() {
		id := fmt.Sprintf("export %q", e.Name)
		if !exportNameRE.MatchString(e.Name) {
			errs = append(errs, fmt.Errorf("export name %q must be 1 to 32 lowercase letters, digits and '-', starting with a letter", e.Name))
			continue
		}
		if seen[e.Name] {
			errs = append(errs, fmt.Errorf("%s is declared twice", id))
		}
		seen[e.Name] = true
		switch e.Kind {
		case ExportKindOTLP:
			if !endpointRE.MatchString(e.Endpoint) {
				errs = append(errs, fmt.Errorf("%s: endpoint %q is not an absolute http(s) URL", id, e.Endpoint))
			}
			if e.Protocol != "" && e.Protocol != "http/protobuf" && e.Protocol != "grpc" {
				errs = append(errs, fmt.Errorf("%s: protocol %q must be http/protobuf or grpc", id, e.Protocol))
			}
		case ExportKindSentry:
			if e.OrgSlug == "" {
				errs = append(errs, fmt.Errorf("%s: a sentry export needs orgSlug", id))
			}
			if e.Credential == nil {
				errs = append(errs, fmt.Errorf("%s: a sentry export needs a credential (an auth token)", id))
			}
		case ExportKindDatadog:
			if e.Credential == nil {
				errs = append(errs, fmt.Errorf("%s: a datadog export needs a credential (the API key)", id))
			}
		default:
			errs = append(errs, fmt.Errorf("%s: kind %q must be otlp, sentry or datadog", id, e.Kind))
			continue
		}
		if e.Credential != nil && (e.Credential.Name == "" || e.Credential.Key == "") {
			errs = append(errs, fmt.Errorf("%s: credential needs both name and key", id))
		}
		if len(e.Signals) == 0 {
			errs = append(errs, fmt.Errorf("%s carries no signal: an export that sends nothing is a declaration the collector would silently ignore", id))
		}
		allowed := map[string]bool{}
		for _, k := range exportKindSignals(e.Kind) {
			allowed[k] = true
		}
		for _, sig := range e.Signals {
			if !allowed[sig] {
				errs = append(errs, fmt.Errorf("%s: a %s export cannot carry %q", id, e.Kind, sig))
			}
			if (sig == "traces" && !s.Signals.Traces) || (sig == "metrics" && !s.Signals.Metrics) || (sig == "logs" && !s.Signals.Logs) {
				errs = append(errs, fmt.Errorf("%s carries %s, which the env's observability does not ship", id, sig))
			}
		}
	}
	return errors.Join(errs...)
}

// exportEnv is the container environment of the node agent for the exports'
// credentials: one secretKeyRef per export that has one.
func (s ObservabilityAgentSpec) exportEnv() []corev1.EnvVar {
	var out []corev1.EnvVar
	for _, e := range s.exports() {
		if e.Credential == nil {
			continue
		}
		out = append(out, corev1.EnvVar{Name: ExportCredentialEnv(e.Name), ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: e.Credential.Name}, Key: e.Credential.Key},
		}})
	}
	return out
}
