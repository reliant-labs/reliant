package envdoc

// THE GO-SIDE LOWERING of a hand-written env document.
//
// A KCL render is post-lowering: kcl/render.k `_lower` and `render` decide
// things the author never wrote. A document may omit what Go can derive; this
// file applies the same default, in the same place, so a document does not
// silently lose a guarantee a KCL env has. Each step names the KCL it mirrors,
// and the internal/cli tests hold the two together (stripping what this file
// derives from every render-contract golden and re-deriving it).
//
// Every step only FILLS what the document left unset, so lowering a document
// that already carries the lowered form — a render saved as a document — is
// the identity.
//
// What only KCL can compute is refused here, naming why (design §3).

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/hostedimage"
	"github.com/reliant-labs/forge/internal/schemagen"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
	"github.com/reliant-labs/forge/pkg/release"
)

// Defaults of the KCL schema (kcl/schema.k), for a block the document
// declares but leaves fields of unset. TestEnvDocumentDefaults_KCLMatchesGo
// renders the empty KCL schemas and compares.
const (
	controlPlaneType     = "control_plane"
	controlPlaneTokenEnv = "FORGE_CONTROL_PLANE_TOKEN"
	// defaultGoMemoryLimitPercent is render.k DEFAULT_GO_MEMORY_LIMIT_PERCENT.
	defaultGoMemoryLimitPercent = 90
)

// observabilitySignalDefaults are kcl/schema.k ObservabilitySignals' defaults.
var observabilitySignalDefaults = map[string]bool{
	"traces": true, "metrics": true, "logs": true, "metadata": true, "browser": true, "replay": false,
}

// runsAProcess is render.k _RUNS_A_PROCESS; hasMemoryLimit is _HAS_MEMORY_LIMIT.
var (
	runsAProcess   = map[string]bool{"host": true, "cluster": true, "hosted": true, "external": true}
	hasMemoryLimit = map[string]bool{"cluster": true, "hosted": true}
)

// Lower applies the Go-side lowering to a checked document, in place.
func Lower(doc map[string]any, opts Options) error {
	project, _ := doc["project"].(string)
	env, _ := doc["env"].(string)
	lowerControlPlane(doc)
	lowerObservability(doc)
	if err := checkClientApps(doc); err != nil {
		return err
	}
	if err := lowerGenAIContent(doc); err != nil {
		return err
	}
	if err := lowerObservabilityRead(doc); err != nil {
		return err
	}
	if err := checkAnalyticsMode(doc); err != nil {
		return err
	}
	statedTag, tag := statedImageTag(doc, env), imageTag(doc, env, opts)
	doc["image_tag"] = tag
	workloads, _ := doc["workloads"].([]any)
	names := map[string]bool{}
	for _, raw := range workloads {
		if w, ok := raw.(map[string]any); ok {
			name, _ := w["name"].(string)
			names[name] = true
		}
	}
	var problems []string
	var records []any
	// stated is each workload's spec as the document stated it, before the
	// lowering: a Workload record the document carries for it is the
	// derived one when it equals this (syncRecords).
	stated := map[string]map[string]any{}
	lowered := map[string]map[string]any{}
	for _, raw := range workloads {
		w, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := w["name"].(string)
		rt := runtimeType(w)
		spec := specOf(w)
		kind := kindOf(w, spec)
		problems = append(problems, maskViolations(w, spec, rt, kind)...)
		problems = append(problems, danglingRefs(name, spec, w, names)...)
		// The hosted mask is Go's already: the deploy path runs
		// Workload.Validate(ProfileRestricted) on the PINNED spec
		// (deploytarget.PreflightHosted), for a document as for KCL. Running
		// it here, before the publish pins the artifact name to repo@digest,
		// would refuse every forge-built hosted workload.
		if spec == nil {
			spec = map[string]any{}
			w["spec"] = spec
		}
		stated[name] = cloneSpec(spec)
		problems = append(problems, lowerImages(w, spec, rt, statedTag, tag, opts)...)
		// The workload's kind is stated once; the spec carries it (the
		// parser refuses the two disagreeing).
		if k, _ := w["kind"].(string); k != "" && k != string(deployv1alpha1.DefaultWorkloadKind) {
			setDefault(spec, "kind", k)
		}
		deriveEnv(w, spec, rt, kind, project, env, opts.Release)
		defaultProbes(w, spec, kind)
		if rt == "cluster" && kind != "tool" {
			records = append(records, workloadRecord(w, spec, project, env, opts.Release))
			lowered[name] = spec
		}
	}
	problems = append(problems, syncRecords(doc, stated, lowered)...)
	if len(problems) > 0 {
		return fmt.Errorf("the document declares what this runtime cannot honour:\n  - %s", strings.Join(problems, "\n  - "))
	}
	addWorkloadRecords(doc, records)
	return nil
}

// lowerControlPlane fills a declared control_plane's unset fields with
// kcl/schema.k ControlPlane's defaults: Reliant's endpoint, its token env and
// its registry.
func lowerControlPlane(doc map[string]any) {
	cp, ok := doc["control_plane"].(map[string]any)
	if !ok {
		return
	}
	setDefault(cp, "type", controlPlaneType)
	setDefault(cp, "endpoint", cloud.DefaultEndpoint)
	setDefault(cp, "token_env", controlPlaneTokenEnv)
	setDefault(cp, "registry_host", hostedimage.DefaultRegistryHost)
}

