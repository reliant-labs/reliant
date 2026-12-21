package cli

// `forge obs slo suggest`: objectives proposed from what each rpc achieved.
//
// The rule, for both kinds: propose the strictest target the observed range
// would have met while spending at most HALF its error budget, and only one
// whose budget holds at least sloSuggestMinBudget requests (below that, one
// bad request spends a tenth of it, and the objective pages on noise).
// Availability climbs the ladder of nines; latency fixes the target at 95%
// and proposes the smallest rpc.server.duration bucket bound that 97.5% of
// requests finished within (exact, because a bound). It prints KCL and writes
// nothing: an objective is a product decision, and the evidence is shown
// beside each proposal.

import (
	"context"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/obsout"
	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/release"
)

// sloSuggestTargets are the availability targets suggest climbs, loosest
// first.
var sloSuggestTargets = []float64{0.9, 0.95, 0.99, 0.995, 0.999, 0.9995, 0.9999}

// sloSuggestLatencyTarget is the target of every suggested latency SLO.
const sloSuggestLatencyTarget = 0.95

// sloSuggestMinBudget is the fewest requests a suggested objective's budget
// must hold over the observed range.
const sloSuggestMinBudget = 10

type sloSuggestionDoc struct {
	Name      string  `json:"name"`
	Kind      string  `json:"kind"`
	Target    float64 `json:"target"`
	Threshold string  `json:"latency_threshold,omitempty"`
	// Observed is the SLI the rpc achieved over the range at this target's
	// definition; BudgetSpent the fraction of the budget that would have
	// spent.
	Observed    float64 `json:"observed"`
	BudgetSpent float64 `json:"budget_spent"`
}

type sloSuggestRPCDoc struct {
	Service   string  `json:"service"`
	Workload  string  `json:"workload,omitempty"`
	Procedure string  `json:"procedure"`
	Requests  float64 `json:"requests"`
	Bad       float64 `json:"bad"`
	// CoveredBy are the declared SLOs that already select this rpc.
	CoveredBy   []string           `json:"covered_by,omitempty"`
	Suggestions []sloSuggestionDoc `json:"suggestions"`
	// Skipped says why nothing is proposed.
	Skipped string `json:"skipped,omitempty"`
}

type obsSloSuggestDoc struct {
	obsout.Head
	Scope      obsout.Scope           `json:"scope"`
	Rpcs       []sloSuggestRPCDoc     `json:"rpcs"`
	KCL        string                 `json:"kcl"`
	Statements []obsbackend.Statement `json:"statements,omitempty"`
}

var obsSloSuggestSchema = obsout.Schema{Name: schemaObsSloSuggest, Fields: []string{
	"scope", "scope.env", "scope.backend", "scope.from", "scope.to", "scope.services",
	"rpcs", "rpcs.service", "rpcs.workload", "rpcs.procedure", "rpcs.requests", "rpcs.bad", "rpcs.covered_by", "rpcs.skipped",
	"rpcs.suggestions", "rpcs.suggestions.name", "rpcs.suggestions.kind", "rpcs.suggestions.target", "rpcs.suggestions.latency_threshold",
	"rpcs.suggestions.observed", "rpcs.suggestions.budget_spent",
	"kcl", "statements", "statements.purpose", "statements.sql", "statements.params.*",
}}

func newObsSloSuggestCmd() *cobra.Command {
	var o obsSloOpts
	cmd := &cobra.Command{
		Use:   "suggest [env]",
		Short: "Propose SLOs per rpc from what each achieved over the last 28 days, as KCL to paste",
		Long: `Read what every rpc of the env achieved over --since (default 28 days, the
default SLO window) and propose objectives for it, printed as forge.Slo KCL
for the workload's slos. Nothing is written.

The rule: the strictest target the range would have met spending at most half
its error budget, and only when that budget holds at least ` + strconv.Itoa(sloSuggestMinBudget) + ` requests.
Availability climbs 90%, 95%, 99%, 99.5%, 99.9%, 99.95%, 99.99%; a request is
bad when it failed with a server fault (user errors and cancellations never
count). Latency proposes a 95% target at the smallest rpc.server.duration
bucket bound 97.5% of requests finished within. An rpc a declared SLO already
selects is marked covered_by and left out of the KCL; the gRPC health check is
never proposed. [env] defaults to dev.

` + obsSloSuggestSchema.Help(),
		Args: cobra.RangeArgs(0, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runObsSloSuggest(cmd.Context(), defaultObsDeps(cmd), obsEnvArg(args, 0), &o)
		},
	}
	o.register(cmd)
	f := cmd.Flags()
	obsDurationVar(f, &o.since, "since", 28*24*time.Hour, "how far back to read")
	f.StringVar(&o.from, "from", "", "range start, RFC 3339")
	f.StringArrayVar(&o.services, "service", nil, "only this service.name (repeatable)")
	return cmd
}

