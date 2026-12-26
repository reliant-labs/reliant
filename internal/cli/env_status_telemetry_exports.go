package cli

// The telemetry-exports line of `forge env status <env>`'s RECORDS half: how
// each hosted telemetry export of the env is doing, as the control plane's
// export tier reports it (DeployService/GetTelemetryExportStatus, gated on
// reports-telemetry-export-status).
//
// LIKE EVERY RECORD, IT NEVER CHANGES THE VERDICT (see env_status_records.go).
// A failed read becomes a detail line; "this control plane cannot say" and
// "it says nothing is declared" are different answers and render differently:
//
//   - the control plane reports status: one line per export;
//   - it does not, but the env declares exports: one line saying health is
//     not reported (and, when it does not forward either, that the exports
//     are NOT being forwarded);
//   - the env declares none and the control plane lists none: nothing;
//   - the read failed: `could not read telemetry export status: <err>`.

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// envStatusTelemetryExports is the `telemetry_exports` object of the records.
// Nil (omitted) when there is nothing to say: an env that is not hosted, or
// one that declares no export.
type envStatusTelemetryExports struct {
	// Supported is whether the control plane advertises
	// reports-telemetry-export-status, so Exports is its report rather than
	// an absence of one.
	Supported bool `json:"supported"`
	// Forwarding is whether the control plane's export path is live now:
	// the response's own answer when Supported, false when it does not
	// advertise forwards-telemetry-exports, and null when forge cannot say.
	Forwarding *bool `json:"forwarding"`
	// WindowStart is where the counts begin; they cover [window_start, now].
	WindowStart string `json:"window_start,omitempty"`
	// Detail says why there is no per-export report, or a read failure.
	Detail  string                     `json:"detail,omitempty"`
	Exports []envStatusTelemetryExport `json:"exports,omitempty"`

	// env names the env in the fix command of the text form.
	env string
}

type envStatusTelemetryExport struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Signals    []string `json:"signals"`
	Credential string   `json:"credential,omitempty"`
	// CredentialState is readable, missing, deleted or unknown; "" when the
	// export declares no credential.
	CredentialState  string `json:"credential_state"`
	CredentialDetail string `json:"credential_detail,omitempty"`
	SentItems        int64  `json:"sent_items"`
	SentBytes        int64  `json:"sent_bytes"`
	// Dropped is items not delivered, by reason. delta_baseline is held back
	// rather than lost.
	Dropped          []envStatusTelemetryDrop `json:"dropped,omitempty"`
	LastSuccessAt    string                   `json:"last_success_at,omitempty"`
	LastFailureAt    string                   `json:"last_failure_at,omitempty"`
	LastFailureClass string                   `json:"last_failure_class,omitempty"`
	LastReportedAt   string                   `json:"last_reported_at,omitempty"`
	// State is the control plane's own verdict, passed through verbatim.
	State string `json:"state,omitempty"`
}

type envStatusTelemetryDrop struct {
	Reason string `json:"reason"`
	Items  int64  `json:"items"`
}

// telemetryDeltaBaseline is the one drop reason that is held back, not lost.
const telemetryDeltaBaseline = "delta_baseline"

// telemetryExportsOf is the read. declared are the exports the env's shape
// declares (the rendered shape), used only to decide what to say when the
// control plane cannot report status. Nil when there is nothing to show.
func telemetryExportsOf(ctx context.Context, client cloudCaller, env, envID string, declared []release.ShapeTelemetryExport) *envStatusTelemetryExports {
	reader, err := deploytarget.HostedBundleReader(ctx, client)
	if err != nil {
		return &envStatusTelemetryExports{env: env, Detail: "could not read telemetry export status: " + err.Error()}
	}
	if !reader.Supports(release.CapabilityReportsTelemetryExportStatus) {
		if len(declared) == 0 {
			return nil
		}
		out := &envStatusTelemetryExports{
			env:    env,
			Detail: "per-export health is not reported by this control plane (it does not advertise " + release.CapabilityReportsTelemetryExportStatus + ")",
		}
		if !reader.Supports(release.CapabilityForwardsTelemetryExports) {
			off := false
			out.Forwarding = &off
			out.Detail += "; the exports are NOT being forwarded (it does not advertise " + release.CapabilityForwardsTelemetryExports + " now)"
		}
		return out
	}
	st, err := deploytarget.GetTelemetryExportStatus(ctx, client, envID)
	if err != nil {
		if why := signInToRead(err, "telemetry export status"); why != "" {
			return &envStatusTelemetryExports{env: env, Supported: true, Detail: why}
		}
		return &envStatusTelemetryExports{env: env, Supported: true, Detail: "could not read telemetry export status: " + err.Error()}
	}
	detail := st.Detail
	if len(st.Exports) == 0 && detail == "" {
		if len(declared) == 0 {
			return nil
		}
		detail = fmt.Sprintf("the control plane reports no status for the %d export(s) this env declares", len(declared))
	}
	fwd := st.Forwarding
	out := &envStatusTelemetryExports{env: env, Supported: true, Forwarding: &fwd, WindowStart: st.WindowStart, Detail: detail}
	for _, x := range st.Exports {
		e := envStatusTelemetryExport{
			Name: x.Name, Kind: x.Kind, Signals: x.Signals, Credential: x.Credential,
			CredentialState: string(x.CredentialState), CredentialDetail: x.CredentialDetail,
			SentItems: x.SentItems, SentBytes: x.SentBytes,
			LastSuccessAt: x.LastSuccessAt, LastFailureAt: x.LastFailureAt, LastFailureClass: x.LastFailureClass,
			LastReportedAt: x.LastReportedAt, State: x.State,
		}
		if e.Signals == nil {
			e.Signals = []string{}
		}
		for _, d := range x.Dropped {
			e.Dropped = append(e.Dropped, envStatusTelemetryDrop{Reason: d.Reason, Items: d.Items})
		}
		out.Exports = append(out.Exports, e)
	}
	return out
}

