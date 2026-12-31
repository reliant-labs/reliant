package cli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/deploytarget"
	"github.com/reliant-labs/forge/pkg/release"
)

// capabilityCaller answers GetCapabilities with answer and sends every other
// call to next.
type capabilityCaller struct {
	next   cloudCaller
	answer func(ctx context.Context) (features []string, err error)
	asked  int
}

func (c *capabilityCaller) Call(ctx context.Context, proc string, req, out any) error {
	if proc != deploytarget.ProcDeployCapabilities {
		return c.next.Call(ctx, proc, req, out)
	}
	c.asked++
	features, err := c.answer(ctx)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(map[string]any{"bundleDocumentFeatures": features})
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func advertising(features ...string) func(context.Context) ([]string, error) {
	return func(context.Context) ([]string, error) { return features, nil }
}

// policyEntities is an env whose delivery_policy is the default with change
// applied.
func policyEntities(change func(*release.ShapeDeliveryPolicy)) *KCLEntities {
	p := release.DefaultDeliveryPolicy()
	change(&p)
	return &KCLEntities{DeliveryPolicy: &p}
}

const enforced = release.DeliveryEnforce

// recordedSettingCases is every setting the warning covers, each enforced
// alone.
var recordedSettingCases = []struct {
	name, capability, want string
	enforce                func(*release.ShapeDeliveryPolicy)
}{
	{"trusted_builder", release.CapabilityEnforcesTrustedBuilder,
		`env prod: trusted_builder is set to "enforce", but it is only recorded: it blocks no promotion yet.`,
		func(p *release.ShapeDeliveryPolicy) { p.TrustedBuilder.Mode = enforced }},
	{"admission_verify", release.CapabilityEnforcesAdmissionVerify,
		`env prod: admission_verify is set to "enforce", but it is only recorded: it blocks no promotion yet.`,
		func(p *release.ShapeDeliveryPolicy) { p.AdmissionVerify.Mode = enforced }},
	{"signed_promotions", release.CapabilityEnforcesSignedPromotions,
		`env prod: signed_promotions is set to "enforce", but it is only recorded: it blocks no promotion yet.`,
		func(p *release.ShapeDeliveryPolicy) { p.SignedPromotions.Mode = enforced }},
	{"bundle_kinds", release.CapabilityEnforcesBundleKinds,
		`env prod: bundle_kinds is set to "enforce", but it is only recorded: it blocks no promotion yet.`,
		func(p *release.ShapeDeliveryPolicy) {
			p.BundleKinds = release.ShapeBundleKinds{Mode: enforced, Deny: []string{"Secret"}}
		}},
	{"approvals", release.CapabilityEnforcesApprovals,
		`env prod: approvals is set to "enforce" (required = 2), but it blocks no promotion yet: nobody is asked to approve one. For an approval that blocks today, use approval_hook.`,
		func(p *release.ShapeDeliveryPolicy) {
			p.Approvals = release.ShapeApprovals{Mode: enforced, Required: 2, Approvers: []string{"ana@acme.test", "bo@acme.test"}}
		}},
}

// Each setting at enforce is warned about where nothing enforces it, and only
// there: a control plane that advertises that setting's capability, and an env
// that audits it, are not warned.
func TestRecordedOnlyNotes_EachSetting(t *testing.T) {
	ask := func(e *KCLEntities, features ...string) []string {
		caller := &capabilityCaller{answer: advertising(features...)}
		return recordedOnlyNotes(context.Background(), "prod", envLedger{Bindings: &hostedStore{client: caller}, Hosted: true, Rendered: e})
	}
	for _, tc := range recordedSettingCases {
		t.Run(tc.name, func(t *testing.T) {
			e := policyEntities(tc.enforce)
			if got := ask(e, release.BundleDocFeatures()...); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("a control plane that only records it: %q, want %q", got, tc.want)
			}
			if got := ask(e, append(release.BundleDocFeatures(), tc.capability)...); len(got) != 0 {
				t.Errorf("a control plane that enforces it: warned %q", got)
			}
			if got := recordedOnlyNotes(context.Background(), "prod", envLedger{Rendered: e}); !slices.Equal(got, []string{tc.want}) {
				t.Errorf("no control plane: %q, want %q", got, tc.want)
			}
		})
	}
	if got := ask(policyEntities(func(*release.ShapeDeliveryPolicy) {})); len(got) != 0 {
		t.Errorf("every setting at audit: warned %q", got)
	}
	if got := ask(&KCLEntities{}); len(got) != 0 {
		t.Errorf("no policy declared: warned %q", got)
	}
}

