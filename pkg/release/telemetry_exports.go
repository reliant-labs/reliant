package release

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Hosted telemetry exports: Observability.exports (forge.TelemetryExport) of
// an env whose workloads run on Reliant Cloud. forge renders an exporter per
// export into every collector IT runs (the node agent, the local forwarder),
// but a hosted workload's telemetry reaches the platform's shared gateway, not
// a collector forge renders. So the shape records the env's exports and the
// platform's gateway forwards the env's telemetry to them.
//
// Two names gate it, for the reason every behaviour capability exists:
//
//   - [BundleFeatureTelemetryExports]: the reader DECODES Shape.TelemetryExports.
//     A control plane advertises it verbatim on every forge pin bump.
//   - [CapabilityForwardsTelemetryExports]: the reader's gateway FORWARDS them,
//     each to its own exporter with the credential read from the env's secret
//     store. A control plane adds it by hand, in the change that ships the
//     gateway's fan-out.
//
// A shape that declares exports is REFUSED to a reader that does not name
// both ([BundleReader.CheckTelemetryExports]), never sent with the exports
// stripped: an export that silently forwards nothing is the failure this
// gate exists to prevent.
const (
	// BundleFeatureTelemetryExports is Shape.TelemetryExports. See
	// [ShapeTelemetryExport].
	BundleFeatureTelemetryExports = "shape-telemetry-exports"
)

// CapabilityForwardsTelemetryExports is advertised beside the bundle features
// by a control plane whose gateway FORWARDS a hosted env's telemetry to the
// env's declared exports (Shape.TelemetryExports): one exporter per export,
// fed only that env's data (keyed by the identity the gateway stamps from the
// credential, never by anything a client sends), with the credential read
// from the env's secret store and held in memory, never in the gateway's
// config, on a bounded queue of its own so a slow customer endpoint stalls
// nothing else.
//
// Like [CapabilityCollectsTelemetry] it is deliberately not in
// [BundleDocFeatures]: decoding the field is a matter of the forge a control
// plane pins, forwarding is not. Until a control plane names it, forge refuses
// to record or declare a hosted env that declares exports there
// ([BundleReader.CheckTelemetryExports]).
const CapabilityForwardsTelemetryExports = "forwards-telemetry-exports"

// CapabilityReportsTelemetryExportStatus is advertised beside the bundle
// features by a control plane that serves DeployService/GetTelemetryExportStatus
// (the health of each of an env's hosted telemetry exports over the last day)
// and DeployService/CheckTelemetryExportCredentials (whether each export's
// credential holds a readable value in the env's secret store, judged as the
// export tier would read it).
//
// It is independent of [CapabilityForwardsTelemetryExports]: a control plane
// may report status while forwarding is down, which is exactly when the
// status matters. A control plane that does not advertise it forwards (or not)
// without being able to say how each export is doing, and forge says so
// rather than guess.
const CapabilityReportsTelemetryExportStatus = "reports-telemetry-export-status"

// The export kinds (kcl/schema.k TelemetryExport.kind).
const (
	TelemetryExportOTLP    = "otlp"
	TelemetryExportSentry  = "sentry"
	TelemetryExportDatadog = "datadog"
)

// telemetryExportKindSignals is what each kind can carry
// (kcl/schema.k _export_kind_signals).
var telemetryExportKindSignals = map[string][]string{
	TelemetryExportOTLP:    {"logs", "metrics", "traces"},
	TelemetryExportSentry:  {"logs", "traces"},
	TelemetryExportDatadog: {"logs", "metrics", "traces"},
}

