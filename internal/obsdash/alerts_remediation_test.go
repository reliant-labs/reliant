package obsdash

import (
	"strings"
	"testing"
)

func TestGoldenRemediationAlertSQL(t *testing.T) {
	rules, _, err := ResolveEnvAlertDefaultsFor(AlertInput{Remediation: true, RemediationClusters: []string{"cluster-a", "cluster-b"}}, "prod", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range rules {
		b.WriteString("-- " + r.Alert + " (" + r.ID + ") severity=" + r.Labels["severity"] + " for=" + r.For + " interval=" + r.Interval + "\n")
		b.WriteString(r.Expr + "\n\n")
	}
	if len(rules) != 3 {
		t.Fatalf("%d rules, want the three remediation defaults", len(rules))
	}
	golden(t, "alert-defaults-remediation.sql", []byte(b.String()))
}

// Without a declared policy the defaults are not resolved and the catalog
// does not list them, so every existing project's generated file is unchanged.
func TestRemediationDefaultsNeedTheEnvsPolicy(t *testing.T) {
	rules, _, err := ResolveEnvAlertDefaultsFor(AlertInput{}, "prod", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(rules) != 0 {
		t.Errorf("rules without a policy: %+v", rules)
	}
	for _, d := range AlertDefaults(AlertInput{Project: "shop", Services: []AlertService{{Name: "a", RPCService: "a.v1.A"}}}).Defaults {
		if strings.HasPrefix(d.ID, "ml-remediation-") {
			t.Errorf("the catalog lists %s", d.ID)
		}
	}
}