func runObsSloSuggest(ctx context.Context, d obsDeps, env string, o *obsSloOpts) error {
	fields, err := o.out.Parsed(obsSloSuggestSchema)
	fail := func(err error) error { return obsFail(d, o.out.JSON, schemaObsSloSuggest, err) }
	if err != nil {
		return fail(err)
	}
	decl, err := renderedSloDeclaration(ctx, env)
	if err != nil {
		return fail(err)
	}
	n, err := o.narrow(d.Now())
	if err != nil {
		return fail(err)
	}
	services := sloServiceWorkloads(decl)
	if o.workload != "" {
		if !slices.Contains(decl.Workloads, o.workload) {
			return fail(obsbackend.Wrong("env %s has no workload %q", env, o.workload))
		}
		var svcs []string
		for svc, wl := range services {
			if wl == o.workload {
				svcs = append(svcs, svc)
			}
		}
		if len(svcs) == 0 {
			svcs = []string{o.workload}
		}
		sort.Strings(svcs)
		n.Services = append(n.Services, svcs...)
	}
	b, _, err := o.open(ctx, d, env, "slo")
	if err != nil {
		return fail(err)
	}
	res, err := obsbackend.SloObserved(ctx, b, n)
	if err != nil {
		return fail(err)
	}
	doc := obsSloSuggestDoc{Scope: obsScope(b.Info(), n), Rpcs: []sloSuggestRPCDoc{}}
	if n.Explain {
		doc.Statements = res.Statements
	} else {
		doc.Rpcs = sloSuggestions(res, decl.Slos, services, n.Range.To.Sub(n.Range.From))
		doc.KCL = sloSuggestKCL(doc.Rpcs, n.Range.To.Sub(n.Range.From))
	}
	doc.Stamp(schemaObsSloSuggest, nil)
	if done, err := o.out.Emit(d.Stdout, obsSloSuggestSchema, doc, fields); done || err != nil {
		return err
	}
	if n.Explain {
		explainText(d.Stdout, res.Statements)
		return nil
	}
	writeSloSuggest(d.Stdout, env, doc)
	return nil
}

// sloServiceWorkloads maps the service.names the env's SLOs count to their
// workloads, and each workload's name to itself (a workload whose telemetry
// sets no service_name reports under its own name).
func sloServiceWorkloads(decl sloDeclaration) map[string]string {
	out := map[string]string{}
	for _, w := range decl.Workloads {
		out[w] = w
	}
	for _, s := range decl.Slos {
		out[s.Service] = s.Workload
	}
	return out
}

