package cli

// `forge obs skew [env]` — version skew: which releases the callers of an
// env's services (browser tabs, mostly) still run, what share of the traffic
// is on the live release, on older ones, and turned away by a service's
// min-client floor, and the release each service answered with. The figures
// are the control plane's ObservabilityService GetReleaseSkew
// (internal/obsbackend/skew.go), read from the release handshake forge's
// serverkit records on every server span (services/release-handshake). A
// control plane that does not serve it says so, exit 2.

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
)

const schemaObsSkew = "forge.obs.skew/v1"

const (
	// defaultSkewClients / maxSkewClients bound the releases listed; the
	// control plane lists at most 100.
	defaultSkewClients = 50
	maxSkewClients     = 100
)

// The states of a skew document: whether the window says anything about the
// callers' releases.
const (
	// skewMeasured: some caller named its release.
	skewMeasured = "measured"
	// skewUnattributed: requests were classified, but no caller named a
	// release (frontends on a runtime without the handshake, or not
	// browsers at all).
	skewUnattributed = "unattributed"
	// skewNoRequests: no request in the window was classified: no service
	// runs the handshake (serverkit's Release slot), or nothing called them.
	skewNoRequests = "no_requests"
)

// obsSkewSchema is the document `forge obs skew --json` writes, a public
// surface: fields are added, never renamed or removed, within v1.
var obsSkewSchema = obsout.Schema{
	Name: schemaObsSkew,
	Fields: []string{
		"scope", "scope.env", "scope.backend", "scope.env_id", "scope.from", "scope.to", "scope.services",
		"state", "live_release", "live_since", "requests", "unattributed_requests", "mismatch_rate", "outdated_requests",
		"shares", "shares.live", "shares.older", "shares.unplaced", "shares.outdated",
		"clients", "clients.release", "clients.live", "clients.releases_behind", "clients.sessions", "clients.requests",
		"clients.share", "clients.skewed_requests", "clients.outdated_requests", "clients.mismatch_rate",
		"clients.first_seen", "clients.last_seen",
		"backends", "backends.service", "backends.release", "backends.requests", "backends.current", "backends.last_seen",
		"truncated", "omitted", "suggested",
	},
}

// obsSkewShares splits the requests whose caller named a release (0..1 each).
// live + older + unplaced is 1 when no release was left out (truncated).
type obsSkewShares struct {
	// Live is the share on the env's live release; absent when the ledger
	// records no promotion, so no release is known to be live.
	Live *float64 `json:"live,omitempty"`
	// Older is the share on releases the env was since promoted past
	// (releases_behind 1 or more).
	Older float64 `json:"older"`
	// Unplaced is the share on releases that are not live and that the
	// ledger does not place: never promoted to this env, or beyond the
	// promotions read. Every release is unplaced when no live release is
	// known.
	Unplaced float64 `json:"unplaced"`
	// Outdated is the share refused client_outdated by a service's floor
	// (skew.min_client_release). Those requests are also counted on the
	// release that sent them.
	Outdated float64 `json:"outdated"`
}

// obsSkewDoc is forge.obs.skew/v1.
type obsSkewDoc struct {
	obsout.Head
	Scope obsout.Scope `json:"scope"`
	// State is measured, unattributed or no_requests.
	State string `json:"state"`
	obsbackend.ReleaseSkew
	OutdatedRequests float64       `json:"outdated_requests"`
	Shares           obsSkewShares `json:"shares"`
	// Omitted is how many releases --limit left out of clients.
	Omitted   int      `json:"omitted,omitempty"`
	Suggested []string `json:"suggested,omitempty"`
}

type obsSkewOpts struct {
	out      obsout.Flags
	backend  string
	since    time.Duration
	from, to string
	services []string
}

func newObsSkewCmd() *cobra.Command {
	var o obsSkewOpts
	cmd := &cobra.Command{
		Use:   "skew [env]",
		Short: "Version skew: which releases browsers still run, and how much traffic is on the live one",
		Long: `Read which releases the callers of [env]'s services run over --since
(default 1h, at most 7d): one row per release, with its sessions, requests,
share of the traffic and how many releases behind the live one it is; the
share on the live release, on older releases, and turned away by a service's
min-client floor (client_outdated); and the release each service answered
with. [env] defaults to dev, but the figures are the control plane's, so name
a deployed env (prod).

  ` + Name() + ` obs skew prod
  ` + Name() + ` obs skew prod --since 24h --service api
  ` + Name() + ` obs skew prod --json --fields shares,live_release

The figures come from the release handshake (` + Name() + ` skill load
services/release-handshake): a forge service records, on every server span,
the release its caller loaded (x-forge-release, which the browser runtime
sends), its own release, and whether they match (same, skewed, outdated or
unknown). The control plane reads those spans, weighted for tail sampling, so
request counts are estimates; sessions are the browser session ids on them (0
with browser telemetry off). The live release and each release's distance
behind it come from the env's promotion ledger.

A caller that names no release (an older runtime, curl, another service) is
counted in unattributed_requests and in no share. state says whether the
window measured anything: measured, unattributed (no caller named a release:
the frontends send no handshake) or no_requests (no service records it).

Skew right after a deploy is expected: every open tab is on the old release
until it reloads. The default alert ReleaseSkewSustained (id release-skew in
deploy/observability/alert-defaults_gen.json, tuned or turned off in
forge.Alerts.defaults) fires only when a service's mismatched share stays at 5%
or more from 30 minutes after a promotion.

The control plane serves this from control-plane's GetReleaseSkew; one that
does not says so (exit 2). A local env has no figures here: its spans are on
this machine (` + Name() + ` obs traces dev --filter span.attr.forge.release.skew=skewed).

` + obsSkewSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsSkew(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), o)
		},
	}
	f := cmd.Flags()
	o.out.Register(f, defaultSkewClients)
	f.StringVar(&o.backend, "backend", "", "local | cloud (default: from the env's declaration)")
	obsDurationVar(f, &o.since, "since", time.Hour, "how far back to read (ignored with --from); at most 7d")
	f.StringVar(&o.from, "from", "", "range start, RFC 3339")
	f.StringVar(&o.to, "to", "", "range end, RFC 3339 (default now)")
	f.StringArrayVar(&o.services, "service", nil, "only requests to this service.name (repeatable)")
	return cmd
}

