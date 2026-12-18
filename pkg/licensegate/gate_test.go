package licensegate

import (
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/release"
)

// sbom names an AGPL package, an LGPL one, an MIT one, one with no license
// recorded, a workflow's `uses:` (never judged) and a manifest (not a
// package).
const sbom = `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[
	{"type":"library","name":"ghostscript-wrapper","version":"1.0.0","purl":"pkg:npm/ghostscript-wrapper@1.0.0","licenses":[{"license":{"id":"AGPL-3.0-only"}}]},
	{"type":"library","name":"psycopg2","version":"2.9.9","purl":"pkg:pypi/psycopg2@2.9.9","licenses":[{"license":{"id":"LGPL-3.0-or-later"}}]},
	{"type":"library","name":"lodash","version":"4.17.21","purl":"pkg:npm/lodash@4.17.21","licenses":[{"expression":"MIT"}]},
	{"type":"library","name":"left-pad","version":"1.3.0","purl":"pkg:npm/left-pad@1.3.0"},
	{"type":"library","name":"actions/checkout","version":"v4","licenses":[{"license":{"id":"AGPL-3.0"}}],
	 "properties":[{"name":"syft:package:type","value":"github-action"},{"name":"syft:location:0:path","value":"/.github/workflows/ci.yml"}]},
	{"type":"file","name":"/package-lock.json"}]}`

var now = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

