package cli

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// healthListStub is a control plane with 7 promotions (p7 newest, its deploy
// failed) that records which promotions a health verdict was asked for. failAt
// is a promotion whose lookup is refused.
func healthListStub(failAt string) (*cloudStub, *[]string) {
	at := func(min int) string { return relNow.Add(-time.Duration(min) * time.Minute).Format(time.RFC3339) }
	stub, asked := newCloudStub(), &[]string{}
	stub.respond["controlplane.v1.DeployService/ListPromotions"] = func(map[string]any) (any, error) {
		var ps []map[string]any
		for i := 7; i >= 1; i-- {
			ps = append(ps, map[string]any{"id": fmt.Sprintf("p%d", i), "releaseVersion": fmt.Sprintf("v%d", i), "createdAt": at(80 - 10*i), "promotedByActor": "ci"})
		}
		return map[string]any{"promotions": ps}, nil
	}
	stub.respond["controlplane.v1.DeployService/ListConvergences"] = func(map[string]any) (any, error) {
		return map[string]any{"convergences": []map[string]any{{"id": "c7", "promotionId": "p7", "state": "failed", "observedAt": at(5)}}}, nil
	}
	stub.respond["controlplane.v1.ObservabilityService/GetReleaseHealth"] = func(req map[string]any) (any, error) {
		id, _ := req["promotionId"].(string)
		*asked = append(*asked, id)
		if id == failAt {
			return nil, errors.New("the read limit is used up")
		}
		return map[string]any{"verdict": "RELEASE_VERDICT_PASS", "afterComplete": true}, nil
	}
	return stub, asked
}

// healthRows is "<promotion>:<health_lookup>:<verdict>" per promotion row,
// newest first. A failed deploy has no verdict of its own, so it must carry
// neither field.
func healthRows(t *testing.T, doc map[string]any) string {
	t.Helper()
	var rows []string
	for _, raw := range doc["entries"].([]any) {
		e := raw.(map[string]any)
		lookup, _ := e["health_lookup"].(string)
		h, _ := e["health"].(map[string]any)
		verdict, _ := h["verdict"].(string)
		if e["kind"] == "failed_deploy" {
			if lookup != "" || verdict != "" {
				t.Errorf("a failed deploy row carries health: %v", e)
			}
			continue
		}
		rows = append(rows, fmt.Sprintf("%v:%s:%s", e["promotion_id"], lookup, verdict))
	}
	return strings.Join(rows, " ")
}

func TestEnvReleasesListHealth_ExplicitOptOut(t *testing.T) {
	stub, asked := healthListStub("")
	out, err := runReleases(t, cloudDeps(stub), "list", "prod", "--json", "--health=false")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeDoc(t, out)
	if got, want := healthRows(t, doc), "p7:not_read: p6:not_read: p5:not_read: p4:not_read: p3:not_read: p2:not_read: p1:not_read:"; got != want {
		t.Errorf("rows = %s\nwant   %s", got, want)
	}
	if doc["schema"] != "forge.env.releases.list/v1" || doc["warnings"] != nil {
		t.Errorf("schema = %v, warnings = %v; not asking is no failure", doc["schema"], doc["warnings"])
	}

	out, err = runReleases(t, cloudDeps(stub), "list", "prod", "--health=false")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(out, "  not read\n"); n != 7 {
		t.Errorf("%d rows say \"not read\", want the 7 promotions:\n%s", n, out)
	}
	if !strings.Contains(out, "health was not read: --health reads it for the newest 5 promotions\n") {
		t.Errorf("the table does not name the flag:\n%s", out)
	}
	if len(*asked) != 0 {
		t.Errorf("a list nobody asked health of looked up %v", *asked)
	}
}

func TestEnvReleasesListHealth_DefaultReadsTheNewestFive(t *testing.T) {
	stub, asked := healthListStub("")
	out, err := runReleases(t, cloudDeps(stub), "list", "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(*asked, " "); got != "p7 p6 p5 p4 p3" {
		t.Errorf("looked up %q, want the newest five once each", got)
	}
	if got, want := healthRows(t, decodeDoc(t, out)), "p7:read:pass p6:read:pass p5:read:pass p4:read:pass p3:read:pass p2:not_read: p1:not_read:"; got != want {
		t.Errorf("rows = %s\nwant   %s", got, want)
	}

	out, err = runReleases(t, cloudDeps(stub), "list", "prod")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "  pass\n") != 5 || strings.Count(out, "  not read\n") != 2 {
		t.Errorf("want 5 verdicts and 2 rows not read:\n%s", out)
	}
	if !strings.Contains(out, "health was read for the newest 5 promotions only") || strings.Contains(out, "health was not read") {
		t.Errorf("the note must say which rows were read:\n%s", out)
	}
}