// writeStatusTelemetryExports is the text form.
func writeStatusTelemetryExports(w io.Writer, t *envStatusTelemetryExports) {
	if t == nil {
		return
	}
	const label, indent = "  exports       ", "                "
	if !t.Supported || len(t.Exports) == 0 {
		fmt.Fprintf(w, "%s%s\n", label, t.Detail)
		return
	}
	if t.Forwarding != nil && !*t.Forwarding {
		fmt.Fprintf(w, "%snothing is being forwarded now: the control plane's export path is not live\n", label)
		fmt.Fprintf(w, "%s(counts below are what was sent before it went down)\n", indent)
	} else {
		fmt.Fprintf(w, "%s%d hosted telemetry export(s)", label, len(t.Exports))
		if t.WindowStart != "" {
			fmt.Fprintf(w, ", counted since %s", t.WindowStart)
		}
		fmt.Fprintln(w)
	}
	if t.Detail != "" {
		fmt.Fprintf(w, "%s%s\n", indent, t.Detail)
	}
	for _, x := range t.Exports {
		fmt.Fprintf(w, "%s%s [%s: %s] %s", indent, x.Name, x.Kind, strings.Join(x.Signals, ", "), strings.ToUpper(x.State))
		fmt.Fprintf(w, " — sent %d items (%s)%s\n", x.SentItems, exportBytes(x.SentBytes), exportDrops(x.Dropped))
		var when []string
		if x.LastSuccessAt != "" {
			when = append(when, "last success "+x.LastSuccessAt)
		}
		if x.LastFailureAt != "" {
			f := "last failure " + x.LastFailureAt
			if x.LastFailureClass != "" {
				f += " (" + x.LastFailureClass + ")"
			}
			when = append(when, f)
		}
		if x.LastReportedAt != "" {
			when = append(when, "reported "+x.LastReportedAt)
		}
		if len(when) > 0 {
			fmt.Fprintf(w, "%s    %s\n", indent, strings.Join(when, ", "))
		}
		if x.Credential != "" && x.CredentialState != string(deploytarget.TelemetryCredentialReadable) {
			state := strings.ToUpper(x.CredentialState)
			fmt.Fprintf(w, "%s    credential %s is %s", indent, x.Credential, state)
			switch x.CredentialState {
			case string(deploytarget.TelemetryCredentialMissing), string(deploytarget.TelemetryCredentialDeleted):
				fmt.Fprintf(w, ": set it with `%s env secret set --env %s %s` (value on stdin)", Name(), t.env, x.Credential)
			}
			if x.CredentialDetail != "" {
				fmt.Fprintf(w, " (%s)", x.CredentialDetail)
			}
			fmt.Fprintln(w)
		}
	}
}

func exportBytes(n int64) string {
	if n <= 0 {
		return "0 B"
	}
	return humanFileSize(n)
}

// exportDrops renders the drops: lost items by reason, then the items held
// back (datadog's delta baseline), which are not a loss.
func exportDrops(drops []envStatusTelemetryDrop) string {
	var lost, held []string
	var lostN, heldN int64
	sorted := append([]envStatusTelemetryDrop(nil), drops...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Reason < sorted[j].Reason })
	for _, d := range sorted {
		if d.Items <= 0 {
			continue
		}
		if d.Reason == telemetryDeltaBaseline {
			heldN += d.Items
			held = append(held, fmt.Sprintf("%s %d", d.Reason, d.Items))
			continue
		}
		lostN += d.Items
		lost = append(lost, fmt.Sprintf("%s %d", d.Reason, d.Items))
	}
	var out string
	if lostN > 0 {
		out += fmt.Sprintf("; dropped %d (%s)", lostN, strings.Join(lost, ", "))
	}
	if heldN > 0 {
		out += fmt.Sprintf("; held back %d (%s: waiting for a baseline, not lost)", heldN, strings.Join(held, ", "))
	}
	return out
}