var (
	telemetryExportNameRE    = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,30}[a-z0-9])?$`)
	telemetryExportOrgSlugRE = regexp.MustCompile(`^[a-z0-9_-]{1,50}$`)
	telemetryExportSiteRE    = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
)

// ShapeTelemetryExport is one export of a hosted env (forge.TelemetryExport):
// where the platform's gateway forwards the env's telemetry besides the
// platform's own store, with its signals resolved.
//
// IT CARRIES NO VALUE. Credential is the NAME of a value in the env's secret
// store (`forge env secret set --env <env> <name>`: the export's
// credential.key, the same key the local forwarder reads from the local
// store); the gateway reads it from there. Endpoint, URL and Site are where
// the env's own data goes, not a secret.
//
// THE JSON FIELD SET IS FROZEN under [BundleFeatureTelemetryExports]: a
// control plane that names the feature strict-decodes exactly these keys, so
// a field added here needs a new feature that withholds it from readers that
// predate it.
type ShapeTelemetryExport struct {
	// Name is unique within the env (kcl TelemetryExport.name).
	Name string `json:"name"`
	// Kind is otlp, sentry or datadog.
	Kind string `json:"kind"`
	// Signals are the signals the export carries, resolved and sorted:
	// what it names, else every signal its kind supports that the env ships.
	Signals []string `json:"signals"`
	// Endpoint and Protocol are kind otlp's: an https base URL, and
	// "http/protobuf" (the default) or "grpc".
	Endpoint string `json:"endpoint,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	// Credential names the env's secret-store value holding the credential
	// (otlp: a JSON object of headers; sentry: an auth token; datadog: the
	// API key). Empty only for an otlp export that sends no headers.
	Credential string `json:"credential,omitempty"`
	// OrgSlug, URL and AutoCreateProjects are kind sentry's.
	OrgSlug            string `json:"org_slug,omitempty"`
	URL                string `json:"url,omitempty"`
	AutoCreateProjects bool   `json:"auto_create_projects,omitempty"`
	// Site is kind datadog's (default datadoghq.com).
	Site string `json:"site,omitempty"`
}

