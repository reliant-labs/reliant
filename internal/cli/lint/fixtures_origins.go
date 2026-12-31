// File: internal/cli/lint/fixtures_origins.go
//
// fixtures-live-origin — a step of every `forge lint`: a frontend that serves
// fixtures (Frontend.fixtures, or FIXTURES_SCENARIO in its runtime_config)
// whose runtime config still names a live origin, such as an API_URL copied
// from prod. The fixture session's requests or telemetry then reach a real
// service (forge#2725).
//
// JUDGED: what the browser receives. Where forge writes config.js that is the
// env's typed config.k values under the resolved runtime_config, plus the
// named `apis`. On forge.OnHosted the control plane writes it from
// runtime_config alone.
//
// ORIGIN-SHAPED: an http(s)/ws(s) URL under any key (a URL is one whatever
// its key is called), and a bare host under a key named for an origin
// (originKey: *_URL, *_ENDPOINT, *_ORIGIN, …), where the value alone could
// be any word.
//
// NOT LIVE: empty; a host under .invalid; loopback (it reaches the browser's
// own machine, and is what the dev loop and the scaffolded proto defaults
// name); a path on the page's own origin ("/_api", "/_otel"), which cannot
// name another environment's service.
//
// forge.Fixtures.allow_live names the keys that may stay live, each with a
// reason. An entry naming no key of the document warns and never gates.
//
// GATING. Warn first (lint_rollout_table.go): envs that render today may
// carry a live origin.
package lint

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/reliant-labs/forge/internal/cli/factory"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/linter/finding"
	"github.com/reliant-labs/forge/internal/linter/suppress"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// ruleFixturesLiveOrigin is the rule the lane emits.
const ruleFixturesLiveOrigin = "fixtures-live-origin"

// originKey matches a runtime config key named for an origin, in SNAKE_CASE
// or camelCase.
var originKey = regexp.MustCompile(`(?:(?i:^|_)(?i:url|uri|endpoint|origin|host|dsn)|[a-z0-9](?:Url|Uri|Endpoint|Origin|Host|Dsn))(?i:s)?$`)

// liveOrigins returns the live hosts the values name under key, in order.
// Only the host (and port) is returned: a URL may carry credentials or a
// query.
func liveOrigins(key string, values ...string) []string {
	var out []string
	for _, value := range values {
		for _, v := range splitOrigins(value) {
			if host, ok := liveOrigin(key, strings.TrimSpace(v)); ok && !slices.Contains(out, host) {
				out = append(out, host)
			}
		}
	}
	return out
}

// urlStart is how a further URL of a comma-separated value begins.
var urlStart = regexp.MustCompile(`^\s*(?:(?i:https?|wss?):)?//`)

// splitOrigins splits a comma-separated list of origins. Where the value has
// userinfo, a query or a fragment, only a comma before a URL splits it: a
// piece of any of those must never be read as a host and printed.
func splitOrigins(value string) []string {
	guarded := strings.ContainsAny(value, "@?#")
	var out []string
	for i, part := range strings.Split(value, ",") {
		if i > 0 && guarded && !urlStart.MatchString(part) {
			out[len(out)-1] += "," + part
			continue
		}
		out = append(out, part)
	}
	return out
}