// sloSuggestions proposes objectives per rpc, the busiest first.
func sloSuggestions(res obsbackend.SloObservedResult, declared []SloEntity, services map[string]string, span time.Duration) []sloSuggestRPCDoc {
	type rpcKey struct{ service, procedure string }
	rpcs := map[rpcKey]*sloSuggestRPCDoc{}
	var order []rpcKey
	get := func(svc, proc string) *sloSuggestRPCDoc {
		k := rpcKey{svc, proc}
		if r, ok := rpcs[k]; ok {
			return r
		}
		r := &sloSuggestRPCDoc{Service: svc, Workload: services[svc], Procedure: proc, Suggestions: []sloSuggestionDoc{}}
		rpcs[k], order = r, append(order, k)
		return r
	}
	for _, a := range res.Availability {
		r := get(a.Service, a.Procedure)
		r.Requests, r.Bad = a.Total, a.Bad
		if s, ok := suggestAvailability(a.Total, a.Bad); ok {
			s.Name = sloSuggestName(a.Procedure, "availability")
			r.Suggestions = append(r.Suggestions, s)
		}
	}
	byRPC := map[rpcKey][]struct{ bound, total, good float64 }{}
	for _, l := range res.Latency {
		k := rpcKey{l.Service, l.Procedure}
		get(l.Service, l.Procedure)
		byRPC[k] = append(byRPC[k], struct{ bound, total, good float64 }{l.Bound, l.Total, l.Good})
	}
	for k, buckets := range byRPC {
		sort.Slice(buckets, func(i, j int) bool { return buckets[i].bound < buckets[j].bound })
		for _, b := range buckets {
			budget := 1 - sloSuggestLatencyTarget
			if b.total <= 0 || budget*b.total < sloSuggestMinBudget || !slices.Contains(release.SloLatencyBounds, b.bound) {
				continue
			}
			slow := (b.total - b.good) / b.total
			if slow <= budget/2 {
				rpcs[k].Suggestions = append(rpcs[k].Suggestions, sloSuggestionDoc{
					Name: sloSuggestName(k.procedure, "latency"), Kind: release.SloKindLatency, Target: sloSuggestLatencyTarget,
					Threshold: (time.Duration(b.bound * float64(time.Second))).String(), Observed: 1 - slow, BudgetSpent: slow / budget,
				})
				break
			}
		}
	}
	// Allocate in stable RPC order, reserving declarations as well as every
	// proposal in the workload. Truncated methods can collide too.
	used := map[string]map[string]bool{}
	reserve := func(wl string) map[string]bool {
		if used[wl] == nil {
			used[wl] = map[string]bool{}
		}
		return used[wl]
	}
	for _, s := range declared {
		reserve(s.Workload)[s.Name] = true
	}
	keys := slices.Clone(order)
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].service != keys[j].service {
			return keys[i].service < keys[j].service
		}
		return keys[i].procedure < keys[j].procedure
	})
	for _, k := range keys {
		r := rpcs[k]
		wl := r.Workload
		if wl == "" {
			wl = "?" + r.Service
		}
		names := reserve(wl)
		for i := range r.Suggestions {
			base := r.Suggestions[i].Name
			name := base
			for n := 2; names[name]; n++ {
				suffix := "-" + strconv.Itoa(n)
				name = strings.TrimRight(base[:min(len(base), 41-len(suffix))], "-") + suffix
			}
			names[name] = true
			r.Suggestions[i].Name = name
		}
	}
	var out []sloSuggestRPCDoc
	for _, k := range order {
		r := rpcs[k]
		if "/"+strings.TrimPrefix(r.Procedure, "/") == observe.HealthCheckProcedure {
			continue
		}
		for _, s := range declared {
			if sloSelectsRPC(s.ShapeSlo, r.Service, r.Procedure) {
				r.CoveredBy = append(r.CoveredBy, s.Key())
			}
		}
		switch {
		case len(r.Suggestions) > 0:
		case r.Requests == 0:
			r.Skipped = "no rpc.server.calls in the range"
		case r.Bad/r.Requests > (1-sloSuggestTargets[0])/2:
			r.Skipped = fmt.Sprintf("%s of requests failed: below every target suggest proposes", sloPct(r.Bad/r.Requests))
		default:
			r.Skipped = fmt.Sprintf("%.0f requests over %s: too few for a budget of %d", r.Requests, sloSpan(span), sloSuggestMinBudget)
		}
		out = append(out, *r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Requests > out[j].Requests })
	return out
}

// suggestAvailability is the strictest availability target the observed
// counts meet with half the budget to spare.
func suggestAvailability(total, bad float64) (sloSuggestionDoc, bool) {
	var best sloSuggestionDoc
	found := false
	for _, t := range sloSuggestTargets {
		budget := 1 - t
		if total <= 0 || budget*total < sloSuggestMinBudget || bad/total > budget/2 {
			continue
		}
		best = sloSuggestionDoc{Kind: release.SloKindAvailability, Target: t, Observed: 1 - bad/total, BudgetSpent: (bad / total) / budget}
		found = true
	}
	return best, found
}

// sloSelectsRPC reports whether s counts the rpc procedure of service.
func sloSelectsRPC(s release.ShapeSlo, service, procedure string) bool {
	if s.Service != service {
		return false
	}
	match := func(ps []string) bool {
		return slices.ContainsFunc(ps, func(p string) bool {
			prefix, glob := strings.CutSuffix(p, "*")
			return p == procedure || (glob && strings.HasPrefix(procedure, prefix))
		})
	}
	return (len(s.Procedures) == 0 || match(s.Procedures)) && !match(s.ExcludeProcedures)
}

