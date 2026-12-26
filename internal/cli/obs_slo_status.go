package cli

// The control plane's recorded SLO status as a source for `forge obs slo
// list|show|check`. A control plane that advertises
// release.CapabilityServesSloStatus records every SLO's budget itself (its
// SloService) from a rollup of the env's rpc.server.* metrics, the figures
// its promote-time error-budget control judges. Reading it costs no query of
// the env's telemetry, where counting a 28-day window from the raw metrics
// takes seconds.
//
// It is read only when it answers the question asked exactly: every SLO the
// read selects is recorded, judged, fresh (release.SloStatusStaleAfter
// against the server's clock), and defined as this checkout declares it (the
// recorder counts the running release's definition). Every window needed
// by the checkout's alerts must have counts; the running release's alert
// verdicts are never reused. Anything less falls back to counting the
// metrics for the whole read, so one document never
// mixes sources, and source_detail says why.

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/pkg/obsquery"
	"github.com/reliant-labs/forge/pkg/release"
)

// sloStatusRead is the SLOs judged from the control plane's status.
type sloStatusRead struct {
	docs     map[string]sloDoc
	releases map[string][]sloRelease
}

// readSloStatus reads slos from the control plane's recorded status, or
// returns nil and why not. The reason is "" where no control plane could
// have served it (a local env, --explain).
func readSloStatus(ctx context.Context, b obsbackend.Backend, o *obsSloOpts, slos []SloEntity, show string, now time.Time) (*sloStatusRead, string) {
	var c obsbackend.Cloud
	switch cb := b.(type) {
	case obsbackend.Cloud:
		c = cb
	case hostedDevBackend:
		c = cb.Cloud
	default:
		return nil, ""
	}
	switch {
	case o.wantExplain():
		return nil, ""
	case o.to != "":
		return nil, "--to judges a past moment, and the control plane records the budget as of now"
	case c.Instances.Narrows():
		return nil, "the read is narrowed to dev instances, and the control plane records the whole env"
	}
	caps, err := deploytarget.HostedBundleReader(ctx, c.Caller)
	if err != nil {
		return nil, "could not ask the control plane whether it serves SLO status: " + err.Error()
	}
	if !caps.Supports(release.CapabilityServesSloStatus) {
		return nil, "the control plane does not advertise " + release.CapabilityServesSloStatus
	}
	var statuses []obsbackend.SloStatus
	var releases []obsbackend.SloStatusRelease
	var serverNow *time.Time
	if show != "" {
		got, err := c.GetSloStatus(ctx, show)
		if err != nil {
			return nil, "reading " + show + "'s status from the control plane: " + err.Error()
		}
		statuses, releases, serverNow = []obsbackend.SloStatus{got.Slo}, got.Releases, got.Now
	} else {
		got, err := c.ListSloStatuses(ctx, o.workload)
		if err != nil {
			return nil, "reading the SLO status from the control plane: " + err.Error()
		}
		statuses, serverNow = got.Slos, got.Now
	}
	if serverNow != nil {
		now = *serverNow
	}
	out := &sloStatusRead{docs: map[string]sloDoc{}, releases: map[string][]sloRelease{}}
	for _, s := range slos {
		i := slices.IndexFunc(statuses, func(st obsbackend.SloStatus) bool { return st.Key == s.Key() })
		if i < 0 {
			return nil, s.Key() + " is not among the SLOs the control plane records (those of the release the env runs)"
		}
		if why := sloStatusUnusable(s, statuses[i], now); why != "" {
			return nil, s.Key() + ": " + why
		}
		out.docs[s.Key()] = sloDocOfStatus(s, statuses[i])
	}
	if show != "" {
		out.releases[show] = sloReleasesOfStatus(releases)
	}
	return out, ""
}

