package runbookcloud_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/runbookcloud"
	"github.com/reliant-labs/forge/internal/runbookcloud/runbookcloudtest"
	"github.com/reliant-labs/forge/pkg/runbook"
)

const pageV1 = "---\nname: alerts/error-rate-notes\ndescription: What we learned about error-rate in orders.\nkind: alert\nbinds:\n  alerts: [error-rate]\n  services: [orders]\n  envs: [prod]\n---\n\nRestart the payments worker first.\n"

func TestClientWriteReviewRevert(t *testing.T) {
	ctx := context.Background()
	srv := runbookcloudtest.New(t)
	c := srv.Client()

	created, warnings, err := c.PutPage(ctx, runbookcloud.PutRequest{Content: pageV1, Message: "first notes",
		Sources: runbookcloud.Sources{IssueIDs: []string{"4f2a91"}}, AgentRunID: "run-9"})
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v", warnings)
	}
	if created.Name != "alerts/error-rate-notes" || created.Kind != runbook.KindAlert || created.Trust() != runbookcloud.TrustUnreviewed ||
		created.Revision.Number != 1 || created.Revision.ContentHash != runbookcloudtest.Hash(pageV1) {
		t.Fatalf("created = %+v", created)
	}
	put := srv.Requests("PutPage")[0]
	if put["agentRunId"] != "run-9" || put["projectId"] != runbookcloudtest.Project || put["baseRevisionId"] != nil {
		t.Errorf("PutPage request = %v", put)
	}
	if src, _ := put["sources"].(map[string]any); src == nil || src["issueIds"].([]any)[0] != "4f2a91" {
		t.Errorf("sources = %v", put["sources"])
	}

	// A stale base writes nothing and says so by reason.
	v2 := strings.Replace(pageV1, "first", "second", 1)
	edited, _, err := c.PutPage(ctx, runbookcloud.PutRequest{Content: v2, BaseRevisionID: created.Revision.ID})
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = c.PutPage(ctx, runbookcloud.PutRequest{Content: v2, BaseRevisionID: created.Revision.ID})
	if !runbookcloud.HasReason(err, runbookcloud.ReasonRevisionConflict) || runbookcloud.Classify(err) != runbookcloud.ClassConflict {
		t.Fatalf("stale base: err = %v", err)
	}
	if !strings.Contains(runbookcloud.ServerMessage(err), edited.Revision.ID) {
		t.Errorf("conflict message %q does not name the current revision", runbookcloud.ServerMessage(err))
	}

	// Review pins the hash; a wrong one is refused.
	if _, _, err := c.ReviewRevision(ctx, edited.Revision.ID, "sha256:0000"); !runbookcloud.HasReason(err, runbookcloud.ReasonHashMismatch) {
		t.Fatalf("wrong hash: err = %v", err)
	}
	reviewedPage, rev, err := c.ReviewRevision(ctx, edited.Revision.ID, edited.Revision.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if rev.Trust != runbookcloud.TrustReviewed || rev.Review == nil || rev.Review.ReviewerEmail != "ada@example.com" || reviewedPage.Trust() != runbookcloud.TrustReviewed {
		t.Errorf("reviewed = %+v / %+v", rev, reviewedPage)
	}

	// Revert to revision 1 is a new revision restoring its content.
	reverted, err := c.RevertPage(ctx, created.Name, created.Revision.ID, edited.Revision.ID, "back")
	if err != nil {
		t.Fatal(err)
	}
	if reverted.Revision.Number != 3 || reverted.Revision.RevertedFrom != created.Revision.ID || reverted.Revision.Content != pageV1 {
		t.Errorf("reverted = %+v", reverted.Revision)
	}

	revs, err := c.ListRevisions(ctx, created.Name, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(revs) != 3 || revs[0].Number != 3 || revs[0].Content != "" || revs[2].Sources.IssueIDs[0] != "4f2a91" {
		t.Errorf("revisions = %+v", revs)
	}

	log, err := c.ListLog(ctx, "", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(log) != 2 || log[0].Op != "revert" || !strings.Contains(log[0].Line, "| alerts/error-rate-notes") {
		t.Errorf("log = %+v", log)
	}
}

func TestClientReads(t *testing.T) {
	ctx := context.Background()
	srv := runbookcloudtest.New(t)
	srv.Seed(t, pageV1)
	srv.Seed(t, "---\nname: postgres-failover\ndescription: Failing over the primary.\n---\n\nSteps.\n")
	c := srv.Client()

	pages, err := c.ListPages(ctx, runbookcloud.ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0].Name != "alerts/error-rate-notes" || pages[0].Revision.Content != "" || pages[1].Kind != runbook.KindPage {
		t.Fatalf("pages = %+v", pages)
	}
	if got := pages[0].Binds; strings.Join(got.Alerts, ",") != "error-rate" || strings.Join(got.Envs, ",") != "prod" {
		t.Errorf("binds = %+v", got)
	}
	alerts, err := c.ListPages(ctx, runbookcloud.ListOptions{Kind: runbook.KindAlert})
	if err != nil || len(alerts) != 1 {
		t.Fatalf("kind=alert: %v %+v", err, alerts)
	}
	if srv.Requests("ListPages")[1]["kind"] != "RUNBOOK_KIND_ALERT" {
		t.Errorf("kind filter sent as %v", srv.Requests("ListPages")[1]["kind"])
	}

	got, err := c.GetPage(ctx, "alerts/error-rate-notes", "")
	if err != nil {
		t.Fatal(err)
	}
	if rp := got.RunbookPage(); rp.Store != runbook.StoreHosted || !strings.Contains(rp.Body, "payments worker") {
		t.Errorf("runbook page = %+v", rp)
	}
	if _, err := c.GetPage(ctx, "nope", ""); !runbookcloud.IsNotFound(err) || runbookcloud.Classify(err) != runbookcloud.ClassWrong {
		t.Errorf("missing page: err = %v", err)
	}

	res, err := c.ResolvePages(ctx, runbook.Query{Alert: "error-rate", Service: "orders", Env: "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || strings.Join(res[0].Matched, ",") != "alert,service" || res[0].Page.Revision.Content == "" {
		t.Errorf("resolved = %+v", res)
	}
	if r := srv.Requests("ResolvePages")[0]; r["issue"] != nil || r["env"] != "prod" {
		t.Errorf("resolve request = %v", r)
	}
}

func TestClientRefusals(t *testing.T) {
	ctx := context.Background()
	srv := runbookcloudtest.New(t)
	c := srv.Client()

	// Construct a synthetic credential-shaped value, not a real credential.
	_, _, err := c.PutPage(ctx, runbookcloud.PutRequest{Content: pageV1 + "key: AKIA" + strings.Repeat("A", 16) + "\n"})
	if !runbookcloud.HasReason(err, runbookcloud.ReasonSecret) || runbookcloud.Classify(err) != runbookcloud.ClassWrong ||
		!strings.Contains(runbookcloud.ServerMessage(err), "line 12") {
		t.Errorf("secret: err = %v (%q)", err, runbookcloud.ServerMessage(err))
	}

	srv.Refuse(runbookcloudtest.CLILoginRefused())
	_, err = c.ListPages(ctx, runbookcloud.ListOptions{})
	if runbookcloud.Classify(err) != runbookcloud.ClassUnavailable || !strings.Contains(runbookcloud.Why(err), "CLI login") {
		t.Errorf("CLI login: class %v, why %q", runbookcloud.Classify(err), runbookcloud.Why(err))
	}

	srv.Refuse(&runbookcloudtest.Refusal{Status: http.StatusNotFound})
	_, err = c.ListPages(ctx, runbookcloud.ListOptions{})
	if runbookcloud.Classify(err) != runbookcloud.ClassUnavailable || !strings.Contains(runbookcloud.Why(err), "does not serve") {
		t.Errorf("unserved: class %v, why %q", runbookcloud.Classify(err), runbookcloud.Why(err))
	}

	if why := runbookcloud.Why(errors.Join(cloud.ErrNoCredential)); !strings.HasPrefix(why, "not signed in") {
		t.Errorf("no credential: why %q", why)
	}
}

func TestClientArchivePage(t *testing.T) {
	ctx := context.Background()
	srv := runbookcloudtest.New(t)
	c := srv.Client()
	srv.Seed(t, pageV1)

	archived, err := c.ArchivePage(ctx, "alerts/error-rate-notes", "promoted to docs/runbooks/alerts/error-rate-notes.md")
	if err != nil {
		t.Fatal(err)
	}
	if archived.ArchivedAt == nil || archived.ArchiveNote != "promoted to docs/runbooks/alerts/error-rate-notes.md" {
		t.Fatalf("archived = %+v", archived)
	}
	if req := srv.Requests("ArchivePage")[0]; req["note"] != archived.ArchiveNote || req["projectId"] != runbookcloudtest.Project {
		t.Errorf("ArchivePage request = %v", req)
	}
	if pages, err := c.ListPages(ctx, runbookcloud.ListOptions{}); err != nil || len(pages) != 0 {
		t.Errorf("an archived page is still listed: %v, %v", pages, err)
	}
	if _, err := c.ArchivePage(ctx, "alerts/error-rate-notes", ""); !runbookcloud.IsNotFound(err) {
		t.Errorf("archiving twice: err = %v, want not found", err)
	}
}