func liveOrigin(key, v string) (string, bool) {
	scheme, _, hasScheme := strings.Cut(v, "://")
	switch {
	case hasScheme:
		switch strings.ToLower(scheme) {
		case "http", "https", "ws", "wss":
		default:
			return "", false
		}
	case strings.HasPrefix(v, "//"):
		v = "https:" + v
	case v == "" || strings.HasPrefix(v, "/") || strings.HasPrefix(v, ".") || strings.ContainsAny(v, "@ \t\n") || !originKey.MatchString(key):
		return "", false
	default:
		// A bare host: it has a dot or a port, so "off" is not one.
		u, err := url.Parse("https://" + v)
		if err != nil || (u.Port() == "" && !strings.Contains(u.Hostname(), ".")) {
			return "", false
		}
		v = u.String()
	}
	u, err := url.Parse(v)
	if err != nil {
		// The error quotes the value, which may carry credentials.
		return "(unparseable URL)", true
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	switch {
	case host == "",
		host == "invalid" || strings.HasSuffix(host, ".invalid"),
		host == "localhost" || strings.HasSuffix(host, ".localhost"):
		return "", false
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
		return "", false
	}
	return u.Host, true
}

// fixturesRender is the part of an env's render the lane reads.
type fixturesRender struct {
	Workloads []fixturesWorkload `json:"workloads"`
	Frontends []fixturesFrontend `json:"frontends"`
}

type fixturesWorkload struct {
	Name string `json:"name"`
}

type fixturesFrontend struct {
	Name    string `json:"name"`
	Runtime struct {
		Type string `json:"type"`
	} `json:"runtime"`
	RuntimeConfig     map[string]string                            `json:"runtime_config"`
	RuntimeConfigSpec map[string]deployv1alpha1.RuntimeConfigValue `json:"runtime_config_spec"`
	APIURLs           map[string]string                            `json:"api_urls"`
	AllowLive         []struct {
		Key string `json:"key"`
	} `json:"fixtures_allow_live"`
}

// scenario is the fixture scenario the frontend's runtime config names, ""
// for none. The spec is read because it is what every runtime renders.
func (f fixturesFrontend) scenario() string {
	if v := f.RuntimeConfigSpec["FIXTURES_SCENARIO"].Value; v != nil {
		return *v
	}
	return ""
}

func (f fixturesFrontend) hosted() bool { return f.Runtime.Type == "hosted" }

// runtimeDoc is the frontend's runtime config as the browser receives it:
// each key's literal strings, and for a hosted forge.WorkloadURL the workload
// whose public URL the control plane writes. typed is the env's config.k
// layer, which a hosted frontend does not get.
func (r fixturesRender) runtimeDoc(f fixturesFrontend, typed map[string]any) (values map[string][]string, workloads map[string]string) {
	values, workloads = map[string][]string{}, map[string]string{}
	if f.hosted() {
		for k, v := range f.RuntimeConfigSpec {
			switch {
			case v.Value != nil:
				values[k] = []string{*v.Value}
			case v.WorkloadURL == nil:
			case k == "API_URL" && slices.Contains(r.Workloads, fixturesWorkload{v.WorkloadURL.Name}):
				// Written as "/_api", on the site's own origin.
				values[k] = []string{"/_api"}
			default:
				workloads[k] = v.WorkloadURL.Name
			}
		}
		return values, workloads
	}
	for k, v := range typed {
		values[k] = typedStrings(v)
	}
	for k, v := range f.RuntimeConfig {
		values[k] = []string{v}
	}
	for name, u := range f.APIURLs {
		values["apis."+name] = []string{u}
	}
	return values, workloads
}

// typedStrings is the text a config.k value holds: itself, or each string of
// a list. None for a value that is not text.
func typedStrings(v any) []string {
	list, ok := v.([]any)
	if !ok {
		list = []any{v}
	}
	var out []string
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// judgeFixturesEnv returns one env's findings, unanchored. typedKnown is
// false when the env's config.k layer could not be read, so an allow_live key
// absent from the document may still be in it.
func judgeFixturesEnv(env string, r fixturesRender, typed map[string]map[string]any, typedKnown bool) []finding.Finding {
	var out []finding.Finding
	for _, f := range r.Frontends {
		scenario := f.scenario()
		if scenario == "" {
			continue
		}
		values, workloads := r.runtimeDoc(f, typed[f.Name])
		allowed := map[string]bool{}
		for _, a := range f.AllowLive {
			allowed[a.Key] = true
			_, literal := values[a.Key]
			_, ref := workloads[a.Key]
			if !literal && !ref && (typedKnown || f.hosted()) {
				out = append(out, finding.Finding{
					Rule: ruleFixturesLiveOrigin, Severity: finding.SeverityWarning,
					Message:     fmt.Sprintf("env %s: frontend %q: fixtures.allow_live names %q, which is no key of its runtime config, so it allows nothing", env, f.Name, a.Key),
					Remediation: "remove the entry, or correct its key",
				})
			}
		}
		report := func(key, reaches string) {
			if allowed[key] {
				return
			}
			blank := fmt.Sprintf("set %s in the frontend's runtime_config to \"\" or to a .invalid host", key)
			if name, ok := strings.CutPrefix(key, "apis."); ok {
				blank = fmt.Sprintf("drop %q from the frontend's apis", name)
			}
			out = append(out, finding.Finding{
				Rule: ruleFixturesLiveOrigin, Severity: finding.SeverityError,
				Message: fmt.Sprintf("env %s: frontend %q serves fixtures (scenario %q), but its runtime config %s reaches %s, so the fixture session's requests or telemetry can reach a real service",
					env, f.Name, scenario, key, reaches),
				Remediation: fmt.Sprintf("%s, or keep it and say why: fixtures = forge.Fixtures {scenario = %q, allow_live = [forge.LiveOriginExemption {key = %q, reason = \"<why>\"}]} "+
					"(move FIXTURES_SCENARIO and FIXTURES_READ_ONLY set in runtime_config into it)", blank, scenario, key),
			})
		}
		for _, key := range slices.Sorted(maps.Keys(values)) {
			for _, host := range liveOrigins(key, values[key]...) {
				report(key, "live host "+host)
			}
		}
		for _, key := range slices.Sorted(maps.Keys(workloads)) {
			report(key, "the live URL of workload "+strconv.Quote(workloads[key]))
		}
	}
	return out
}

// fixturesDeclaration is how a KCL line turns fixtures on.
var fixturesDeclaration = regexp.MustCompile(`\bFixtures\s*\{|\bfixtures\s*=|\bFIXTURES_SCENARIO\b`)

// fixturesLine is the first line of the env's main.k that turns fixtures on,
// or 0: where a finding lands, and where a suppression is read.
func fixturesLine(path string) int {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	for i, l := range strings.Split(string(raw), "\n") {
		if !isKCLCommentLine(l) && fixturesDeclaration.MatchString(l) {
			return i + 1
		}
	}
	return 0
}

// fixturesLaneResult is what the lane found and what it judged.
type fixturesLaneResult struct {
	findings   []finding.Finding
	frontends  int
	unrendered []string
	// untyped are the envs whose config.k layer could not be read.
	untyped []string
}

// fixturesFindings renders each env, with the arguments the other deploy
// lanes use so the run's memo answers, and judges its fixture frontends.
func fixturesFindings(ctx context.Context, projectDir string, cfg *config.ProjectConfig) fixturesLaneResult {
	kclDir := deployKCLDirFor(cfg)
	var res fixturesLaneResult
	entries, err := os.ReadDir(filepath.Join(projectDir, kclDir))
	if err != nil {
		return res
	}
	var all []finding.Finding
	for _, ent := range entries {
		env := ent.Name()
		mainK := filepath.Join(projectDir, kclDir, env, "main.k")
		if _, err := os.Stat(mainK); !ent.IsDir() || err != nil {
			continue
		}
		raw, err := lintKCLRun(ctx, projectDir, mainK, []string{
			"image_tag=" + strconv.Quote("lint"), "namespace=" + strconv.Quote(""), "env=" + strconv.Quote(env),
		})
		var doc struct {
			Output fixturesRender `json:"output"`
		}
		if err != nil || json.Unmarshal(raw, &doc) != nil {
			res.unrendered = append(res.unrendered, env)
			continue
		}
		serving, local := 0, false
		for _, f := range doc.Output.Frontends {
			if f.scenario() != "" {
				serving++
				local = local || !f.hosted()
			}
		}
		if serving == 0 {
			continue
		}
		res.frontends += serving
		var typed map[string]map[string]any
		typedKnown := true
		if local {
			// A second, small evaluation (config.k alone), for the envs
			// that serve fixtures only.
			if typed, err = factory.TypedFrontendRuntimeValues(projectDir, env); err != nil {
				typedKnown = false
				res.untyped = append(res.untyped, env)
			}
		}
		file := filepath.ToSlash(filepath.Join(kclDir, env, "main.k"))
		line := fixturesLine(mainK)
		for _, f := range judgeFixturesEnv(env, doc.Output, typed, typedKnown) {
			f.File, f.Line = file, line
			all = append(all, f)
		}
	}
	applied := suppress.ApplyFiles(projectDir, all, os.ReadFile)
	res.findings = append(append([]finding.Finding{}, applied.Kept...), applied.Violations...)
	return res
}

// collectFixturesOriginsJSON is the JSON arm. An error finding gates, through
// the warn-first rollout.
func collectFixturesOriginsJSON(rc *lintRunCtx) ([]lintJSONFinding, bool, error) {
	res := fixturesFindings(rc.ctx, rc.cwd, rc.cfg)
	out := findingsToJSON(res.findings)
	note := fmt.Sprintf("judged %d fixture frontend(s) across every env", res.frontends)
	if len(res.unrendered) > 0 {
		note += fmt.Sprintf("; not judged, did not render: %s (`forge env render <env>` shows why)", strings.Join(res.unrendered, ", "))
	}
	if len(res.untyped) > 0 {
		note += fmt.Sprintf("; config.k values not judged, they did not render: %s", strings.Join(res.untyped, ", "))
	}
	out = append(out, ranNote(note))
	return out, anyErrorFinding(out), nil
}