// lowerObservability fills a declared observability block's switch, signals
// and sampling ratio with kcl/schema.k Observability's defaults: a block that
// says only where telemetry goes is on, with every signal the schema turns on
// by default.
func lowerObservability(doc map[string]any) {
	o, ok := doc["observability"].(map[string]any)
	if !ok {
		return
	}
	setDefault(o, "enabled", true)
	sig, _ := o["signals"].(map[string]any)
	if sig == nil {
		sig = map[string]any{}
		o["signals"] = sig
	}
	for k, v := range observabilitySignalDefaults {
		setDefault(sig, k, v)
	}
	// A hand-written document has no render.k policy. Preserve explicit
	// opt-outs when projecting it into the release shape, including profiles
	// (whose absence, unlike false, is not an opt-out).
	if _, exists := o["policy"]; !exists {
		enabled, _ := o["enabled"].(bool)
		disabled := []string{}
		for _, category := range []string{"browser", "logs", "metadata", "metrics", "profiles", "traces"} {
			if on, declared := sig[category].(bool); !enabled || (declared && !on) {
				disabled = append(disabled, category)
			}
		}
		optIn := []string{}
		if enabled && sig["replay"] == true {
			optIn = append(optIn, "replay")
		}
		o["policy"] = map[string]any{"enabled": enabled, "disabled": disabled, "opt_in": optIn}
	}
	sm, _ := o["sampling"].(map[string]any)
	if sm == nil {
		sm = map[string]any{}
		o["sampling"] = sm
	}
	setDefault(sm, "traces_ratio", json.Number("1"))
}

// checkClientApps mirrors kcl/schema.k ClientApp and the Bundle and
// Observability checks, for the top-level client_apps and the deprecated
// observability.client_apps. An app on both lists is one app and must agree.
func checkClientApps(doc map[string]any) error {
	o, _ := doc["observability"].(map[string]any)
	legacy, _ := o["client_apps"].([]any)
	if len(legacy) > 0 && o["enabled"] != true {
		return errors.New("observability.client_apps requires enabled observability (declare the apps on client_apps to sign them in without telemetry)")
	}
	top, _ := doc["client_apps"].([]any)
	topApps, err := checkClientAppList("client_apps", top)
	if err != nil {
		return err
	}
	legacyApps, err := checkClientAppList("observability.client_apps", legacy)
	if err != nil {
		return err
	}
	for name, l := range legacyApps {
		if t, both := topApps[name]; both && (t["platform"] != l["platform"] || t["app_id"] != l["app_id"]) {
			return fmt.Errorf("client app %q is declared on both client_apps and observability.client_apps with different values: declare it once, on client_apps", name)
		}
	}
	for name, a := range topApps {
		if f, _ := a["frontend"].(string); f != "" && !hasNamed(doc["frontends"], f) {
			return fmt.Errorf("client_apps: %q names frontend %q, which this env does not declare", name, f)
		}
	}
	seen := map[string]string{}
	for _, apps := range []map[string]map[string]any{topApps, legacyApps} {
		for name, a := range apps {
			if signIn, _ := a["sign_in"].(bool); a["platform"] != "react-native" || !signIn {
				continue
			}
			id, _ := a["app_id"].(string)
			if other, dup := seen[id]; dup && other != name {
				return fmt.Errorf("client_apps %q and %q are both react-native with sign_in and app_id %q: the app id is the sign-in redirect scheme, so it must be unique", other, name, id)
			}
			seen[id] = name
		}
	}
	return nil
}

func hasNamed(list any, name string) bool {
	items, _ := list.([]any)
	for _, raw := range items {
		if m, _ := raw.(map[string]any); m != nil && m["name"] == name {
			return true
		}
	}
	return false
}