// The freeze checks run before the warning and may have asked the control plane
// already (hostedStore.advertises). Their answer is the same list, so it
// decides the warning too, without a second question.
func TestRecordedOnlyNotes_ReadsTheListTheFreezeChecksFetched(t *testing.T) {
	for _, tc := range recordedSettingCases {
		for name, c := range map[string]struct {
			features []string
			want     []string
		}{
			"enforced":      {append(release.BundleDocFeatures(), tc.capability), nil},
			"only recorded": {release.BundleDocFeatures(), []string{tc.want}},
		} {
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				caller := &capabilityCaller{answer: advertising(c.features...)}
				store := &hostedStore{client: caller}
				if _, err := store.advertises(context.Background(), release.CapabilityEnforcesDeployFreeze); err != nil {
					t.Fatal(err)
				}
				if store.controlCaps == nil {
					t.Fatal("the freeze check left controlCaps empty, so this test proves nothing")
				}
				got := recordedOnlyNotes(context.Background(), "prod", envLedger{Bindings: store, Hosted: true, Rendered: policyEntities(tc.enforce)})
				if !slices.Equal(got, c.want) {
					t.Errorf("notes = %q, want %q", got, c.want)
				}
				if caller.asked != 1 {
					t.Errorf("GetCapabilities asked %d times, want 1", caller.asked)
				}
			})
		}
	}
}