// sloStatusUnusable says why st cannot stand for s's budget now, "" when it
// can.
func sloStatusUnusable(s SloEntity, st obsbackend.SloStatus, now time.Time) string {
	switch {
	case st.ComputedAt == nil || sloStateOf(st.State) == "":
		return "the control plane has not judged it yet"
	case st.Error != "":
		return "the control plane's last pass could not judge it (" + st.Error + ")"
	case now.Sub(*st.ComputedAt) > release.SloStatusStaleAfter:
		return fmt.Sprintf("the control plane's status is stale: computed %s ago, at %s (stale after %s)",
			now.Sub(*st.ComputedAt).Round(time.Second), st.ComputedAt.UTC().Format(time.RFC3339), release.SloStatusStaleAfter)
	}
	if diff := sloDefinitionDiff(s.ShapeSlo, st); len(diff) > 0 {
		return "the release the env runs defines it differently from this checkout (" + strings.Join(diff, ", ") + ")"
	}
	// Severity results describe the running release's alerts, not this
	// checkout's. Require counts for every window so we can judge the
	// checkout's alerts ourselves, including distinct same-severity windows.
	for _, w := range sloWindowsOf([]SloEntity{s}) {
		if !slices.ContainsFunc(st.Counts, func(c obsbackend.SloStatusCounts) bool { return c.Window() == w }) {
			return "the control plane's status does not count the " + w.String() + " window required by this checkout"
		}
	}
	return ""
}

// sloDefinitionDiff names the fields of what s counts and how it is judged
// that st's definition does not share.
func sloDefinitionDiff(s release.ShapeSlo, st obsbackend.SloStatus) []string {
	var out []string
	for _, f := range []struct {
		name string
		same bool
	}{
		{"service", s.Service == st.Service},
		{"kind", s.Kind == st.Kind},
		{"target", s.Target == st.Target},
		{"window_days", s.WindowDays == st.WindowDays},
		{"latency_threshold", s.LatencyThreshold == st.LatencyThreshold},
		{"procedures", slices.Equal(s.Procedures, st.Procedures)},
		{"exclude_procedures", slices.Equal(s.ExcludeProcedures, st.ExcludeProcedures)},
		{"min_requests", s.MinRequests == st.MinRequests},
	} {
		if !f.same {
			out = append(out, f.name)
		}
	}
	return out
}

// sloStateOf is a recorded state in forge's words, "" when it is unjudged or
// unknown.
func sloStateOf(state string) string {
	switch state {
	case obsbackend.SloStateOK:
		return sloStateOK
	case obsbackend.SloStateBurning:
		return sloStateBurning
	case obsbackend.SloStateExhausted:
		return sloStateExhausted
	case obsbackend.SloStateThin:
		return sloStateThin
	}
	return ""
}

// sloDocOfStatus judges the checkout's alert windows from recorded counts,
// never from the running release's state or aggregated burning severities.
// sloStatusUnusable ensures every required window is present first.
func sloDocOfStatus(s SloEntity, st obsbackend.SloStatus) sloDoc {
	counts := make([]obsquery.SloCount, 0, len(st.Counts))
	for _, c := range st.Counts {
		counts = append(counts, obsquery.SloCount{Window: c.Window(), Total: c.Total, Bad: c.Bad})
	}
	d := sloDocOf(s, counts)
	at := st.ComputedAt.UTC()
	d.ComputedAt = &at
	return d
}

// sloReleasesOfStatus is the control plane's split of a window by release,
// in its order (the most bad first).
func sloReleasesOfStatus(in []obsbackend.SloStatusRelease) []sloRelease {
	out := make([]sloRelease, 0, len(in))
	for _, r := range in {
		v := r.Version
		if v == "" {
			v = "(unversioned)"
		}
		out = append(out, sloRelease{Version: v, Requests: r.Requests, Bad: r.Bad, BadShare: r.BadShare})
	}
	return out
}

// writeSloSource says, under a table, where its figures came from: the
// control plane's status (with the oldest computation among them), or the
// metrics when the control plane's could not be read. A read that never
// could have used the control plane says nothing.
func writeSloSource(w io.Writer, source, detail string, docs []sloDoc) {
	switch {
	case source == sloSourceControlPlane:
		var oldest *time.Time
		for _, d := range docs {
			if d.ComputedAt != nil && (oldest == nil || d.ComputedAt.Before(*oldest)) {
				oldest = d.ComputedAt
			}
		}
		if oldest == nil {
			fmt.Fprintln(w, "\nsource: the control plane's recorded SLO status")
			return
		}
		fmt.Fprintf(w, "\nsource: the control plane's recorded SLO status, computed %s\n", oldest.Format(time.RFC3339))
	case detail != "":
		fmt.Fprintf(w, "\nsource: the env's rpc.server.* metrics (%s)\n", detail)
	}
}