var sloNameSplit = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// sloSuggestName is an SLO name for an rpc: its method in kebab case and the
// kind ("place-order-availability"), cut to the 41 characters a name allows.
func sloSuggestName(procedure, kind string) string {
	method := procedure[strings.LastIndex(procedure, "/")+1:]
	base := strings.ToLower(sloNameSplit.ReplaceAllString(method, "$1-$2"))
	base = strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(base, "-"), "-")
	if base == "" || base[0] < 'a' || base[0] > 'z' {
		base = "rpc-" + base
	}
	name := base + "-" + kind
	if len(name) > 41 {
		name = strings.TrimRight(name[:41-len(kind)-1], "-") + "-" + kind
	}
	return name
}

func sloSpan(d time.Duration) string {
	if d >= 48*time.Hour && d%(24*time.Hour) == 0 {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	return d.String()
}

// sloSuggestKCL renders the proposals not yet covered as forge.Slo entries,
// one block per workload.
func sloSuggestKCL(rpcs []sloSuggestRPCDoc, span time.Duration) string {
	byWorkload := map[string][]string{}
	var workloads []string
	for _, r := range rpcs {
		if len(r.CoveredBy) > 0 {
			continue
		}
		wl := r.Workload
		if wl == "" {
			wl = "?" + r.Service
		}
		for _, s := range r.Suggestions {
			if _, ok := byWorkload[wl]; !ok {
				workloads = append(workloads, wl)
			}
			kind := "availability = forge.SloAvailability {}"
			if s.Kind == release.SloKindLatency {
				kind = fmt.Sprintf("latency = forge.SloLatency {threshold = %q}", s.Threshold)
			}
			byWorkload[wl] = append(byWorkload[wl], fmt.Sprintf(`    forge.Slo {
        name = %q
        selector = forge.SloSelector {procedures = [%q]}
        %s
        target = %s  # observed %s over %s (%.0f requests); %s of this budget spent
    }`, s.Name, r.Procedure, kind, strconv.FormatFloat(s.Target, 'f', -1, 64), sloPct(s.Observed), sloSpan(span), r.Requests, sloPct(s.BudgetSpent)))
		}
	}
	sort.Strings(workloads)
	var b strings.Builder
	for i, wl := range workloads {
		if i > 0 {
			b.WriteString("\n")
		}
		if svc, unknown := strings.CutPrefix(wl, "?"); unknown {
			fmt.Fprintf(&b, "# the workload serving service.name %q\n", svc)
		} else {
			fmt.Fprintf(&b, "# workload %s: add to its slos\n", wl)
		}
		b.WriteString("slos = [\n" + strings.Join(byWorkload[wl], "\n") + "\n]\n")
	}
	return b.String()
}

func writeSloSuggest(w io.Writer, env string, doc obsSloSuggestDoc) {
	if len(doc.Rpcs) == 0 {
		fmt.Fprintf(w, "No rpc.server.* metrics for env %s in the range: nothing to propose from.\n", env)
		return
	}
	rows := make([][]string, len(doc.Rpcs))
	for i, r := range doc.Rpcs {
		var props []string
		for _, s := range r.Suggestions {
			p := s.Kind + " " + sloPct(s.Target)
			if s.Threshold != "" {
				p += " ≤" + s.Threshold
			}
			props = append(props, p)
		}
		note := strings.Join(props, ", ")
		switch {
		case len(r.CoveredBy) > 0:
			note = "covered by " + strings.Join(r.CoveredBy, ", ")
		case note == "":
			note = r.Skipped
		}
		avail := "-"
		if r.Requests > 0 {
			avail = sloPct(1 - r.Bad/r.Requests)
		}
		rows[i] = []string{r.Service, r.Procedure, strconv.FormatFloat(math.Round(r.Requests), 'f', 0, 64), avail, note}
	}
	obsout.Table(w, []string{"SERVICE", "RPC", "REQUESTS", "AVAILABILITY", "PROPOSED"}, rows, 70)
	if doc.KCL != "" {
		fmt.Fprintf(w, "\nPaste into the workload's declaration (deploy/kcl), then forge env shape %s:\n\n%s", env, doc.KCL)
	}
}