func runObsSkew(ctx context.Context, d obsDeps, env string, o obsSkewOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	fields, err := o.out.Parsed(obsSkewSchema)
	if err != nil {
		return obsFail(d, o.out.JSON, schemaObsSkew, err)
	}
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsSkew, err) }
	if o.out.Limit < 1 || o.out.Limit > maxSkewClients {
		return fail(obsbackend.Wrong("--limit must be 1-%d releases", maxSkewClients))
	}
	rng, err := resolveRange(d.Now(), o.since, o.from, o.to)
	if err != nil {
		return fail(err)
	}
	if rng.To.Sub(rng.From) > obsbackend.MaxReleaseSkewRange {
		return fail(obsbackend.Wrong("the range is longer than the 7 days the control plane reads release skew over"))
	}
	cb, err := openSkewCloud(ctx, d, env, o.backend)
	if err != nil {
		return fail(err)
	}
	res, err := cb.ReleaseSkew(ctx, obsbackend.ReleaseSkewRequest{Range: rng, Services: o.services})
	if err != nil {
		return fail(err)
	}
	doc := skewDoc(obsout.Scope{Env: env, Backend: cb.Info().Backend, EnvID: cb.Info().EnvID, From: res.From, To: res.To, Services: o.services}, res, o.out.Limit)
	doc.Suggested = skewSuggestions(env, doc)
	doc.Stamp(schemaObsSkew, nil)
	if done, err := o.out.Emit(d.Stdout, obsSkewSchema, doc, fields); done || err != nil {
		return err
	}
	renderSkew(d.Stdout, doc)
	return nil
}

// openSkewCloud resolves env's control plane: release skew is read from the
// env's server spans there, so a local env or one read from its own
// Prometheus has no figures here. A hosted-dev env reads its whole env.
func openSkewCloud(ctx context.Context, d obsDeps, env, backend string) (obsbackend.Cloud, error) {
	common := &obsCommon{backend: backend}
	b, _, err := common.open(ctx, d, env, "skew")
	if err != nil {
		return obsbackend.Cloud{}, err
	}
	switch cb := b.(type) {
	case obsbackend.Cloud:
		return cb, nil
	case hostedDevBackend:
		return cb.Cloud, nil
	}
	return obsbackend.Cloud{}, obsbackend.Undetermined("env %s is read from the %s backend, and release skew is computed by the control plane from the env's server spans", env, b.Info().Backend).
		With(obsbackend.Cmd("forge", "obs", "traces", env, "--filter", "span.attr.forge.release.skew=skewed"), obsbackend.Cmd("forge", "obs", "skew", "prod"))
}

// skewDoc builds the document from res, keeping the first limit releases
// (the most recently seen).
func skewDoc(scope obsout.Scope, res obsbackend.ReleaseSkew, limit int) obsSkewDoc {
	doc := obsSkewDoc{Scope: scope, ReleaseSkew: res}
	attributed := res.Requests - res.UnattributedRequests
	switch {
	case len(res.Clients) > 0:
		doc.State = skewMeasured
	case res.Requests > 0:
		doc.State = skewUnattributed
	default:
		doc.State = skewNoRequests
	}
	var live float64
	for _, c := range res.Clients {
		doc.OutdatedRequests += c.OutdatedRequests
		switch {
		case c.Live:
			live += c.Share
		case c.ReleasesBehind != nil && *c.ReleasesBehind > 0:
			doc.Shares.Older += c.Share
		default:
			doc.Shares.Unplaced += c.Share
		}
	}
	if res.LiveRelease != "" {
		doc.Shares.Live = &live
	}
	if attributed > 0 {
		doc.Shares.Outdated = doc.OutdatedRequests / attributed
	}
	if len(doc.Clients) > limit {
		doc.Omitted = len(doc.Clients) - limit
		doc.Clients = doc.Clients[:limit]
	}
	return doc
}