func TestEnvReleasesListHealth_AFailedLookupIsNotAnUnreadRow(t *testing.T) {
	stub, asked := healthListStub("p5")
	out, err := runReleases(t, cloudDeps(stub), "list", "prod", "--json", "--health")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeDoc(t, out)
	if got := strings.Join(*asked, " "); got != "p7 p6 p5" {
		t.Errorf("looked up %q, want to stop at the first refusal", got)
	}
	if got, want := healthRows(t, doc), "p7:read:pass p6:read:pass p5:failed: p4:not_read: p3:not_read: p2:not_read: p1:not_read:"; got != want {
		t.Errorf("rows = %s\nwant   %s", got, want)
	}
	if w := fmt.Sprint(doc["warnings"]); !strings.Contains(w, "no health verdicts: ") || !strings.Contains(w, "the read limit is used up") {
		t.Errorf("warnings = %s, want the refusal's reason", w)
	}

	out, err = runReleases(t, cloudDeps(stub), "list", "prod", "--health")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(out, "  lookup failed\n") != 1 || strings.Count(out, "  not read\n") != 4 {
		t.Errorf("want 1 failed lookup and 4 rows not read:\n%s", out)
	}
}

// Field projection preserves default lookups; an explicit opt-out wins even
// when the projection names health.
func TestEnvReleasesListHealth_FieldsAndOptOut(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		want int
	}{
		{"the verdict", []string{"--json", "--fields", "entries.version,entries.health.verdict"}, 5},
		{"the whole health object", []string{"--json", "--fields", "entries.health"}, 5},
		{"all entries", []string{"--json", "--fields", "entries"}, 5},
		{"opt out with health selected", []string{"--json", "--health=false", "--fields", "entries.health"}, 0},
		{"opt out with other fields", []string{"--json", "--health=false", "--fields", "entries.version,entries.rollout.status"}, 0},
		{"opt out with lookup selected", []string{"--json", "--health=false", "--fields", "entries.health_lookup"}, 0},
		{"opt out with all entries", []string{"--json", "--health=false", "--fields", "entries"}, 0},
		{"the table", []string{"--fields", "entries.health"}, 5},
		{"opt out table", []string{"--health=false", "--fields", "entries.health"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stub, asked := healthListStub("")
			out, err := runReleases(t, cloudDeps(stub), append([]string{"list", "prod"}, tc.args...)...)
			if err != nil {
				t.Fatal(err)
			}
			if len(*asked) != tc.want {
				t.Errorf("%d lookups, want %d", len(*asked), tc.want)
			}
			if n := strings.Count(out, `"verdict": "pass"`) + strings.Count(out, "  pass\n"); n != tc.want {
				t.Errorf("%d verdicts, want %d:\n%s", n, tc.want, out)
			}
		})
	}
}

func TestEnvReleasesListHealth_AMachineLedgerHasNone(t *testing.T) {
	deps, _ := localDeps(t)
	out, err := runReleases(t, deps, "list", "prod", "--json", "--health", "--since", "30d")
	if err != nil {
		t.Fatal(err)
	}
	doc := decodeDoc(t, out)
	if got := healthRows(t, doc); strings.Count(got, ":not_read:") != 4 {
		t.Errorf("rows = %s, want 4 promotions not read", got)
	}
	if w := fmt.Sprint(doc["warnings"]); !strings.Contains(w, "ledger is on this machine") {
		t.Errorf("warnings = %s, want why --health read nothing", w)
	}
	out, err = runReleases(t, deps, "list", "prod", "--since", "30d")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "--health") {
		t.Errorf("a machine ledger's table offers a flag that reads nothing there:\n%s", out)
	}
}

func TestHostedReleasesListHealth_DefaultAndOptOut(t *testing.T) {
	at := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	const proc = "ObservabilityService/GetReleaseHealth"
	for _, tc := range []struct {
		name string
		args map[string]any
		want int
		row  string
	}{
		{"by default", map[string]any{}, 1, "p1:read:pass"},
		{"with health", map[string]any{"health": true}, 1, "p1:read:pass"},
		{"opt out", map[string]any{"health": false}, 0, "p1:not_read:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cs, cp := covAHosted(t, map[string]string{
				"DeployService/ListEnvironments": covAEnvsReply,
				"DeployService/ListPromotions":   `{"promotions":[{"id":"p1","releaseVersion":"v1","createdAt":"` + at + `"}]}`,
				"DeployService/ListReleases":     `{"releases":[]}`,
				"DeployService/ListConvergences": `{"convergences":[]}`,
				"DeployService/GetTenant":        `{"tenant":{"orgId":"org-1"}}`,
				"ActivityService/ListActivity":   `{"events":[]}`,
				proc:                             `{"verdict":"RELEASE_VERDICT_PASS","afterComplete":true}`,
			}, nil)
			args := map[string]any{"project": "shop", "env": "prod"}
			for k, v := range tc.args {
				args[k] = v
			}
			text, isErr := callMCP(t, cs, "releases_list", args)
			if isErr {
				t.Fatalf("releases_list: %s", text)
			}
			if got := healthRows(t, decodeDoc(t, text)); got != tc.row {
				t.Errorf("rows = %s, want %s", got, tc.row)
			}
			if n := cp.called(proc); n != tc.want {
				t.Errorf("%d lookups, want %d", n, tc.want)
			}
		})
	}
}