// checkClientAppList validates one list and returns its apps by name.
func checkClientAppList(field string, apps []any) (map[string]map[string]any, error) {
	byName := map[string]map[string]any{}
	for i, raw := range apps {
		app, _ := raw.(map[string]any)
		name, _ := app["name"].(string)
		platform, _ := app["platform"].(string)
		appID, _ := app["app_id"].(string)
		if !clientAppNameRE.MatchString(name) {
			return nil, fmt.Errorf("%s[%d].name must be 1..63 lowercase letters, digits, '_', '.' or '-', starting with a letter or digit", field, i)
		}
		if byName[name] != nil {
			return nil, fmt.Errorf("%s declares name %q twice", field, name)
		}
		byName[name] = app
		if !slices.Contains([]string{"ios", "android", "react-native"}, platform) {
			return nil, fmt.Errorf("%s[%d].platform must be ios, android or react-native", field, i)
		}
		if !clientAppIDRE.MatchString(appID) {
			return nil, fmt.Errorf("%s[%d].app_id must be a bundle identifier or package name (1..255 letters, digits, '.', '_' or '-', starting with a letter or digit)", field, i)
		}
		if v, ok := app["sign_in"]; ok && v != nil {
			if _, isBool := v.(bool); !isBool {
				return nil, fmt.Errorf("%s[%d].sign_in must be a boolean", field, i)
			}
		}
		if p, _ := app["redirect_path"].(string); p != "" {
			if signIn, _ := app["sign_in"].(bool); !signIn {
				return nil, fmt.Errorf("%s[%d].redirect_path is the sign-in redirect, but the app does not sign in: set sign_in: true on the app to sign it in, or remove redirect_path", field, i)
			}
		}
		if p, _ := app["redirect_path"].(string); p != "" && !clientAppRedirectPathRE.MatchString(p) {
			return nil, fmt.Errorf("%s[%d].redirect_path must be an absolute path (a single leading '/', no query, fragment or whitespace)", field, i)
		}
		if l, _ := app["universal_link"].(string); l != "" && !clientAppUniversalLinkRE.MatchString(l) {
			return nil, fmt.Errorf("%s[%d].universal_link must be an exact https URL (no query, fragment, wildcard or user info)", field, i)
		}
		if f, _ := app["frontend"].(string); f != "" && !clientAppNameRE.MatchString(f) {
			return nil, fmt.Errorf("%s[%d].frontend must name a frontend", field, i)
		}
		if t, _ := app["apple_team_id"].(string); t != "" && !clientAppTeamIDRE.MatchString(t) {
			return nil, fmt.Errorf("%s[%d].apple_team_id must be the 10-character Apple Developer Team ID", field, i)
		}
		fps, _ := app["android_cert_fingerprints"].([]any)
		for _, fp := range fps {
			if s, _ := fp.(string); s != "debug" && !clientAppFingerprintRE.MatchString(s) {
				return nil, fmt.Errorf("%s[%d].android_cert_fingerprints must be SHA-256 fingerprints, 32 colon-separated hex bytes (or \"debug\")", field, i)
			}
		}
		site, _ := app["associated_site"].(string)
		if site != "" && !clientAppNameRE.MatchString(site) {
			return nil, fmt.Errorf("%s[%d].associated_site must name a frontend", field, i)
		}
		if link, _ := app["universal_link"].(string); site != "" && link == "" {
			return nil, fmt.Errorf("%s[%d]: associated_site serves the association files of the app's universal_link, so set universal_link", field, i)
		}
	}
	return byName, nil
}

var (
	clientAppNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,62}$`)
	clientAppIDRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)

	clientAppRedirectPathRE  = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()+;=:@%/-]{0,254}$`)
	clientAppUniversalLinkRE = regexp.MustCompile(`^https://[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?(:[0-9]{1,5})?(/[A-Za-z0-9._~!$&'()+;=:@%/-]*)?$`)
	clientAppTeamIDRE        = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	clientAppFingerprintRE   = regexp.MustCompile(`^([0-9A-Fa-f]{2}:){31}[0-9A-Fa-f]{2}$`)
)

// genAIContentDefaults are kcl/schema.k GenAIContent's defaults: both
// switches off.
var genAIContentDefaults = map[string]any{
	"messages": "off", "tool_io": "off", "sample": json.Number("1"),
	"max_attribute_bytes": json.Number("65536"), "retention_days": json.Number("14"),
}

