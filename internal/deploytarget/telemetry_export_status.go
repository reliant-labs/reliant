package deploytarget

// Hosted telemetry exports, read back: how each export of a hosted env is
// doing, and whether the credential it names holds a value the control
// plane's export tier can read.
//
// Two rpcs of controlplane.v1.DeployService, both gated on
// release.CapabilityReportsTelemetryExportStatus (a control plane that does
// not advertise it does not serve them). forge does not import
// control-plane, so the wire is declared here in proto3 JSON; a 64-bit
// counter arrives as a JSON string (wireInt64).

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/cli/cmdutil"
	"github.com/reliant-labs/forge/pkg/release"
)

const (
	procGetTelemetryExportStatus          = "controlplane.v1.DeployService/GetTelemetryExportStatus"
	procCheckTelemetryExportCredentials   = "controlplane.v1.DeployService/CheckTelemetryExportCredentials"
	procListSecrets                       = "controlplane.v1.SecretStoreService/ListSecrets"
	telemetryExportCredentialStatePrefix  = "TELEMETRY_EXPORT_CREDENTIAL_STATE_"
	maxTelemetryExportCredentialsPerCheck = 16
)

// TelemetryCredentialState is whether an export's credential holds a value
// its reader can use, in the short lowercase form forge prints.
type TelemetryCredentialState string

const (
	// TelemetryCredentialNone marks an export that declares no credential
	// (an otlp export that sends no headers).
	TelemetryCredentialNone TelemetryCredentialState = ""
	// TelemetryCredentialReadable marks a live current version at the path
	// the env's export reader role reads.
	TelemetryCredentialReadable TelemetryCredentialState = "readable"
	// TelemetryCredentialMissing marks a credential with no value there.
	TelemetryCredentialMissing TelemetryCredentialState = "missing"
	// TelemetryCredentialDeleted marks a credential whose current version is
	// soft-deleted (or destroyed), so the reader reads nothing.
	TelemetryCredentialDeleted TelemetryCredentialState = "deleted"
	// TelemetryCredentialUnknown marks a credential the store could not be
	// asked about.
	TelemetryCredentialUnknown TelemetryCredentialState = "unknown"
)

// credentialStateFromWire maps the proto enum name. A name this forge does not
// know is UNKNOWN, never readable: a state forge cannot read is not one it
// may call healthy.
func credentialStateFromWire(name string) TelemetryCredentialState {
	short := strings.ToLower(strings.TrimPrefix(name, telemetryExportCredentialStatePrefix))
	switch short {
	case "", "unspecified":
		return TelemetryCredentialNone
	case "readable", "missing", "deleted", "unknown":
		return TelemetryCredentialState(short)
	}
	return TelemetryCredentialUnknown
}

// TelemetryExportDrop is items an export did not deliver, by reason: one of
// queue_full, failed, unavailable, shutdown or delta_baseline (datadog's
// delta baseline: held back, not lost).
type TelemetryExportDrop struct {
	Reason string
	Items  int64
}

// TelemetryExportHealth is one export of an env's current deploy shape, as
// the control plane reports it over the status window.
type TelemetryExportHealth struct {
	Name    string
	Kind    string
	Signals []string
	// Credential is the NAME of the secret-store value, never a value.
	Credential       string
	CredentialState  TelemetryCredentialState
	CredentialDetail string
	SentItems        int64
	SentBytes        int64
	Dropped          []TelemetryExportDrop
	// The timestamps are RFC 3339 as the control plane sent them, "" when
	// there is none.
	LastSuccessAt    string
	LastFailureAt    string
	LastFailureClass string
	LastReportedAt   string
	// State is the control plane's own verdict (not_forwarding,
	// credential_missing, credential_deleted, failing, healthy, idle),
	// passed through verbatim.
	State string
}

// TelemetryExportStatus is GetTelemetryExportStatusResponse.
type TelemetryExportStatus struct {
	// Forwarding is whether the export path is live now.
	Forwarding bool
	// WindowStart is where the counts begin; they cover [WindowStart, now].
	WindowStart string
	// Detail says why Exports is empty when the shape declares some.
	Detail  string
	Exports []TelemetryExportHealth
}

type wireTelemetryExportStatus struct {
	Forwarding  bool   `json:"forwarding"`
	WindowStart string `json:"windowStart"`
	Detail      string `json:"detail"`
	Exports     []struct {
		Name             string    `json:"name"`
		Kind             string    `json:"kind"`
		Signals          []string  `json:"signals"`
		Credential       string    `json:"credential"`
		CredentialState  string    `json:"credentialState"`
		CredentialDetail string    `json:"credentialDetail"`
		SentItems        wireInt64 `json:"sentItems"`
		SentBytes        wireInt64 `json:"sentBytes"`
		Dropped          []struct {
			Reason string    `json:"reason"`
			Items  wireInt64 `json:"items"`
		} `json:"dropped"`
		LastSuccessAt    string `json:"lastSuccessAt"`
		LastFailureAt    string `json:"lastFailureAt"`
		LastFailureClass string `json:"lastFailureClass"`
		LastReportedAt   string `json:"lastReportedAt"`
		State            string `json:"state"`
	} `json:"exports"`
}