func components(t *testing.T) []Component {
	t.Helper()
	cs, err := ParseCycloneDX([]byte(sbom))
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

func TestParseCycloneDXReadsPackagesAndLicenses(t *testing.T) {
	cs := components(t)
	if len(cs) != 5 {
		t.Fatalf("got %d components, want the 5 packages (the file component left out)", len(cs))
	}
	if c := cs[4]; c.Type != "github-action" || c.Locations[0] != "/.github/workflows/ci.yml" {
		t.Errorf("action read as %+v", c)
	}
	if cs[2].Expression() != "MIT" || cs[3].Expression() != "" {
		t.Errorf("expressions %q %q", cs[2].Expression(), cs[3].Expression())
	}
	if got := (Component{Licenses: []string{"MIT OR Apache-2.0", "AGPL-3.0"}}).Expression(); got != "(MIT OR Apache-2.0) AND (AGPL-3.0)" {
		t.Errorf("several licenses joined as %q", got)
	}
	if _, err := ParseCycloneDX([]byte(`{"spdxVersion":"SPDX-2.3"}`)); err == nil {
		t.Error("an SPDX document was read as CycloneDX")
	}
}

func TestJudgeDefaultPolicySkipsActionsAndCountsUnknown(t *testing.T) {
	j := Judge(components(t), Policy{}, now)
	if j.Policy != PolicyDefault || j.Known != 3 || j.Unknown != 1 {
		t.Fatalf("judgement %+v (the action is not counted)", j)
	}
	got := map[string]Action{}
	for _, f := range j.Findings {
		got[f.Component.Name] = f.Action
	}
	if len(got) != 2 || got["ghostscript-wrapper"] != ActionBlock || got["psycopg2"] != ActionWarn {
		t.Fatalf("findings %v", got)
	}
}

func TestPolicyOfDropsInvalidExpiry(t *testing.T) {
	for _, expires := range []string{"2027-02-31", "", "tomorrow"} {
		p := PolicyOf(release.ShapeLicenseGate{Exemptions: []release.ShapeLicenseExempt{{Package: "x", Reason: "r", Expires: expires}}})
		if len(p.Exceptions) != 0 {
			t.Errorf("invalid expiry %q became an exception: %+v", expires, p.Exceptions)
		}
	}
	p := PolicyOf(release.ShapeLicenseGate{Allow: []string{"MIT"}, Deny: []string{"AGPL-3.0"},
		Exemptions: []release.ShapeLicenseExempt{{Package: "x", Reason: "r", Expires: "2027-01-31"}}})
	if len(p.Exceptions) != 1 || !p.Exceptions[0].Expires.Equal(time.Date(2027, 1, 31, 0, 0, 0, 0, time.UTC)) || p.Allowed[0] != "MIT" || p.Denied[0] != "AGPL-3.0" {
		t.Errorf("policy %+v", p)
	}
}

func TestEvaluateEnforceBlocks(t *testing.T) {
	ev := Evaluate(release.ShapeLicenseGate{Mode: release.DeliveryEnforce},
		[]Artifact{{Name: "api", Components: components(t)}}, now)
	if !ev.Refuses() || ev.Reason() != release.RefusalLicenseGateBlocked {
		t.Fatalf("evaluation %+v", ev)
	}
	if len(ev.Blocking) != 1 || ev.Blocking[0] != "api: ghostscript-wrapper 1.0.0 (AGPL-3.0-only)" ||
		len(ev.Warning) != 1 || !strings.HasPrefix(ev.Warning[0], "api: psycopg2") || ev.Unknown != 1 {
		t.Fatalf("evaluation %+v", ev)
	}
	g := ev.Gate()
	if g.Name != release.LicenseGateGateName || g.Status != release.GateStatusFailed || g.Details["outcome"] != OutcomeRefused ||
		!strings.Contains(g.Summary, "1 package(s) under a license the gate refuses") {
		t.Fatalf("gate %+v", g)
	}
}

func TestEvaluateAuditRecordsWouldRefuse(t *testing.T) {
	ev := Evaluate(release.ShapeLicenseGate{Mode: release.DeliveryAudit},
		[]Artifact{{Name: "api", Components: components(t)}}, now)
	g := ev.Gate()
	if g.Status != release.GateStatusFailed || g.Details["outcome"] != OutcomeAudit || !strings.HasPrefix(g.Summary, "AUDIT (would refuse): ") {
		t.Fatalf("gate %+v", g)
	}
}

// An artifact whose licenses could not be read is never a pass; a package
// that blocks names the reason even when another artifact is unscanned.
func TestEvaluateUnscannedRefuses(t *testing.T) {
	gate := release.ShapeLicenseGate{Mode: release.DeliveryEnforce}
	ev := Evaluate(gate, []Artifact{{Name: "web", Unscanned: "no SBOM"}}, now)
	if ev.Reason() != release.RefusalLicenseGateUnscanned || ev.Summary() != "licenses not read: web (no SBOM)" {
		t.Fatalf("evaluation %+v: %s", ev, ev.Summary())
	}
	ev = Evaluate(gate, []Artifact{{Name: "api", Components: components(t)}, {Name: "web", Unscanned: "no SBOM"}}, now)
	if ev.Reason() != release.RefusalLicenseGateBlocked || ev.Gate().Details["unscanned"] == nil {
		t.Fatalf("evaluation %+v", ev)
	}
}

func TestEvaluateExemptionIsDated(t *testing.T) {
	gate := release.ShapeLicenseGate{Mode: release.DeliveryEnforce, Exemptions: []release.ShapeLicenseExempt{
		{Package: "pkg:npm/ghostscript-wrapper", Reason: "commercial license bought", Expires: "2026-12-11"},
	}}
	arts := []Artifact{{Name: "api", Components: components(t)}}
	ev := Evaluate(gate, arts, now)
	if ev.Refuses() {
		t.Fatalf("an exemption live through its last day still refused: %+v", ev)
	}
	g := ev.Gate()
	if g.Status != release.GateStatusPassed || g.Details["outcome"] != OutcomePassed ||
		g.Summary != "1 artifact(s): nothing refused; 1 warning(s), 1 package(s) with no license recorded" {
		t.Fatalf("gate %+v", g)
	}
	ev = Evaluate(gate, arts, now.Add(24*time.Hour))
	if ev.Reason() != release.RefusalLicenseGateBlocked || len(ev.Notes) != 1 || !strings.Contains(ev.Notes[0], "expired on 2026-12-11") {
		t.Fatalf("an expired exemption still exempted: %+v", ev)
	}
}

func TestEvaluateAllowAndDeny(t *testing.T) {
	arts := []Artifact{{Name: "api", Components: components(t)}}
	ev := Evaluate(release.ShapeLicenseGate{Mode: release.DeliveryEnforce, Allow: []string{"MIT", "AGPL-3.0"}}, arts, now)
	if len(ev.Blocking) != 1 || !strings.Contains(ev.Blocking[0], "psycopg2") {
		t.Errorf("allow list blocks %v", ev.Blocking)
	}
	ev = Evaluate(release.ShapeLicenseGate{Mode: release.DeliveryEnforce, Deny: []string{"LGPL-3.0"}}, arts, now)
	if len(ev.Blocking) != 1 || !strings.Contains(ev.Blocking[0], "psycopg2") {
		t.Errorf("deny list blocks %v", ev.Blocking)
	}
}

// nestedSBOM nests an AGPL package under an MIT one (and a GPL one under
// that), a package under a manifest (`file`) component, and lists one
// package twice under the same bom-ref.
const nestedSBOM = `{"bomFormat":"CycloneDX","specVersion":"1.6","components":[
	{"type":"library","name":"permissive-parent","version":"1.0.0","licenses":[{"license":{"id":"MIT"}}],"components":[
		{"type":"library","name":"ghostscript-wrapper","version":"1.0.0","purl":"pkg:npm/ghostscript-wrapper@1.0.0","licenses":[{"license":{"id":"AGPL-3.0-only"}}],"components":[
			{"type":"library","name":"grandchild","version":"0.1.0","licenses":[{"expression":"GPL-3.0-only"}]}]}]},
	{"type":"file","name":"/package-lock.json","components":[
		{"type":"library","name":"left-pad","version":"1.3.0"}]},
	{"type":"library","name":"lodash","version":"4.17.21","bom-ref":"lodash","licenses":[{"license":{"id":"MIT"}}],"components":null},
	{"type":"library","name":"shared","version":"2.0.0","bom-ref":"shared","licenses":[{"license":{"id":"LGPL-3.0-or-later"}}],"components":[
		{"type":"library","name":"lodash","version":"4.17.21","bom-ref":"lodash","licenses":[{"license":{"id":"MIT"}}]},
		{"type":"library","name":"unref","version":"1.0.0"},
		{"type":"library","name":"unref","version":"1.0.0"}]}]}`

func names(cs []Component) string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Name+"="+strings.Join(c.Licenses, "+"))
	}
	return strings.Join(out, " ")
}

