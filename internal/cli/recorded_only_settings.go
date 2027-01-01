package cli

// SETTINGS THAT ARE ONLY RECORDED. An env may declare trusted_builder,
// admission_verify, signed_promotions, bundle_kinds or approvals at
// "enforce" in its delivery_policy before anything enforces them. forge
// judges none of them itself, and a control plane that enforces one says so
// with its capability (release.CapabilityEnforcesTrustedBuilder and its
// neighbours). Until then the deploy says that the setting blocks no
// promotion, so nobody relies on a gate that is not there.
//
// A WARNING, NEVER A FAILURE. It changes no exit code, and a control plane
// that cannot be asked costs one warning line and at most
// recordedOnlyAskTimeout.
//
// NOT COVERED: --explain, --dry-run and --offline-ledger write no promotion
// through runPromote and print nothing here, and the policy read is this
// checkout's, which an older release's own policy may differ from.

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// recordedOnlyAskTimeout bounds the one question the warning may ask. A var
// so a test does not wait for it.
var recordedOnlyAskTimeout = 3 * time.Second

// recordedSetting is a delivery_policy setting declared at enforce, and the
// capability of a control plane that enforces it. line is its own warning,
// after "env <env>: "; "" for a setting that shares one with the others.
type recordedSetting struct {
	name, capability, line string
}

// enforcedByCapability are p's settings at enforce that only a control plane
// advertising their capability enforces, in declaration order. A setting whose
// enforcement would change nothing is left out: bundle_kinds that narrow
// nothing, and approvals the requester meets alone.
func enforcedByCapability(p *release.ShapeDeliveryPolicy) []recordedSetting {
	if p == nil {
		return nil
	}
	a, k := p.Approvals, p.BundleKinds
	// approval_hook is named because it is an approval that blocks today.
	approvals := fmt.Sprintf("approvals is set to \"enforce\" (required = %d), but it blocks no promotion yet: "+
		"nobody is asked to approve one. For an approval that blocks today, use approval_hook.", a.Required)
	var out []recordedSetting
	for _, s := range []struct {
		recordedSetting
		mode    release.DeliveryMode
		changes bool
	}{
		{recordedSetting{name: "trusted_builder", capability: release.CapabilityEnforcesTrustedBuilder}, p.TrustedBuilder.Mode, true},
		{recordedSetting{name: "admission_verify", capability: release.CapabilityEnforcesAdmissionVerify}, p.AdmissionVerify.Mode, true},
		{recordedSetting{name: "signed_promotions", capability: release.CapabilityEnforcesSignedPromotions}, p.SignedPromotions.Mode, true},
		{recordedSetting{name: "bundle_kinds", capability: release.CapabilityEnforcesBundleKinds}, k.Mode, len(k.Allow)+len(k.Deny) > 0},
		{recordedSetting{"approvals", release.CapabilityEnforcesApprovals, approvals}, a.Mode, a.Required > 1 || len(a.Approvers)+len(a.ApproverRoles) > 0},
	} {
		if s.mode == release.DeliveryEnforce && s.changes {
			out = append(out, s.recordedSetting)
		}
	}
	return out
}

// recordedOnlyNotes are the warnings a promotion to env prints about the
// settings its policy enforces and nothing judges yet. Nil when there is
// nothing to say.
func recordedOnlyNotes(ctx context.Context, env string, ledger envLedger) []string {
	if ledger.Rendered == nil {
		return nil
	}
	settings := enforcedByCapability(ledger.Rendered.DeliveryPolicy)
	if len(settings) == 0 {
		return nil
	}
	// An env with no control plane has nothing to ask: forge judges none.
	if ledger.Hosted {
		store, ok := ledger.Bindings.(*hostedStore)
		if !ok {
			return nil
		}
		advertised, err := store.advertisedForWarning(ctx)
		if err != nil {
			return []string{couldNotAskNote(env, settings, err)}
		}
		settings = slices.DeleteFunc(settings, func(s recordedSetting) bool { return slices.Contains(advertised, s.capability) })
	}
	return recordedNotes(env, settings)
}

// recordedNotes words the warnings for settings nothing enforces: one line for
// all that say the same, then each that has its own.
func recordedNotes(env string, settings []recordedSetting) []string {
	var names, out []string
	for _, s := range settings {
		if s.line == "" {
			names = append(names, s.name)
		}
	}
	switch len(names) {
	case 0:
	case 1:
		out = append(out, fmt.Sprintf("env %s: %s is set to \"enforce\", but it is only recorded: it blocks no promotion yet.", env, names[0]))
	default:
		out = append(out, fmt.Sprintf("env %s: %s are set to \"enforce\", but they are only recorded: they block no promotion yet.", env, joinWithAnd(names)))
	}
	for _, s := range settings {
		if s.line != "" {
			out = append(out, "env "+env+": "+s.line)
		}
	}
	return out
}

// couldNotAskNote is the one warning for a control plane that did not say what
// it enforces.
func couldNotAskNote(env string, settings []recordedSetting, err error) string {
	names := make([]string, len(settings))
	for i, s := range settings {
		names[i] = s.name
	}
	blocks := "the setting blocks"
	if len(names) > 1 {
		blocks = "the settings block"
	}
	return fmt.Sprintf("env %s: could not ask the control plane whether it enforces %s (%s). If it does not, %s no promotion.",
		env, joinWithAnd(names), firstLine(err.Error()), blocks)
}

// joinWithAnd is "a", "a and b", "a, b and c".
func joinWithAnd(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	last := len(names) - 1
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

// advertisedForWarning is what the control plane says it enforces. It reads
// the GetCapabilities answer the plan's vulnerability line needs moments later
// and keeps it for that line, so a deploy makes no call it did not make before.
// A question that fails is not kept: the plan asks again, as it always has.
func (s *hostedStore) advertisedForWarning(ctx context.Context) ([]string, error) {
	s.mu.Lock()
	known := s.controlCaps
	s.mu.Unlock()
	if known != nil {
		return *known, nil
	}
	ctx, cancel := context.WithTimeout(ctx, recordedOnlyAskTimeout)
	defer cancel()
	f, err := s.vulnFeatures(ctx)
	return f.advertised, err
}

// warnRecordedOnly prints the warnings and returns them as the plan document
// carries them (promotePlan.DeliveryPolicyNote): the same text, one per line.
func warnRecordedOnly(ctx context.Context, w io.Writer, env string, ledger envLedger) string {
	notes := recordedOnlyNotes(ctx, env, ledger)
	for _, n := range notes {
		fmt.Fprintf(w, "[deploy] WARNING: %s\n", n)
	}
	return strings.Join(notes, "\n")
}