// GetTelemetryExportStatus reads the health of an env's hosted telemetry
// exports. Call it only on a control plane that advertises
// release.CapabilityReportsTelemetryExportStatus.
func GetTelemetryExportStatus(ctx context.Context, c HostedCaller, environmentID string) (TelemetryExportStatus, error) {
	var resp wireTelemetryExportStatus
	if err := c.Call(ctx, procGetTelemetryExportStatus, map[string]any{"environmentId": environmentID}, &resp); err != nil {
		return TelemetryExportStatus{}, err
	}
	out := TelemetryExportStatus{Forwarding: resp.Forwarding, WindowStart: resp.WindowStart, Detail: resp.Detail}
	for _, x := range resp.Exports {
		h := TelemetryExportHealth{
			Name: x.Name, Kind: x.Kind, Signals: x.Signals,
			Credential: x.Credential, CredentialState: credentialStateFromWire(x.CredentialState), CredentialDetail: x.CredentialDetail,
			SentItems: x.SentItems.Int64(), SentBytes: x.SentBytes.Int64(),
			LastSuccessAt: x.LastSuccessAt, LastFailureAt: x.LastFailureAt, LastFailureClass: x.LastFailureClass,
			LastReportedAt: x.LastReportedAt, State: x.State,
		}
		for _, d := range x.Dropped {
			h.Dropped = append(h.Dropped, TelemetryExportDrop{Reason: d.Reason, Items: d.Items.Int64()})
		}
		out.Exports = append(out.Exports, h)
	}
	return out, nil
}

// TelemetryCredentialCheck is the verdict on one credential name.
type TelemetryCredentialCheck struct {
	Name   string
	State  TelemetryCredentialState
	Detail string
}

// CheckTelemetryExportCredentials asks the control plane whether each named
// credential holds a value the env's export reader role can read, one verdict
// per name in request order. A name the response leaves out, or answers
// without a state, is UNKNOWN. Call it only on a control plane that advertises
// release.CapabilityReportsTelemetryExportStatus.
func CheckTelemetryExportCredentials(ctx context.Context, c HostedCaller, environmentID string, names []string) ([]TelemetryCredentialCheck, error) {
	var resp struct {
		Credentials []struct {
			Name   string `json:"name"`
			State  string `json:"state"`
			Detail string `json:"detail"`
		} `json:"credentials"`
	}
	req := map[string]any{"environmentId": environmentID, "credentials": names}
	if err := c.Call(ctx, procCheckTelemetryExportCredentials, req, &resp); err != nil {
		return nil, err
	}
	byName := map[string]TelemetryCredentialCheck{}
	for _, x := range resp.Credentials {
		st := credentialStateFromWire(x.State)
		if st == TelemetryCredentialNone {
			st = TelemetryCredentialUnknown
		}
		byName[x.Name] = TelemetryCredentialCheck{Name: x.Name, State: st, Detail: x.Detail}
	}
	out := make([]TelemetryCredentialCheck, 0, len(names))
	for _, n := range names {
		chk, ok := byName[n]
		if !ok {
			chk = TelemetryCredentialCheck{Name: n, State: TelemetryCredentialUnknown, Detail: "the control plane did not answer for this name"}
		}
		out = append(out, chk)
	}
	return out, nil
}