func TestParseCycloneDXReadsNestedComponents(t *testing.T) {
	cs, err := ParseCycloneDX([]byte(nestedSBOM))
	if err != nil {
		t.Fatal(err)
	}
	// Parents before their children; the file component's child is kept;
	// the repeated bom-ref "lodash" is read once; the two unreferenced
	// "unref" entries are both kept.
	want := "permissive-parent=MIT ghostscript-wrapper=AGPL-3.0-only grandchild=GPL-3.0-only left-pad= lodash=MIT shared=LGPL-3.0-or-later unref= unref="
	if got := names(cs); got != want {
		t.Fatalf("components = %s\nwant       %s", got, want)
	}
	j := Judge(cs, Policy{}, now)
	got := map[string]Action{}
	for _, f := range j.Findings {
		got[f.Component.Name] = f.Action
	}
	if got["ghostscript-wrapper"] != ActionBlock || got["grandchild"] != ActionWarn || j.Known != 5 || j.Unknown != 3 {
		t.Errorf("nested AGPL/GPL packages were not judged: %+v", j.Findings)
	}
}

// A repeated bom-ref that reads differently is not merged: a duplicate
// reference must never hide a license.
func TestParseCycloneDXKeepsSameBOMRefThatReadsDifferently(t *testing.T) {
	cs, err := ParseCycloneDX([]byte(`{"bomFormat":"CycloneDX","components":[
		{"type":"library","name":"a","bom-ref":"r","licenses":[{"license":{"id":"MIT"}}],"components":[
			{"type":"library","name":"a","bom-ref":"r","licenses":[{"license":{"id":"AGPL-3.0-only"}}]}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := names(cs); got != "a=MIT a=AGPL-3.0-only" {
		t.Fatalf("components = %s", got)
	}
}

func TestParseCycloneDXBoundsNestingDepth(t *testing.T) {
	nest := func(depth int) []byte {
		var b strings.Builder
		b.WriteString(`{"bomFormat":"CycloneDX","components":[`)
		for i := 0; i < depth; i++ {
			b.WriteString(`{"type":"library","name":"n","components":[`)
		}
		b.WriteString(strings.Repeat(`]}`, depth))
		b.WriteString(`]}`)
		return []byte(b.String())
	}
	cs, err := ParseCycloneDX(nest(1000))
	if err != nil || len(cs) != 1000 {
		t.Fatalf("1000 levels: %d components, err %v", len(cs), err)
	}
	if _, err := ParseCycloneDX(nest(200000)); err == nil {
		t.Fatal("a document nested 200000 levels deep was read")
	}
}

func TestParseCycloneDXRefusesMalformedNesting(t *testing.T) {
	if _, err := ParseCycloneDX([]byte(`{"bomFormat":"CycloneDX","components":[{"type":"library","name":"a","components":{"name":"b"}}]}`)); err == nil {
		t.Fatal("a component whose components are not an array was read")
	}
}