// canonicalTelemetryExports sorts the exports by name and each one's signals.
// Nil when empty, so a shape that declares none encodes and hashes exactly as
// it did before the field. The input is not modified.
func canonicalTelemetryExports(in []ShapeTelemetryExport) []ShapeTelemetryExport {
	if len(in) == 0 {
		return nil
	}
	out := make([]ShapeTelemetryExport, len(in))
	for i, x := range in {
		x.Signals = slices.Clone(x.Signals)
		sort.Strings(x.Signals)
		out[i] = x
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// validateTelemetryExports is the shape-side check of every export. The
// rules are stricter than a cluster's (kcl/schema.k TelemetryExport) where
// the gateway is shared: the endpoint must be https (the credential crosses
// the internet in its headers) and name a public host, never an IP literal or
// an internal name, because the request leaves the PLATFORM's network. That
// is a first line only: the gateway checks every address it dials as well,
// since a public name can resolve to a private address.
func validateTelemetryExports(xs []ShapeTelemetryExport) error {
	seen := map[string]bool{}
	for _, x := range xs {
		bad := func(format string, args ...any) error {
			return fmt.Errorf("%w: shape telemetry export %q: %s", ErrInvalid, x.Name, fmt.Sprintf(format, args...))
		}
		if !telemetryExportNameRE.MatchString(x.Name) {
			return bad("name must be 1 to 32 lowercase letters, digits and '-', starting with a letter and not ending in '-'")
		}
		if seen[x.Name] {
			return bad("declared twice")
		}
		seen[x.Name] = true
		supported, ok := telemetryExportKindSignals[x.Kind]
		if !ok {
			return bad("kind %q is not one of otlp, sentry, datadog", x.Kind)
		}
		if len(x.Signals) == 0 {
			return bad("carries no signal")
		}
		for i, s := range x.Signals {
			if !slices.Contains(supported, s) {
				return bad("a %s export carries only %s, not %q", x.Kind, strings.Join(supported, ", "), s)
			}
			if slices.Contains(x.Signals[:i], s) {
				return bad("names signal %q twice", s)
			}
		}
		if x.Credential != "" && !managedSecretRE.MatchString(x.Credential) {
			return bad("credential %q must name a value in the env's secret store: letters, digits and '_', not starting with a digit (the export's credential.key)", x.Credential)
		}
		switch x.Kind {
		case TelemetryExportOTLP:
			if err := checkExportURL(x.Endpoint); err != nil {
				return bad("endpoint: %v", err)
			}
			if x.Protocol != "" && x.Protocol != "http/protobuf" && x.Protocol != "grpc" {
				return bad("protocol %q is not http/protobuf or grpc", x.Protocol)
			}
		case TelemetryExportSentry:
			if !telemetryExportOrgSlugRE.MatchString(x.OrgSlug) {
				return bad("a sentry export needs org_slug (lowercase letters, digits, '-' and '_')")
			}
			if x.URL != "" {
				if err := checkExportURL(x.URL); err != nil {
					return bad("url: %v", err)
				}
			}
		case TelemetryExportDatadog:
			if x.Site != "" && !telemetryExportSiteRE.MatchString(x.Site) {
				return bad("site %q is not a Datadog site host (e.g. datadoghq.com)", x.Site)
			}
		}
		if x.Kind != TelemetryExportOTLP && (x.Endpoint != "" || x.Protocol != "") {
			return bad("endpoint and protocol are kind otlp's")
		}
		if x.Kind != TelemetryExportSentry && (x.OrgSlug != "" || x.URL != "" || x.AutoCreateProjects) {
			return bad("org_slug, url and auto_create_projects are kind sentry's")
		}
		if x.Kind != TelemetryExportDatadog && x.Site != "" {
			return bad("site is kind datadog's")
		}
		if x.Kind != TelemetryExportOTLP && x.Credential == "" {
			return bad("a %s export needs credential: the secret-store value holding its %s", x.Kind, map[string]string{
				TelemetryExportSentry: "auth token", TelemetryExportDatadog: "API key",
			}[x.Kind])
		}
	}
	return nil
}

// checkExportURL refuses a URL the platform's gateway must not send a
// customer's credential to: anything but https, userinfo, an IP literal, and
// a name that only resolves inside a network (localhost, *.local,
// *.localhost, *.internal, *.svc, *.cluster.local, or a single label).
func checkExportURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("required: an absolute https URL (e.g. https://api.honeycomb.io)")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("%q is not an absolute URL", raw)
	}
	if u.Scheme != "https" {
		return fmt.Errorf("%q must be https: the platform sends the export's credential in its headers, across the internet", raw)
	}
	if u.User != nil {
		return fmt.Errorf("%q carries credentials in the URL: put them in the credential", raw)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if net.ParseIP(host) != nil {
		return fmt.Errorf("%q names an IP address: name the backend by its public DNS name", raw)
	}
	if !strings.Contains(host, ".") || host == "localhost" {
		return fmt.Errorf("%q names a host that resolves only inside a network", raw)
	}
	for _, suffix := range []string{".local", ".localhost", ".internal", ".svc", ".cluster.local", ".home.arpa"} {
		if strings.HasSuffix(host, suffix) {
			return fmt.Errorf("%q names a host that resolves only inside a network", raw)
		}
	}
	return nil
}

// ForwardsTelemetryExports reports whether the reader both decodes a hosted
// env's exports and forwards them. A nil reader, this forge's own ledger,
// does both.
func (r *BundleReader) ForwardsTelemetryExports() bool {
	return r.Supports(BundleFeatureTelemetryExports) && r.Supports(CapabilityForwardsTelemetryExports)
}

// CheckTelemetryExports refuses a shape that declares hosted telemetry
// exports to a reader that does not forward them
// ([BundleReader.ForwardsTelemetryExports]). A shape with none, and the nil
// reader, always pass. Callers run it before anything is written.
func (r *BundleReader) CheckTelemetryExports(s Shape) error {
	if len(s.TelemetryExports) == 0 || r.ForwardsTelemetryExports() {
		return nil
	}
	names := make([]string, len(s.TelemetryExports))
	for i, x := range s.TelemetryExports {
		names[i] = x.Name
	}
	return RefuseUnlessRollback(fmt.Errorf("Observability.exports %s cannot be forwarded from this env's hosted (forge.OnHosted) workloads: their telemetry goes to "+
		"the platform's gateway, and this control plane's gateway does not forward to exports right now (it does not advertise %q), so nothing "+
		"those workloads send would reach them. If exports worked for this env before, try again in a few minutes. Otherwise upgrade the "+
		"control plane, or move the exports to an env that runs on your own cluster or compose, or drop them here",
		strings.Join(names, ", "), CapabilityForwardsTelemetryExports))
}