// Several settings share one line, approvals keeps its own, and one the
// control plane enforces drops out.
func TestRecordedOnlyNotes_SeveralSettings(t *testing.T) {
	all := policyEntities(func(p *release.ShapeDeliveryPolicy) {
		for _, tc := range recordedSettingCases {
			tc.enforce(p)
		}
	})
	caller := &capabilityCaller{answer: advertising(release.CapabilityEnforcesAdmissionVerify)}
	got := recordedOnlyNotes(context.Background(), "prod", envLedger{Bindings: &hostedStore{client: caller}, Hosted: true, Rendered: all})
	want := []string{
		`env prod: trusted_builder, signed_promotions and bundle_kinds are set to "enforce", but they are only recorded: they block no promotion yet.`,
		recordedSettingCases[4].want,
	}
	if !slices.Equal(got, want) {
		t.Errorf("notes =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// Enforcing these would change nothing, so there is nothing to warn about.
func TestRecordedOnlyNotes_QuietWhenEnforcingChangesNothing(t *testing.T) {
	no := false
	for name, tc := range map[string]struct {
		change func(*release.ShapeDeliveryPolicy)
		warns  bool
	}{
		"bundle_kinds with both lists empty": {func(p *release.ShapeDeliveryPolicy) { p.BundleKinds.Mode = enforced }, false},
		"bundle_kinds with an allow list": {func(p *release.ShapeDeliveryPolicy) {
			p.BundleKinds = release.ShapeBundleKinds{Mode: enforced, Allow: []string{"Service"}}
		}, true},
		"one approval, nobody named": {func(p *release.ShapeDeliveryPolicy) {
			p.Approvals = release.ShapeApprovals{Mode: enforced, Required: 1}
		}, false},
		"one approval, from the people named": {func(p *release.ShapeDeliveryPolicy) {
			p.Approvals = release.ShapeApprovals{Mode: enforced, Required: 1, Approvers: []string{"ana@acme.test"}}
		}, true},
		"one approval, from a role": {func(p *release.ShapeDeliveryPolicy) {
			p.Approvals = release.ShapeApprovals{Mode: enforced, Required: 1, ApproverRoles: []string{"admin"}}
		}, true},
		"one approval, the requester's not counting": {func(p *release.ShapeDeliveryPolicy) {
			p.Approvals = release.ShapeApprovals{Mode: enforced, Required: 1, RequesterCounts: &no, Approvers: []string{"ana@acme.test"}}
		}, true},
	} {
		ledger := envLedger{Bindings: &hostedStore{client: &capabilityCaller{answer: advertising()}}, Hosted: true, Rendered: policyEntities(tc.change)}
		if got := recordedOnlyNotes(context.Background(), "prod", ledger); (len(got) > 0) != tc.warns {
			t.Errorf("%s: notes = %q, want a warning: %v", name, got, tc.warns)
		}
	}
}

// A promotion prints the warning on stderr, carries the same text in its
// --json document, exits as it would have, and asks the control plane no more
// often than one with nothing to warn about.
func TestPromote_RecordedOnlySettingWarns(t *testing.T) {
	_, store := hostedPromoteFixture(t, "v1")
	caller := &capabilityCaller{next: store.client, answer: advertising()}
	store.client = caller
	doc, stderr := promoteForWarning(t, store, recordedSettingCases[0].enforce)
	if want := "[deploy] WARNING: " + recordedSettingCases[0].want + "\n"; strings.Count(stderr, want) != 1 {
		t.Errorf("stderr lacks one %q:\n%s", want, stderr)
	}
	if doc["delivery_policy_note"] != recordedSettingCases[0].want {
		t.Errorf("delivery_policy_note = %v, want %q", doc["delivery_policy_note"], recordedSettingCases[0].want)
	}

	_, store = hostedPromoteFixture(t, "v1")
	quiet := &capabilityCaller{next: store.client, answer: advertising()}
	store.client = quiet
	doc, stderr = promoteForWarning(t, store, func(*release.ShapeDeliveryPolicy) {})
	if _, has := doc["delivery_policy_note"]; has || strings.Contains(stderr, "WARNING") {
		t.Errorf("nothing to say, yet: %v\n%s", doc["delivery_policy_note"], stderr)
	}
	if caller.asked != quiet.asked {
		t.Errorf("GetCapabilities asked %d times with the warning, %d without; want no extra call", caller.asked, quiet.asked)
	}
}

// A control plane that fails the question, or never answers it, costs one
// warning line and the bounded wait, never the promotion.
func TestPromote_GoesThroughWhenCapabilitiesCannotBeRead(t *testing.T) {
	prev := recordedOnlyAskTimeout
	recordedOnlyAskTimeout = 50 * time.Millisecond
	t.Cleanup(func() { recordedOnlyAskTimeout = prev })

	two := func(p *release.ShapeDeliveryPolicy) {
		p.TrustedBuilder.Mode = enforced
		p.SignedPromotions.Mode = enforced
	}
	for name, tc := range map[string]struct {
		hangs   bool
		enforce func(*release.ShapeDeliveryPolicy)
		want    string
	}{
		"an error, one setting": {false, recordedSettingCases[0].enforce,
			"env prod: could not ask the control plane whether it enforces trusted_builder (connection refused). If it does not, the setting blocks no promotion."},
		"an error, two settings": {false, two,
			"env prod: could not ask the control plane whether it enforces trusted_builder and signed_promotions (connection refused). If it does not, the settings block no promotion."},
		"a hang": {true, recordedSettingCases[0].enforce,
			"env prod: could not ask the control plane whether it enforces trusted_builder (context deadline exceeded). If it does not, the setting blocks no promotion."},
	} {
		t.Run(name, func(t *testing.T) {
			_, store := hostedPromoteFixture(t, "v1")
			store.client = &capabilityCaller{next: store.client, answer: func(ctx context.Context) ([]string, error) {
				// Only the warning bounds its question. The promotion's
				// others wait for the client's own timeout, as before,
				// so here they fail at once.
				if _, bounded := ctx.Deadline(); bounded && tc.hangs {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				return nil, errors.New("connection refused")
			}}
			doc, stderr := promoteForWarning(t, store, tc.enforce)
			if strings.Count(stderr, "[deploy] WARNING: ") != 1 || !strings.Contains(stderr, "[deploy] WARNING: "+tc.want+"\n") {
				t.Errorf("stderr lacks the one line %q:\n%s", tc.want, stderr)
			}
			if doc["delivery_policy_note"] != tc.want {
				t.Errorf("delivery_policy_note = %v, want %q", doc["delivery_policy_note"], tc.want)
			}
		})
	}
}

// promoteForWarning promotes v2 to prod with --json under policy, requires it
// to be recorded, and returns the document and stderr.
func promoteForWarning(t *testing.T, store *hostedStore, policy func(*release.ShapeDeliveryPolicy)) (map[string]any, string) {
	t.Helper()
	var stdout string
	stderr, err := captureStderrE(t, func() (err error) {
		stdout, err = runHostedPromote(t, store, "v2", promoteOptions{JSON: true,
			Ledger: envLedger{Bindings: store, Releases: store, Hosted: true, Rendered: policyEntities(policy)}})
		return err
	})
	if err != nil {
		t.Fatalf("promote: %v", err)
	}
	cur, _, err := store.Current(context.Background(), "prod")
	if err != nil || cur.Release != "v2" {
		t.Fatalf("prod is on %s (%v), want v2: the warning must not stop the promotion", cur.Release, err)
	}
	var doc map[string]any
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout is not one document: %v\n%s", err, stdout)
	}
	return doc, stderr
}