// lowerGenAIContent fills a declared observability.genai_content with
// GenAIContent's defaults and holds it to the KCL schema's checks, which a
// document never runs through: a switch is "on" or "off" (anything else
// would read as off, silently), and the bounds are the schema's.
func lowerGenAIContent(doc map[string]any) error {
	o, _ := doc["observability"].(map[string]any)
	c, ok := o["genai_content"].(map[string]any)
	if !ok {
		return nil
	}
	for k, v := range genAIContentDefaults {
		setDefault(c, k, v)
	}
	var problems []string
	for _, k := range []string{"messages", "tool_io"} {
		if v, _ := c[k].(string); v != "on" && v != "off" {
			problems = append(problems, fmt.Sprintf("observability.genai_content.%s must be \"on\" or \"off\"", k))
		}
	}
	num := func(k string) float64 {
		f, _ := strconv.ParseFloat(fmt.Sprint(c[k]), 64)
		return f
	}
	if v := num("sample"); !(v > 0 && v <= 1) {
		problems = append(problems, "observability.genai_content.sample must be in (0, 1]")
	}
	if v := num("max_attribute_bytes"); v < 1024 || v > 1048576 {
		problems = append(problems, "observability.genai_content.max_attribute_bytes must be 1024..1048576")
	}
	if v := num("retention_days"); v < 1 || v > 400 {
		problems = append(problems, "observability.genai_content.retention_days must be 1..400")
	}
	redact, _ := c["redact"].([]any)
	for i, r := range redact {
		s, _ := r.(string)
		if s == "" {
			problems = append(problems, fmt.Sprintf("observability.genai_content.redact[%d] must be a non-empty pattern", i))
		} else if _, err := regexp.Compile(s); err != nil {
			problems = append(problems, fmt.Sprintf("observability.genai_content.redact[%d] is not an RE2 pattern", i))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// lowerObservabilityRead fills a declared observability.read with
// kcl/schema.k PrometheusRead's defaults and holds it to the schema's and the
// Bundle's checks, which a document never runs through, then derives
// fail_on_explicit when the document does not state it: the document's
// release_health.fail_on whenever it declares one.
func lowerObservabilityRead(doc map[string]any) error {
	o, _ := doc["observability"].(map[string]any)
	r, ok := o["read"].(map[string]any)
	if !ok {
		return nil
	}
	p, _ := r["prometheus"].(map[string]any)
	if p == nil {
		return errors.New("observability.read declares no source: set read.prometheus.url")
	}
	if o["enabled"] != true {
		return errors.New("observability.read requires enabled observability")
	}
	if d, _ := o["destination"].(map[string]any); d != nil && d["token_from_control_plane"] == true {
		return errors.New("observability.read is declared beside destination.token_from_control_plane: this env's telemetry is stored by the control plane, which is its read path")
	}
	workloads, _ := doc["workloads"].([]any)
	for _, raw := range workloads {
		if w, _ := raw.(map[string]any); runtimeType(w) == "hosted" {
			return fmt.Errorf("observability.read is declared, but workload %v runs on the hosted runtime, whose telemetry the control plane stores and reads", w["name"])
		}
	}
	labels, _ := p["labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
		p["labels"] = labels
	}
	setDefault(labels, "service", "service_name")
	setDefault(labels, "version", "service_version")
	setDefault(p, "judge_by", "version")
	var problems []string
	u, _ := p["url"].(string)
	if !readURLRE.MatchString(u) {
		problems = append(problems, "observability.read.prometheus.url must be a URL like https://host[:port][/path], with no user info, query or trailing slash")
	} else if !strings.HasPrefix(u, "https://") && !slices.Contains([]string{"localhost", "127.0.0.1", "[::1]"}, readURLHost(u)) {
		problems = append(problems, "observability.read.prometheus.url is plain http: use https://, or a loopback host (a kubectl port-forward)")
	}
	if v, ok := p["tenant"].(string); ok && !readTenantRE.MatchString(v) {
		problems = append(problems, "observability.read.prometheus.tenant must be 1..150 of letters, digits and !._*'()-")
	}
	svc, _ := labels["service"].(string)
	ver, _ := labels["version"].(string)
	if !promLabelRE.MatchString(svc) || !promLabelRE.MatchString(ver) || svc == ver {
		problems = append(problems, "observability.read.prometheus.labels.service and .version must be two different Prometheus label names")
	}
	sel, _ := p["selector"].(map[string]any)
	for k, v := range sel {
		if s, _ := v.(string); !promLabelRE.MatchString(k) || strings.HasPrefix(k, "__") || s == "" || k == ver {
			problems = append(problems, fmt.Sprintf("observability.read.prometheus.selector[%q] must be a Prometheus label name other than the version label, with a non-empty value", k))
		}
	}
	if jb, _ := p["judge_by"].(string); jb != "version" && jb != "time" {
		problems = append(problems, `observability.read.prometheus.judge_by must be "version" or "time"`)
	}
	if v, ok := p["token_env"]; ok {
		if s, _ := v.(string); !envVarRE.MatchString(s) {
			problems = append(problems, "observability.read.prometheus.token_env must be an environment variable name")
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return errors.New(strings.Join(problems, "; "))
	}
	if _, set := r["fail_on_explicit"]; !set {
		// A document says what it declares: a release_health.fail_on it
		// carries is named explicitly, whatever its codes, even the default
		// list (which KCL cannot tell from the default; render.k).
		explicit := []any{}
		if h, _ := doc["release_health"].(map[string]any); h != nil {
			if list, ok := h["fail_on"].([]any); ok {
				var codes []string
				for _, c := range list {
					if s, ok := c.(string); ok {
						codes = append(codes, s)
					}
				}
				sort.Strings(codes)
				for _, c := range slices.Compact(codes) {
					explicit = append(explicit, c)
				}
			}
		}
		r["fail_on_explicit"] = explicit
	}
	return nil
}

var (
	// readURLRE is kcl/schema.k _LLM_URL_PATTERN, which PrometheusRead.url
	// is checked against.
	readURLRE    = regexp.MustCompile(`^https?://([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*|\[[0-9A-Fa-f:.]+\])(:[0-9]{1,5})?(/[^?#@]*[^/?#@])?$`)
	readTenantRE = regexp.MustCompile(`^[A-Za-z0-9!._*'()-]{1,150}$`)
	promLabelRE  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
	envVarRE     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// readURLHost is kcl/schema.k _llm_url_host: the host of a URL readURLRE
// accepts, lowercased, an IPv6 literal with its brackets.
func readURLHost(u string) string {
	rest := u[strings.Index(u, "://")+3:]
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		rest = rest[:i]
	}
	if strings.HasPrefix(rest, "[") {
		if i := strings.IndexByte(rest, ']'); i >= 0 {
			return strings.ToLower(rest[:i+1])
		}
	}
	if i := strings.IndexByte(rest, ':'); i >= 0 {
		rest = rest[:i]
	}
	return strings.ToLower(rest)
}

// checkAnalyticsMode holds a declared observability.analytics.mode and
// .properties to kcl/schema.k ProjectAnalytics' checks, which a document never
// runs through. It matters more than most: the mode is a privacy ceiling the
// platform enforces, and a misspelled one ("aggregated") would otherwise read as
// the default, identified, storing every user id the author meant to forbid.
func checkAnalyticsMode(doc map[string]any) error {
	o, _ := doc["observability"].(map[string]any)
	a, ok := o["analytics"].(map[string]any)
	if !ok {
		return nil
	}
	mode := "identified"
	if v, present := a["mode"]; present && v != nil {
		s, _ := v.(string)
		switch s {
		case "off", "aggregate", "identified", "full":
			mode = s
		default:
			return fmt.Errorf("observability.analytics.mode must be \"off\", \"aggregate\", \"identified\" or \"full\"")
		}
	}
	props, _ := a["properties"].([]any)
	if v, present := a["properties"]; present && v != nil && props == nil {
		return fmt.Errorf("observability.analytics.properties must be a list of property keys")
	}
	var problems []string
	if len(props) > 0 && mode != "aggregate" {
		problems = append(problems, fmt.Sprintf("observability.analytics.properties lists the product properties \"aggregate\" keeps, and mode is %q: drop properties or set mode: aggregate", mode))
	}
	if len(props) > 50 {
		problems = append(problems, "observability.analytics.properties lists at most 50 properties")
	}
	seen := map[string]bool{}
	for i, p := range props {
		s, _ := p.(string)
		switch {
		case !release.IsKeepableAnalyticsProperty(s):
			problems = append(problems, fmt.Sprintf("observability.analytics.properties[%d] is not a property key: up to 128 letters, digits, '_', '.', ':' and '-', starting with a letter or digit, no `product.` prefix", i))
		case seen[s]:
			problems = append(problems, fmt.Sprintf("observability.analytics.properties[%d] repeats %q", i, s))
		}
		seen[s] = true
	}
	if mode == "aggregate" {
		problems = append(problems, checkAnalyticsKept(a, seen)...)
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// checkAnalyticsKept holds an "aggregate" document to the Bundle checks over
// what it keeps (kcl/schema.k _analytics_kept_properties): its properties
// (declared, already checked and collected in kept) plus every count's
// group_by and every funnel step's where key. The control plane refuses a
// ceiling keeping a key it cannot keep (release.IsKeepableAnalyticsProperty),
// or more than release.MaxAnalyticsProperties (kcl/schema.k
// _ANALYTICS_MAX_KEPT).
func checkAnalyticsKept(analytics map[string]any, kept map[string]bool) []string {
	var problems []string
	keep := func(field, key string) {
		if kept[key] {
			return
		}
		kept[key] = true
		if !release.IsKeepableAnalyticsProperty(key) {
			problems = append(problems, fmt.Sprintf("%s keeps %q, which the platform cannot keep: a kept product property starts with a letter or digit and has no `product.` prefix; rename the prop, or leave mode at identified", field, key))
		}
	}
	counts, _ := analytics["counts"].([]any)
	for i, raw := range counts {
		c, _ := raw.(map[string]any)
		groupBy, _ := c["group_by"].([]any)
		for _, g := range groupBy {
			s, _ := g.(string)
			keep(fmt.Sprintf("observability.analytics.counts[%d].group_by", i), s)
		}
	}
	funnels, _ := analytics["funnels"].([]any)
	for i, raw := range funnels {
		f, _ := raw.(map[string]any)
		steps, _ := f["step_filters"].([]any)
		for j, rawStep := range steps {
			st, _ := rawStep.(map[string]any)
			where, _ := st["where"].(map[string]any)
			for _, k := range slices.Sorted(maps.Keys(where)) {
				keep(fmt.Sprintf("observability.analytics.funnels[%d].step_filters[%d].where", i, j), k)
			}
		}
	}
	if len(kept) > release.MaxAnalyticsProperties {
		problems = append(problems, fmt.Sprintf("observability.analytics mode aggregate keeps %d distinct product properties (its properties, every count's group_by and every funnel step's where key): at most %d", len(kept), release.MaxAnalyticsProperties))
	}
	return problems
}

func setDefault(m map[string]any, k string, v any) {
	if cur, ok := m[k]; !ok || cur == nil {
		m[k] = v
	}
}

func runtimeType(w map[string]any) string {
	rt, _ := w["runtime"].(map[string]any)
	t, _ := rt["type"].(string)
	return t
}

func specOf(w map[string]any) map[string]any {
	s, _ := w["spec"].(map[string]any)
	return s
}

func hasBuild(w map[string]any) bool {
	b, ok := w["build"].(map[string]any)
	return ok && b != nil
}

func buildType(w map[string]any) string {
	b, _ := w["build"].(map[string]any)
	t, _ := b["type"].(string)
	return strings.ToLower(strings.TrimSpace(t))
}

// kindOf is the workload's kind: its own `kind`, else spec.kind, else the
// default (decodeWorkload refuses the two disagreeing).
func kindOf(w, spec map[string]any) string {
	if k, _ := w["kind"].(string); k != "" {
		return k
	}
	if k, _ := spec["kind"].(string); k != "" {
		return k
	}
	return string(deployv1alpha1.DefaultWorkloadKind)
}

// decodeSpec reads the spec into its Go type, for checks that live there.
// The parser decodes it strictly later; a spec this cannot read fails there,
// with that error.
func decodeSpec(spec map[string]any) deployv1alpha1.WorkloadSpec {
	var s deployv1alpha1.WorkloadSpec
	if b, err := json.Marshal(spec); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

// --- env: render.k _derived_env -------------------------------------------

// envEntry finds the spec.env entry named k: its index, or -1.
func envEntry(entries []any, k string) int {
	for i, e := range entries {
		if m, ok := e.(map[string]any); ok && m["name"] == k {
			return i
		}
	}
	return -1
}

// envSet is render.k _env_set: the key is present and is not a blank literal.
func envSet(entries []any, k string) bool {
	i := envEntry(entries, k)
	if i < 0 {
		return false
	}
	m := entries[i].(map[string]any)
	for key, v := range m {
		if key == "name" || v == nil {
			continue
		}
		if s, ok := v.(string); ok && s == "" && key == "value" {
			continue
		}
		return true
	}
	return false
}

// envString is a literal env value, "" for a reference or an unset key
// (render.k _env_str).
func envString(entries []any, k string) string {
	i := envEntry(entries, k)
	if i < 0 {
		return ""
	}
	s, _ := entries[i].(map[string]any)["value"].(string)
	return s
}

// otelEncode is render.k _otel_encode.
func otelEncode(v string) string {
	return strings.NewReplacer("%", "%25", ",", "%2C", "=", "%3D", " ", "%20").Replace(v)
}

// resourceAttributes is render.k _otel_resource_attributes.
func resourceAttributes(project, env, release string) string {
	var parts []string
	if env != "" {
		parts = append(parts, "deployment.environment.name="+otelEncode(env))
	}
	parts = append(parts, "service.namespace="+otelEncode(project))
	if release != "" {
		parts = append(parts, "service.version="+otelEncode(release))
	}
	return strings.Join(parts, ",")
}

// deriveEnv fills the env keys render.k _derived_env derives from what the
// document holds: the telemetry identity every process carries, and
// GOMEMLIMIT for a Go process under a memory limit. A key the author set
// wins; a blank one keeps its position and takes the derived value.
func deriveEnv(w, spec map[string]any, rt, kind, project, env, release string) {
	if !runsAProcess[rt] || kind == "tool" {
		return
	}
	entries, _ := spec["env"].([]any)
	set := func(k, v string) {
		if v == "" || envSet(entries, k) {
			return
		}
		if i := envEntry(entries, k); i >= 0 {
			entries[i] = map[string]any{"name": k, "value": v}
			return
		}
		entries = append(entries, map[string]any{"name": k, "value": v})
	}
	name, _ := w["name"].(string)
	set("OTEL_SERVICE_NAME", name)
	set("OTEL_RESOURCE_ATTRIBUTES", resourceAttributes(project, env, release))
	if hasMemoryLimit[rt] && !envSet(entries, "GOGC") {
		set("GOMEMLIMIT", goMemLimit(w, spec))
	}
	if len(entries) > 0 {
		spec["env"] = entries
	}
}

// goMemLimit is render.k _gomemlimit for a workload whose env leaves
// GOMEMLIMIT and GOGC unset: the default percent of a Go build's memory
// limit (the limit, else the request, else the default request).
func goMemLimit(w, spec map[string]any) string {
	if buildType(w) != "go" {
		return ""
	}
	// An unset block decodes to the zero Resources, whose defaults are the
	// default request: the same answer as KCL's `_TResources {}`.
	bytes := decodeSpec(map[string]any{"resources": spec["resources"]}).Resources.WithDefaults().MemoryLimitBytes
	mib := bytes * defaultGoMemoryLimitPercent / 100 / (1 << 20)
	if mib <= 0 {
		return ""
	}
	return strconv.FormatInt(mib, 10) + "MiB"
}

// --- probes: render.k _default_probes ---------------------------------------

// defaultProbes gives a forge-built service (or an operator with ports) the
// readiness/liveness/startup probes ADR 0002 §5 promises, when the document
// declares none: the paths from READINESS_PATHS / LIVENESS_PATHS, on PORT or
// the `http` port.
func defaultProbes(w, spec map[string]any, kind string) {
	if p, ok := spec["probes"]; ok && p != nil {
		return
	}
	ports, _ := spec["ports"].([]any)
	if !hasBuild(w) || !(kind == "service" || (kind == "operator" && len(ports) > 0)) {
		return
	}
	entries, _ := spec["env"].([]any)
	ready := probePath(entries, "READINESS_PATHS", deployv1alpha1.DefaultReadinessPath)
	p := deployv1alpha1.Probes{
		StartupPath:   ready,
		ReadinessPath: ready,
		LivenessPath:  probePath(entries, "LIVENESS_PATHS", deployv1alpha1.DefaultLivenessPath),
		Port:          int32(probePort(entries, ports)),
	}.WithDefaults()
	b, _ := json.Marshal(p)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	spec["probes"] = m
}

// probePath is render.k _probe_path: the first path of a comma-separated
// list in env name, else the default.
func probePath(entries []any, name, def string) string {
	for _, p := range strings.Split(envString(entries, name), ",") {
		if p = strings.TrimSpace(p); p != "" {
			return p
		}
	}
	return def
}

// probePort is render.k _probe_port / _http_port: PORT when it is a literal
// number, else the port named http, else the first, else 8080.
func probePort(entries []any, ports []any) int {
	if p := envString(entries, "PORT"); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 {
			return n
		}
	}
	first := 0
	for i, raw := range ports {
		m, _ := raw.(map[string]any)
		n := intOf(m["port"])
		if i == 0 {
			first = n
		}
		if m["name"] == "http" {
			return n
		}
	}
	if first > 0 {
		return first
	}
	return 8080
}

func intOf(v any) int {
	switch n := v.(type) {
	case json.Number:
		i, _ := n.Int64()
		return int(i)
	case float64:
		return int(n)
	case int:
		return n
	}
	return 0
}

// --- manifests: render.k _workload_record -----------------------------------

// workloadRecord is the forge.dev/v1alpha1 Workload record a cluster-bound
// workload becomes in the applyable stream: what pkg/deploy.RenderWorkloads
// expands, carrying the same spec.
func workloadRecord(w, spec map[string]any, project, env, release string) map[string]any {
	name, _ := w["name"].(string)
	rt, _ := w["runtime"].(map[string]any)
	cluster, _ := rt["cluster"].(string)
	ns, _ := rt["namespace"].(string)
	partOf := project
	if partOf == "" {
		partOf = name
	}
	labels := map[string]any{
		"app.kubernetes.io/name":       name,
		"app.kubernetes.io/managed-by": "forge",
		"app.kubernetes.io/part-of":    partOf,
		"forge.dev/cluster":            cluster,
	}
	if env != "" {
		labels["forge.dev/env"] = env
	}
	if u, _ := w["delivery_unit"].(string); u != "" {
		labels["forge.dev/delivery-unit"] = u
	}
	if release != "" {
		labels["app.kubernetes.io/version"] = release
	}
	return map[string]any{
		"apiVersion": "forge.dev/v1alpha1",
		"kind":       "Workload",
		"metadata":   map[string]any{"name": name, "namespace": ns, "labels": labels},
		"spec":       spec,
	}
}

// addWorkloadRecords puts each record in the stream unless the document
// already carries a Workload record of that name (a render saved as a
// document does).
func addWorkloadRecords(doc map[string]any, records []any) {
	if len(records) == 0 {
		return
	}
	manifests, _ := doc["manifests"].([]any)
	have := map[string]bool{}
	for _, raw := range manifests {
		m, _ := raw.(map[string]any)
		if m["kind"] == "Workload" {
			md, _ := m["metadata"].(map[string]any)
			n, _ := md["name"].(string)
			have[n] = true
		}
	}
	for _, r := range records {
		md := r.(map[string]any)["metadata"].(map[string]any)
		if !have[md["name"].(string)] {
			manifests = append(manifests, r)
		}
	}
	doc["manifests"] = manifests
}

// syncRecords keeps a Workload record the document carries (a render saved
// as a document does) equal to its workload's lowered spec, the
// render-contract invariant: a record whose spec is the workload's stated
// spec takes the lowered one, so a re-derived image (a new tag, a pushed
// digest, a snapshot pin) reaches the applied stream. A record that differs
// from its workload while the lowering changed the workload is refused: the
// two would deploy different things.
func syncRecords(doc map[string]any, stated, lowered map[string]map[string]any) []string {
	manifests, _ := doc["manifests"].([]any)
	var problems []string
	for _, raw := range manifests {
		m, _ := raw.(map[string]any)
		if m["kind"] != "Workload" {
			continue
		}
		md, _ := m["metadata"].(map[string]any)
		name, _ := md["name"].(string)
		spec, ok := lowered[name]
		if !ok {
			continue
		}
		switch rec, _ := m["spec"].(map[string]any); {
		case reflect.DeepEqual(rec, stated[name]):
			m["spec"] = spec
		case !reflect.DeepEqual(spec, stated[name]) && !reflect.DeepEqual(rec, spec):
			problems = append(problems, fmt.Sprintf("workload %q: its Workload record in manifests[] states a different spec than workloads[]: "+
				"drop the record — forge derives it from the workload", name))
		}
	}
	return problems
}

// cloneSpec deep-copies a decoded JSON object.
func cloneSpec(m map[string]any) map[string]any {
	b, err := json.Marshal(m)
	if err != nil {
		return nil
	}
	v, err := schemagen.DecodeJSON(b)
	if err != nil {
		return nil
	}
	out, _ := v.(map[string]any)
	return out
}

// --- checks: render.k _check_requires / _check_before ------------------------

func danglingRefs(name string, spec, w map[string]any, names map[string]bool) []string {
	var out []string
	check := func(field string, list []any, allow string) {
		for _, raw := range list {
			ref, _ := raw.(string)
			if ref == "" || ref == allow || names[ref] {
				continue
			}
			out = append(out, fmt.Sprintf("workload %q: %s names %q, which this env does not declare", name, field, ref))
		}
	}
	reqs, _ := w["requires"].([]any)
	check("requires", reqs, "")
	before, _ := spec["before"].([]any)
	check("spec.before", before, "*")
	return out
}

// --- the runtime mask: render.k _mask_violations ------------------------------

// localRefused is render.k _LOCAL_REFUSED: spec fields a local process cannot
// honour, and why. composeRefused and buildOnlyRefused are _COMPOSE_REFUSED
// and _BUILD_ONLY_REFUSED. TestEnvDocumentMaskMatchesKCL reads the three
// tables out of kcl/render.k and fails when the key sets differ.
var localRefused = map[string]string{
	"storageGiB":                    "a local process has no volume to provision; use a host path in its config",
	"namespacedRBAC":                "a local process has no Kubernetes identity to grant it to",
	"clusterRBAC":                   "a local process has no Kubernetes identity to grant it to",
	"configRead":                    "a local process has no Kubernetes identity to scope",
	"serviceAccount":                "a local process has no Kubernetes identity",
	"serviceAccountAnnotations":     "a local process has no Kubernetes identity to annotate",
	"sidecars":                      "a local process has no pod to add a container to",
	"volumes":                       "a local process has no pod to mount into; it reads the host filesystem",
	"nodeSelector":                  "a local process is not scheduled onto nodes",
	"tolerations":                   "a local process is not scheduled onto nodes",
	"podAnnotations":                "a local process has no pod to annotate",
	"priorityClassName":             "a local process is not scheduled, so there is no pod to rank",
	"enableServiceLinks":            "a local process has no pod, so Kubernetes injects no service links",
	"strategy":                      "a local process has no Deployment to roll out; forge env up starts it once",
	"securityContext":               "a local process runs as the user who started it",
	"terminationGracePeriodSeconds": "a local process is stopped by forge env down, not by a kubelet",
}

var composeRefused = func() map[string]string {
	m := map[string]string{
		"preStopSeconds": "the compose file owns how its service stops; set stop_grace_period there",
		"build":          "compose builds its own image from the compose file; drop `build`, or bind a runtime forge builds for",
		"ports":          "the compose file owns the published ports; declare them there",
		"probes":         "the compose file owns the healthcheck; declare it there",
		"replicas":       "the compose file owns the scale",
		"autoscale":      "the compose file owns the scale; compose runs no autoscaler",
		"command":        "the compose file owns the container's command",
		"args":           "the compose file owns the container's command",
		"resources":      "the compose file owns the container's resources",
		"schedule":       "compose has no cron",
		"crds":           "compose has no Kubernetes API",
	}
	for k, v := range localRefused {
		m[k] = v
	}
	return m
}()

var buildOnlyRefused = map[string]string{
	"ports":      "a build-only workload is never run, so nothing listens",
	"probes":     "a build-only workload is never run, so there is nothing to probe",
	"replicas":   "a build-only workload is never run",
	"autoscale":  "a build-only workload is never run, so there is nothing to scale",
	"storageGiB": "a build-only workload is never run",
}

// specSet is render.k _set: a field is set when it is truthy, except
// replicas, which is set when it is not 1. `build` lives on the workload, not
// its spec.
func specSet(w, spec map[string]any, f string) bool {
	var v any
	if f == "build" {
		v = w["build"]
	} else {
		v = spec[f]
	}
	if f == "replicas" {
		return v != nil && intOf(v) != 1
	}
	// The render emits every workload's resources, defaulted; only a block
	// that differs from the defaults is something the author set.
	if f == "resources" && v != nil {
		r := decodeSpec(map[string]any{"resources": v}).Resources
		return r.WithDefaults() != (deployv1alpha1.Resources{}).WithDefaults()
	}
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

func maskViolations(w, spec map[string]any, rt, kind string) []string {
	name, _ := w["name"].(string)
	refuse := func(table map[string]string) []string {
		var out []string
		keys := make([]string, 0, len(table))
		for k := range table {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, f := range keys {
			if specSet(w, spec, f) {
				out = append(out, fmt.Sprintf("workload %q on the %s runtime: %s: %s", name, rt, f, table[f]))
			}
		}
		return out
	}
	// render.k _source_cidr_violations: only hosted enforces a port's
	// allowedSourceCIDRs, so the runtimes that run its port refuse it.
	var sourceCIDRs []string
	if rt == "host" || rt == "cluster" || rt == "external" {
		for _, p := range decodeSpec(spec).Ports {
			if len(p.AllowedSourceCIDRs) > 0 {
				sourceCIDRs = append(sourceCIDRs, fmt.Sprintf("workload %q on the %s runtime: port %s: allowedSourceCIDRs %v cannot be enforced on this runtime, and forge will not drop it silently (the port would serve every client): only the hosted runtime enforces a per-port source allowlist", name, rt, p.Name, p.AllowedSourceCIDRs))
			}
		}
	}
	switch rt {
	case "host":
		out := slices.Concat(sourceCIDRs, refuse(localRefused))
		if specSet(w, spec, "replicas") {
			out = append(out, fmt.Sprintf("workload %q on the host runtime: replicas: a host workload is one local process; forge env up launches it once", name))
		}
		if specSet(w, spec, "autoscale") {
			out = append(out, fmt.Sprintf("workload %q on the host runtime: autoscale: a host workload is one local process; forge env up launches it once, and nothing scales it", name))
		}
		r, _ := w["runtime"].(map[string]any)
		runner, _ := r["runner"].(string)
		if (runner == "go-run" || runner == "binary" || runner == "delve") && buildType(w) != "go" && !specSet(w, spec, "command") {
			out = append(out, fmt.Sprintf("workload %q on the host runtime: build: the %s runner derives its command from a go build; add one, or set spec.command to run a binary verbatim", name, runner))
		}
		if kind == "cron" || kind == "operator" {
			out = append(out, fmt.Sprintf("workload %q on the host runtime: kind %q cannot run as a local process; bind it to the cluster runtime", name, kind))
		}
		return out
	case "compose":
		return refuse(composeRefused)
	case "build-only":
		out := refuse(buildOnlyRefused)
		if !hasBuild(w) {
			out = append(out, fmt.Sprintf("workload %q on the build-only runtime: build: a build-only workload with no build has nothing to produce", name))
		}
		return out
	}
	return sourceCIDRs
}
