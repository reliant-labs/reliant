package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/obsbackend"
	"github.com/reliant-labs/forge/internal/runbookcloud/runbookcloudtest"
	"github.com/reliant-labs/forge/pkg/runbook"
)

const hostedReviewedPage = "---\nname: alerts/error-rate-reviewed\ndescription: Reviewed notes on error-rate.\nkind: alert\nbinds:\n  alerts: [error-rate]\n---\n\nCheck the payments adapter.\n"

// seedHostedRunbooks seeds srv with an unreviewed page (alerts/error-rate-notes)
// and a reviewed one (alerts/error-rate-reviewed), both bound to error-rate.
func seedHostedRunbooks(t *testing.T, srv *runbookcloudtest.Server) {
	t.Helper()
	srv.Seed(t, hostedNotesPage)
	rev := srv.Seed(t, hostedReviewedPage)
	if _, _, err := srv.Client().ReviewRevision(context.Background(), rev, runbookcloudtest.Hash(hostedReviewedPage)); err != nil {
		t.Fatal(err)
	}
}

func runbookLine(r obsRunbookDoc) string {
	return fmt.Sprintf("%s %s %q %s %s", r.Name, r.Store, r.Path, strings.Join(r.On, ","), r.Trust)
}

// The obs verbs' resolver lists the checkout's repo pages, then the project's
// hosted pages: reviewed before unreviewed, each with its trust, and an
// unreviewed one marked in text.
func TestCheckoutRunbooksMergesHosted(t *testing.T) {
	dir := runbookFixture(t)
	t.Chdir(dir)
	srv := runbookcloudtest.New(t)
	seedHostedRunbooks(t, srv)
	withHostedRunbooks(t, srv)

	var errOut bytes.Buffer
	got := checkoutRunbooks()(context.Background(), &errOut, runbook.Query{Alert: "error-rate", Env: "prod"})
	var lines []string
	for _, r := range got {
		lines = append(lines, runbookLine(r))
	}
	want := []string{
		`orders-payments repo "docs/runbooks/orders-payments.md" alert `,
		`alerts/error-rate repo "docs/runbooks/alerts/error-rate_gen.md" alert `,
		`alerts/error-rate-reviewed hosted "" alert reviewed`,
		`alerts/error-rate-notes hosted "" alert unreviewed`,
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("runbooks =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
	if strings.Contains(errOut.String(), "hosted runbook pages not included") {
		t.Errorf("a served store got the fallback note: %q", errOut.String())
	}
	if reqs := srv.Requests("ResolvePages"); len(reqs) != 1 || reqs[0]["projectId"] != runbookcloudtest.Project || reqs[0]["alert"] != "error-rate" || reqs[0]["env"] != "prod" {
		t.Errorf("ResolvePages requests = %v", reqs)
	}

	// The JSON entry gains trust for a hosted page only; the rest of the
	// contract is unchanged.
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var docs []map[string]any
	if err := json.Unmarshal(raw, &docs); err != nil {
		t.Fatal(err)
	}
	for _, d := range docs {
		for _, k := range []string{"name", "description", "store", "path", "on"} {
			if _, ok := d[k]; !ok {
				t.Errorf("runbook entry lacks %q: %v", k, d)
			}
		}
		if _, ok := d["trust"]; ok != (d["store"] == "hosted") {
			t.Errorf("trust on %v", d)
		}
	}

	var text bytes.Buffer
	renderRunbooks(&text, got)
	for _, want := range []string{
		"  alerts/error-rate-reviewed  hosted\n    Reviewed notes on error-rate.\n",
		"  alerts/error-rate-notes  hosted (unreviewed)\n    What we learned about error-rate in orders.\n",
		"  orders-payments  docs/runbooks/orders-payments.md\n",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("text lacks %q:\n%s", want, text.String())
		}
	}
}

// A hosted page sharing a repo page's name is its own entry in an issue's
// runbooks, found by the issue's service.
func TestIssueRunbooksKeepsBothStores(t *testing.T) {
	dir := runbookFixture(t)
	t.Chdir(dir)
	srv := runbookcloudtest.New(t)
	srv.Seed(t, "---\nname: orders-payments\ndescription: Hosted notes on payments.\nbinds:\n  services: [orders]\n---\n\nHosted body.\n")
	withHostedRunbooks(t, srv)

	got := issueRunbooks(context.Background(), checkoutRunbooks(), io.Discard, obsbackend.Issue{ID: "ISS-1", Fingerprint: "4f2a91c0ffee", Service: "orders"}, "prod")
	var lines []string
	for _, r := range got {
		lines = append(lines, runbookLine(r))
	}
	want := []string{
		`orders-payments repo "docs/runbooks/orders-payments.md" service `,
		`orders-payments hosted "" service unreviewed`,
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("runbooks =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

// Signed out, refused, or on a control plane without RunbooksService, the
// obs verbs list the repo pages alone, with one note however many queries a
// run resolves, and stop asking the store after it fails once.
func TestCheckoutRunbooksFallBack(t *testing.T) {
	for _, tc := range []struct {
		name   string
		refuse *runbookcloudtest.Refusal // nil: signed out (TestMain's seam)
		note   string
	}{
		{"signed out", nil, "not signed in"},
		{"refused", runbookcloudtest.CLILoginRefused(), "does not admit a CLI login"},
		{"no RunbooksService", &runbookcloudtest.Refusal{Status: http.StatusNotFound}, "does not serve hosted runbooks"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := runbookFixture(t)
			t.Chdir(dir)
			srv := runbookcloudtest.New(t)
			seedHostedRunbooks(t, srv)
			if tc.refuse != nil {
				srv.Refuse(tc.refuse)
				withHostedRunbooks(t, srv)
			}
			resolve := checkoutRunbooks()
			var errOut bytes.Buffer
			for range 3 {
				got := resolve(context.Background(), &errOut, runbook.Query{Alert: "error-rate", Env: "prod"})
				if len(got) != 2 || got[0].Store != runbook.StoreRepo || got[1].Store != runbook.StoreRepo {
					t.Fatalf("runbooks = %+v, want the two repo pages", got)
				}
			}
			if n := strings.Count(errOut.String(), "note: hosted runbook pages not included: "); n != 1 || !strings.Contains(errOut.String(), tc.note) {
				t.Errorf("stderr = %q, want one note saying %q", errOut.String(), tc.note)
			}
			if n := len(srv.Requests("ResolvePages")); n > 1 {
				t.Errorf("the failed store was asked %d times", n)
			}
		})
	}
}

// `forge obs alerts check` lists a firing rule's hosted pages after its repo
// pages, marking an unreviewed one.
func TestObsAlertsCheckShowsHostedRunbooks(t *testing.T) {
	dir := runbookFixture(t)
	t.Chdir(dir)
	srv := runbookcloudtest.New(t)
	seedHostedRunbooks(t, srv)
	withHostedRunbooks(t, srv)

	var seen []string
	var out bytes.Buffer
	_ = runObsAlertsCheck(context.Background(), &out, io.Discard, obsAlertsCheckOpts{env: "prod", maxRows: 200}, fakeLoader(checkAlerts()), fakeRunner(t, &seen))
	want := "    runbook orders-payments  docs/runbooks/orders-payments.md\n" +
		"    runbook alerts/error-rate  docs/runbooks/alerts/error-rate_gen.md\n" +
		"    runbook alerts/error-rate-reviewed  hosted\n" +
		"    runbook alerts/error-rate-notes  hosted (unreviewed)\n"
	if !strings.Contains(out.String(), want) {
		t.Errorf("text lacks the firing rule's runbooks:\n%s\nwant\n%s", out.String(), want)
	}
}