// checkHostedExportCredentials refuses a deploy whose telemetry exports name
// a credential the env's secret store does not hold a readable value for.
//
// An export whose credential is not there forwards nothing, silently, from
// the first request: the control plane would accept the deploy and the
// exports would simply be empty. So this runs BEFORE the environment is
// written — a deploy of an env that holds the credential unset is refused
// with the command that sets it, and nothing of the deploy has landed.
//
// MISSING and DELETED refuse. UNKNOWN (the store could not be asked, or the
// control plane cannot judge) and a failed check do NOT: a verdict forge
// could not get is no reason to block a deploy, so it warns that the
// credentials went unverified and proceeds. A failed batch leaves only its
// own names unverified, so it never overrides another batch's refusal.
// `forge secret set` ensures the env WITHOUT a shape and never reaches this.
func checkHostedExportCredentials(ctx context.Context, c HostedCaller, ref HostedEnvRef, reader *release.BundleReader, declared release.Shape) error {
	byCredential := map[string][]string{}
	for _, x := range declared.TelemetryExports {
		if x.Credential != "" {
			byCredential[x.Credential] = append(byCredential[x.Credential], x.Name)
		}
	}
	if len(byCredential) == 0 {
		return nil
	}
	names := make([]string, 0, len(byCredential))
	for n := range byCredential {
		names = append(names, n)
	}
	sort.Strings(names)

	warn := ref.Warn
	if warn == nil {
		warn = os.Stderr
	}
	unverified := func(which []string, why string) {
		fmt.Fprintf(warn, "warning: could not verify the telemetry export credential(s) %s in env %q (%s); the deploy proceeds unverified. `%s env secret list --env %s` asks the store directly\n",
			strings.Join(which, ", "), ref.Name, why, cmdutil.Name(), ref.Name)
	}

	var checks []TelemetryCredentialCheck
	envID, err := LookupHostedEnvironment(ctx, c, ref.Project, ref.Name)
	switch {
	case errors.Is(err, ErrHostedEnvironmentNotFound):
		// An env the control plane has never seen holds no secrets: every
		// credential is missing, and nothing is created to find out.
		for _, n := range names {
			checks = append(checks, TelemetryCredentialCheck{Name: n, State: TelemetryCredentialMissing})
		}
	case err != nil:
		unverified(names, err.Error())
		return nil
	case reader.Supports(release.CapabilityReportsTelemetryExportStatus):
		// Judged exactly as the env's export reader role would read them.
		for start := 0; start < len(names); start += maxTelemetryExportCredentialsPerCheck {
			end := min(start+maxTelemetryExportCredentialsPerCheck, len(names))
			got, cerr := CheckTelemetryExportCredentials(ctx, c, envID, names[start:end])
			if cerr != nil {
				// Only this batch goes unverified: a MISSING or DELETED
				// verdict another batch returned still refuses.
				for _, n := range names[start:end] {
					got = append(got, TelemetryCredentialCheck{Name: n, State: TelemetryCredentialUnknown, Detail: cerr.Error()})
				}
			}
			checks = append(checks, got...)
		}
	default:
		// A control plane that forwards exports but cannot judge a
		// credential: env secrets live at exactly the path the export
		// reader reads, so presence in the env's store is the next best
		// evidence.
		got, lerr := credentialChecksFromSecretList(ctx, c, envID, names)
		if lerr != nil {
			unverified(names, lerr.Error())
			return nil
		}
		checks = got
	}

	var refused []string
	// Unverified names grouped by why, in first-seen order.
	var whys []string
	unknown := map[string][]string{}
	for _, chk := range checks {
		for _, export := range sortedCopy(byCredential[chk.Name]) {
			switch chk.State {
			case TelemetryCredentialMissing:
				refused = append(refused, fmt.Sprintf("  export %q: secret %s is not set in env %q. Create it: %#q (the value on stdin)",
					export, chk.Name, ref.Name, setSecretCommand(ref.Name, chk.Name)))
			case TelemetryCredentialDeleted:
				refused = append(refused, fmt.Sprintf("  export %q: secret %s is set but its current version is deleted, so the control plane reads nothing. Set it again (or undelete it) to restore it: %#q (the value on stdin)",
					export, chk.Name, setSecretCommand(ref.Name, chk.Name)))
			}
		}
		if chk.State == TelemetryCredentialUnknown {
			why := chk.Detail
			if why == "" {
				why = "the control plane could not read them"
			}
			if _, seen := unknown[why]; !seen {
				whys = append(whys, why)
			}
			unknown[why] = append(unknown[why], chk.Name)
		}
	}
	if len(refused) > 0 {
		for _, why := range whys {
			refused = append(refused, fmt.Sprintf("  also unverified (%s): %s", why, strings.Join(unknown[why], ", ")))
		}
		return release.RefuseUnlessRollback(fmt.Errorf("ensure environment %q: its telemetry exports cannot forward, because the credential each names holds no readable value in the env's secret store, "+
			"so the control plane would accept the deploy and the exports would stay empty. Nothing was sent. Set the secret, or remove the export until you have.\n%s",
			ref.Name, strings.Join(refused, "\n")))
	}
	for _, why := range whys {
		unverified(unknown[why], why)
	}
	return nil
}

func setSecretCommand(env, name string) string {
	return fmt.Sprintf("%s env secret set --env %s %s", cmdutil.Name(), env, name)
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// credentialChecksFromSecretList judges names by the env's secret list
// (SecretStoreService/ListSecrets, value-free by construction): present when
// the secret has a live current version.
func credentialChecksFromSecretList(ctx context.Context, c HostedCaller, environmentID string, names []string) ([]TelemetryCredentialCheck, error) {
	var resp struct {
		Secrets []struct {
			Name                    string `json:"name"`
			CurrentVersion          uint32 `json:"currentVersion"`
			CurrentVersionDeleted   bool   `json:"currentVersionDeleted"`
			CurrentVersionDestroyed bool   `json:"currentVersionDestroyed"`
		} `json:"secrets"`
	}
	if err := c.Call(ctx, procListSecrets, map[string]any{"environmentId": environmentID}, &resp); err != nil {
		return nil, fmt.Errorf("list the env's secrets: %w", err)
	}
	state := map[string]TelemetryCredentialState{}
	for _, s := range resp.Secrets {
		switch {
		case s.CurrentVersion == 0:
			state[s.Name] = TelemetryCredentialMissing
		case s.CurrentVersionDeleted || s.CurrentVersionDestroyed:
			state[s.Name] = TelemetryCredentialDeleted
		default:
			state[s.Name] = TelemetryCredentialReadable
		}
	}
	out := make([]TelemetryCredentialCheck, 0, len(names))
	for _, n := range names {
		st, ok := state[n]
		if !ok {
			st = TelemetryCredentialMissing
		}
		out = append(out, TelemetryCredentialCheck{Name: n, State: st})
	}
	return out, nil
}