// skewSuggestions are the reads that show the mismatched requests themselves.
func skewSuggestions(env string, doc obsSkewDoc) []string {
	var cmds []string
	if doc.OutdatedRequests > 0 {
		cmds = append(cmds, obsout.Command("forge", "obs", "traces", env, "--filter", "span.attr.forge.release.skew=outdated"))
	}
	if doc.Shares.Older > 0 || doc.Shares.Unplaced > 0 {
		cmds = append(cmds, obsout.Command("forge", "obs", "traces", env, "--filter", "span.attr.forge.release.skew=skewed"))
	}
	if doc.State != skewMeasured {
		cmds = append(cmds, obsout.Command("forge", "skill", "load", "frontend-runtime/skew"))
	}
	return obsout.Suggest(cmds...)
}

func renderSkew(w io.Writer, doc obsSkewDoc) {
	fmt.Fprintf(w, "%s: release skew from %s to %s\n", doc.Scope.Env, doc.Scope.From.Format(time.RFC3339), doc.Scope.To.Format(time.RFC3339))
	if doc.LiveRelease != "" {
		since := ""
		if doc.LiveSince != nil {
			since = " (promoted " + doc.LiveSince.Format(time.RFC3339) + ")"
		}
		fmt.Fprintf(w, "live release: %s%s\n", doc.LiveRelease, since)
	} else {
		fmt.Fprintln(w, "live release: unknown (the env's ledger records no promotion)")
	}
	fmt.Fprintln(w)
	switch doc.State {
	case skewNoRequests:
		fmt.Fprintln(w, "No request in the window was classified: no service of this env records the release\nhandshake (a forge server on a release that predates it, or one built without\nserverkit's Release slot), or nothing called them.")
		return
	case skewUnattributed:
		fmt.Fprintf(w, "%s requests, and no caller named its release: the frontends send no x-forge-release\n(a web runtime without the handshake, or skew.handshake = False), or the\ncallers are not browsers.\n", skewCount(doc.Requests))
		return
	}

	rows := make([][]string, 0, len(doc.Clients))
	for _, c := range doc.Clients {
		behind := "-"
		switch {
		case c.Live:
			behind = "live"
		case c.ReleasesBehind != nil:
			behind = strconv.Itoa(*c.ReleasesBehind)
		}
		rows = append(rows, []string{c.Release, behind, strconv.FormatInt(c.Sessions, 10), skewCount(c.Requests),
			skewPercent(c.Share), skewPercent(c.MismatchRate), skewCount(c.OutdatedRequests), c.LastSeen.Format(time.RFC3339)})
	}
	obsout.Table(w, []string{"RELEASE", "BEHIND", "SESSIONS", "REQUESTS", "SHARE", "MISMATCHED", "OUTDATED", "LAST SEEN"}, rows, 48)
	if doc.Omitted > 0 {
		fmt.Fprintf(w, "(%d less recently seen releases not shown; raise --limit)\n", doc.Omitted)
	}

	fmt.Fprintln(w)
	var parts []string
	if doc.Shares.Live != nil {
		parts = append(parts, "on the live release "+skewPercent(*doc.Shares.Live))
	}
	parts = append(parts, "on older releases "+skewPercent(doc.Shares.Older))
	if doc.Shares.Unplaced > 0 || doc.Shares.Live == nil {
		parts = append(parts, "on releases the ledger does not place "+skewPercent(doc.Shares.Unplaced))
	}
	fmt.Fprintf(w, "Requests that named a release: %s.\n", strings.Join(parts, ", "))
	fmt.Fprintf(w, "Turned away by a service's floor (client_outdated): %s requests (%s).\n", skewCount(doc.OutdatedRequests), skewPercent(doc.Shares.Outdated))
	if doc.UnattributedRequests > 0 {
		fmt.Fprintf(w, "%s requests named no release (an older runtime, curl, another service) and are in no share.\n", skewCount(doc.UnattributedRequests))
	}
	if doc.Truncated {
		fmt.Fprintln(w, "The control plane saw more releases than it lists: the shares count only those listed.")
	}

	if len(doc.Backends) > 0 {
		fmt.Fprintln(w)
		rows := make([][]string, 0, len(doc.Backends))
		for _, b := range doc.Backends {
			rel := b.Release
			if b.Current {
				rel += " (in force)"
			}
			rows = append(rows, []string{b.Service, rel, skewCount(b.Requests), b.LastSeen.Format(time.RFC3339)})
		}
		obsout.Table(w, []string{"SERVICE", "ANSWERED WITH", "REQUESTS", "LAST SEEN"}, rows, 60)
	}
	fmt.Fprintln(w, "\nRequests are estimates from tail-sampled server spans; sessions are browser session ids.")
}

// skewCount is an estimated request count, whole.
func skewCount(v float64) string { return strconv.FormatFloat(v, 'f', 0, 64) }

func skewPercent(r float64) string { return strconv.FormatFloat(r*100, 'f', 1, 64) + "%" }
