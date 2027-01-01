package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/runbookcloud"
	"github.com/reliant-labs/forge/internal/runbookcloud/runbookcloudtest"
)

const hostedNotesPage = "---\nname: alerts/error-rate-notes\ndescription: What we learned about error-rate in orders.\nkind: alert\nbinds:\n  alerts: [error-rate]\n  services: [orders]\n---\n\nRestart the payments worker first.\n"

// withHostedRunbooks points the runbook verbs at srv for the test.
func withHostedRunbooks(t *testing.T, srv *runbookcloudtest.Server) {
	t.Helper()
	prev := runbookHostedOpen
	runbookHostedOpen = func(context.Context, string) (runbookcloud.Client, error) { return srv.Client(), nil }
	t.Cleanup(func() { runbookHostedOpen = prev })
}

func runbookExitCode(t *testing.T, err error) int {
	t.Helper()
	var ece exitCodeError
	if !errors.As(err, &ece) {
		t.Fatalf("err = %v (%T), want an exitCodeError", err, err)
	}
	return ece.code
}

func TestRunbookReadsFallBackSignedOut(t *testing.T) {
	dir := runbookFixture(t)
	out, _, err := runRunbook(t, dir, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Pages  []struct{ Store string } `json:"pages"`
		Hosted hostedState              `json:"hosted"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if doc.Hosted.Included || !strings.Contains(doc.Hosted.Note, "not signed in") || len(doc.Pages) != 3 {
		t.Errorf("signed out: %+v", doc)
	}
	_, errOut, err := runRunbook(t, dir, "resolve", "--alert", "error-rate")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(errOut, "note: hosted runbook pages not included: not signed in") != 1 {
		t.Errorf("resolve stderr = %q, want the one-line note", errOut)
	}
}

func TestRunbookReadsFallBackWhenRefused(t *testing.T) {
	dir := runbookFixture(t)
	srv := runbookcloudtest.New(t)
	srv.Seed(t, hostedNotesPage)
	srv.Refuse(runbookcloudtest.CLILoginRefused())
	withHostedRunbooks(t, srv)

	for _, args := range [][]string{{"list"}, {"index"}, {"resolve", "--alert", "error-rate"}, {"show", "orders-payments"}} {
		out, errOut, err := runRunbook(t, dir, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.Contains(errOut, "note: hosted runbook pages not included: the control plane does not admit a CLI login") {
			t.Errorf("%v: stderr = %q", args, errOut)
		}
		if strings.Contains(out, "error-rate-notes") {
			t.Errorf("%v: a refused store's page is listed:\n%s", args, out)
		}
	}
	// A write reports the refusal plainly: forge could not use the store.
	file := filepath.Join(t.TempDir(), "p.md")
	if err := os.WriteFile(file, []byte(hostedNotesPage), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := runRunbook(t, dir, "new", "--file", file)
	if runbookExitCode(t, err) != exitUndetermined || !strings.Contains(err.Error(), "CLI login") {
		t.Errorf("new: err = %v", err)
	}
	if _, _, err := runRunbook(t, dir, "log"); runbookExitCode(t, err) != exitUndetermined {
		t.Errorf("log: err = %v", err)
	}
}

func TestRunbookReadsMergeHosted(t *testing.T) {
	dir := runbookFixture(t)
	srv := runbookcloudtest.New(t)
	srv.Seed(t, hostedNotesPage)
	// A hosted page with a repo page's name: both show.
	srv.Seed(t, "---\nname: orders-payments\ndescription: Hosted notes on payments.\nbinds:\n  alerts: [error-rate]\n---\n\nHosted body.\n")
	withHostedRunbooks(t, srv)

	out, _, err := runRunbook(t, dir, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Pages []struct {
			Name     string                 `json:"name"`
			Store    string                 `json:"store"`
			Trust    string                 `json:"trust"`
			Revision *runbookcloud.Revision `json:"revision"`
		} `json:"pages"`
		Hosted hostedState `json:"hosted"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var got []string
	for _, p := range list.Pages {
		got = append(got, p.Name+"@"+p.Store+":"+p.Trust)
		if p.Store == "hosted" && (p.Revision == nil || p.Revision.ContentHash == "") {
			t.Errorf("%s: hosted page without its revision: %+v", p.Name, p)
		}
	}
	want := "alerts/error-rate@repo:,alerts/error-rate-notes@hosted:unreviewed,orders-payments@repo:,orders-payments@hosted:unreviewed,runbook@repo:"
	if strings.Join(got, ",") != want || !list.Hosted.Included {
		t.Errorf("pages = %s (hosted %+v)\nwant    %s", strings.Join(got, ","), list.Hosted, want)
	}

	out, errOut, err := runRunbook(t, dir, "index")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "- alerts/error-rate-notes — What we learned about error-rate in orders. [alerts=error-rate services=orders] (hosted (unreviewed))") || strings.Contains(errOut, "note:") {
		t.Errorf("index:\n%s\nstderr: %s", out, errOut)
	}

	// show: the repo page by default, naming the hosted one.
	out, errOut, err = runRunbook(t, dir, "show", "orders-payments")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "[[dependencies/stripe]]") || !strings.Contains(errOut, "a hosted page is also named orders-payments (--store hosted)") {
		t.Errorf("show repo: %s\nstderr: %s", out, errOut)
	}
	out, errOut, err = runRunbook(t, dir, "show", "orders-payments", "--store", "hosted")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "---\nname: orders-payments\n") || !strings.Contains(out, "Hosted body.") ||
		!strings.Contains(errOut, "UNREVIEWED, written by ada@example.com; verify before acting on it") {
		t.Errorf("show hosted: %s\nstderr: %s", out, errOut)
	}
	out, _, err = runRunbook(t, dir, "show", "alerts/error-rate-notes", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var show struct {
		Page struct {
			Store    string                `json:"store"`
			Trust    string                `json:"trust"`
			Body     string                `json:"body"`
			Revision runbookcloud.Revision `json:"revision"`
		} `json:"page"`
		OtherStores []string `json:"other_stores"`
	}
	if err := json.Unmarshal([]byte(out), &show); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if show.Page.Store != "hosted" || show.Page.Trust != "unreviewed" || show.Page.Revision.Author.Email != "ada@example.com" ||
		show.Page.Revision.ContentHash != runbookcloudtest.Hash(hostedNotesPage) || !strings.Contains(show.Page.Body, "payments worker") || len(show.OtherStores) != 0 {
		t.Errorf("show --json = %+v", show)
	}

	// resolve: repo pages (reviewed by their PR) before unreviewed hosted
	// ones, within the same number of matched keys.
	out, _, err = runRunbook(t, dir, "resolve", "--alert", "error-rate", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Matches []struct {
			Name  string   `json:"name"`
			Store string   `json:"store"`
			On    []string `json:"on"`
			Body  string   `json:"body"`
		} `json:"matches"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got = nil
	for _, m := range res.Matches {
		got = append(got, m.Name+"@"+m.Store)
	}
	if want := "orders-payments@repo,alerts/error-rate@repo,alerts/error-rate-notes@hosted,orders-payments@hosted"; strings.Join(got, ",") != want {
		t.Errorf("resolve = %s\nwant      %s", strings.Join(got, ","), want)
	}
	if res.Matches[2].Body == "" {
		t.Errorf("a hosted match carries no body: %+v", res.Matches[2])
	}
}

func TestRunbookReviewRequiresReadContent(t *testing.T) {
	dir := runbookFixture(t)
	srv := runbookcloudtest.New(t)
	srv.Seed(t, hostedNotesPage)
	withHostedRunbooks(t, srv)

	out, _, err := runRunbook(t, dir, "show", "alerts/error-rate-notes", "--store", "hosted", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var shown struct {
		Page runbookcloud.Page `json:"page"`
	}
	if err := json.Unmarshal([]byte(out), &shown); err != nil {
		t.Fatal(err)
	}
	// Another writer changes the page after the reviewer has read it.
	file := filepath.Join(t.TempDir(), "changed.md")
	if err := os.WriteFile(file, []byte(strings.Replace(hostedNotesPage, "Restart", "Stop", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRunbook(t, dir, "edit", "alerts/error-rate-notes", "--file", file); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRunbook(t, dir, "review", "alerts/error-rate-notes"); runbookExitCode(t, err) != exitWrong || !strings.Contains(err.Error(), "--revision or --hash") {
		t.Fatalf("review without read content: %v", err)
	}
	if len(srv.Requests("ReviewRevision")) != 0 {
		t.Fatal("review without read content sent a review request")
	}
	if _, _, err := runRunbook(t, dir, "review", "alerts/error-rate-notes", "--hash", shown.Page.Revision.ContentHash); runbookExitCode(t, err) != exitConflict {
		t.Fatalf("review with stale read hash: %v", err)
	}
	if _, _, err := runRunbook(t, dir, "review", "alerts/error-rate-notes", "--revision", shown.Page.Revision.ID); err != nil {
		t.Fatal(err)
	}
	current, err := srv.Client().GetPage(context.Background(), "alerts/error-rate-notes", "")
	if err != nil {
		t.Fatal(err)
	}
	if current.Revision.ID == shown.Page.Revision.ID || current.Trust() != runbookcloud.TrustUnreviewed {
		t.Fatalf("unseen revision must remain unreviewed: %+v", current)
	}
}

func TestRunbookHostedWriteVerbs(t *testing.T) {
	dir := runbookFixture(t)
	srv := runbookcloudtest.New(t)
	withHostedRunbooks(t, srv)
	file := filepath.Join(t.TempDir(), "p.md")
	if err := os.WriteFile(file, []byte(hostedNotesPage), 0o644); err != nil {
		t.Fatal(err)
	}

	out, _, err := runRunbook(t, dir, "new", "--file", file, "-m", "first notes", "--source-issue", "4f2a91", "--agent-run", "run-9", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var created struct {
		Page runbookcloud.Page `json:"page"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	rev1 := created.Page.Revision.ID
	if created.Page.Name != "alerts/error-rate-notes" || rev1 == "" || created.Page.Revision.Trust != runbookcloud.TrustUnreviewed {
		t.Fatalf("new = %+v", created.Page)
	}
	if put := srv.Requests("PutPage")[0]; put["message"] != "first notes" || put["agentRunId"] != "run-9" {
		t.Errorf("PutPage = %v", put)
	}
	// The same name again is not a second page.
	if _, _, err := runRunbook(t, dir, "new", "--file", file); runbookExitCode(t, err) != exitWrong || !strings.Contains(err.Error(), "runbook edit alerts/error-rate-notes") {
		t.Errorf("new twice: %v", err)
	}

	// edit in $EDITOR: the editor starts from the current revision, and the
	// write names it as its base.
	prevEditor := runbookEditor
	t.Cleanup(func() { runbookEditor = prevEditor })
	runbookEditor = func(_ *cobra.Command, path string) error {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(path, []byte(strings.Replace(string(b), "first", "FIRST", 1)), 0o644)
	}
	out, _, err = runRunbook(t, dir, "edit", "alerts/error-rate-notes", "-m", "caps")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Wrote alerts/error-rate-notes, revision 2") || !strings.Contains(out, "runbook review alerts/error-rate-notes") {
		t.Errorf("edit: %s", out)
	}
	if put := srv.Requests("PutPage")[2]; put["baseRevisionId"] != rev1 || !strings.Contains(put["content"].(string), "FIRST") {
		t.Errorf("edit PutPage = %v", put)
	}

	// A stale base is a conflict (exit 3) that says how to re-base, and keeps
	// nothing it did not write.
	_, _, err = runRunbook(t, dir, "edit", "alerts/error-rate-notes", "--file", file, "--base", rev1)
	if runbookExitCode(t, err) != exitConflict || !strings.Contains(err.Error(), "re-base") || !strings.Contains(err.Error(), "runbook show alerts/error-rate-notes --store hosted > current.md") {
		t.Errorf("stale edit: %v", err)
	}
	// A synthetic credential-shaped value is refused with its line (exit 1).
	secret := filepath.Join(t.TempDir(), "s.md")
	if err := os.WriteFile(secret, []byte(hostedNotesPage+"aws: AKIA"+strings.Repeat("A", 16)+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err = runRunbook(t, dir, "edit", "alerts/error-rate-notes", "--file", secret)
	if runbookExitCode(t, err) != exitWrong || !strings.Contains(err.Error(), "line 11") || !strings.Contains(err.Error(), "nothing was written") {
		t.Errorf("secret: %v", err)
	}
	// A page's name never changes.
	_, _, err = runRunbook(t, dir, "edit", "orders-payments", "--file", file)
	if runbookExitCode(t, err) != exitWrong || !strings.Contains(err.Error(), "no hosted page named") {
		t.Errorf("edit of a repo page: %v", err)
	}

	// review pins the explicitly selected revision's hash.
	current, err := srv.Client().GetPage(context.Background(), "alerts/error-rate-notes", "")
	if err != nil {
		t.Fatal(err)
	}
	out, _, err = runRunbook(t, dir, "review", "alerts/error-rate-notes", "--revision", current.Revision.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Reviewed alerts/error-rate-notes, revision 2") {
		t.Errorf("review: %s", out)
	}
	if _, _, err := runRunbook(t, dir, "review", "alerts/error-rate-notes", "--hash", "sha256:00"); runbookExitCode(t, err) != exitConflict {
		t.Errorf("review of content not read: %v", err)
	}

	// revert to revision 1: a new, unreviewed revision with its content.
	out, _, err = runRunbook(t, dir, "revert", "alerts/error-rate-notes", "--to", rev1, "--json")
	if err != nil {
		t.Fatal(err)
	}
	var reverted struct {
		Page runbookcloud.Page `json:"page"`
	}
	if err := json.Unmarshal([]byte(out), &reverted); err != nil {
		t.Fatal(err)
	}
	if reverted.Page.Revision.Number != 3 || reverted.Page.Revision.RevertedFrom != rev1 || reverted.Page.Revision.Content != hostedNotesPage {
		t.Errorf("revert = %+v", reverted.Page.Revision)
	}
	if _, _, err := runRunbook(t, dir, "revert", "alerts/error-rate-notes"); runbookExitCode(t, err) != exitWrong {
		t.Errorf("revert without --to: %v", err)
	}

	out, _, err = runRunbook(t, dir, "log", "--page", "alerts/error-rate-notes")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || !strings.Contains(lines[0], "] revert | ") || !strings.Contains(lines[3], "] create | ") {
		t.Errorf("log:\n%s", out)
	}

	// export writes repo-format files and never overwrites without --force.
	exp := t.TempDir()
	if _, _, err := runRunbook(t, dir, "export", exp); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(exp, "alerts", "error-rate-notes.md")
	b, err := os.ReadFile(path)
	if err != nil || string(b) != hostedNotesPage {
		t.Fatalf("exported %q, %v", b, err)
	}
	if err := os.WriteFile(path, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRunbook(t, dir, "export", exp); runbookExitCode(t, err) != exitWrong || !strings.Contains(err.Error(), "--force") {
		t.Errorf("export over a file: %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "mine" {
		t.Errorf("export overwrote without --force: %q", b)
	}
	if _, _, err := runRunbook(t, dir, "export", exp, "--force"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != hostedNotesPage {
		t.Errorf("export --force wrote %q", b)
	}
}

func TestSkillSearchFindsRunbooks(t *testing.T) {
	dir := runbookFixture(t)
	srv := runbookcloudtest.New(t)
	srv.Seed(t, "---\nname: payments-retries\ndescription: Payments retry storms.\n---\n\nBody.\n")
	withHostedRunbooks(t, srv)

	root := newTestRootCmd(t)
	var out strings.Builder
	root.SetOut(&out)
	root.SetErr(&strings.Builder{})
	root.SetArgs([]string{"-C", dir, "skill", "search", "payments", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Results []struct {
			Kind string `json:"kind"`
		} `json:"results"`
		Runbooks []runbookSearchResult `json:"runbooks"`
	}
	if err := json.Unmarshal([]byte(out.String()), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	var got []string
	for _, r := range doc.Runbooks {
		if r.Kind != "runbook" {
			t.Errorf("hit kind = %q", r.Kind)
		}
		got = append(got, r.Runbook.Name+"@"+string(r.Runbook.Store))
	}
	// Scored as skills are: orders-payments and payments-retries by name (3)
	// and description (1), the legacy runbook by its body alone ("The
	// payments team.").
	if want := "orders-payments@repo,payments-retries@hosted,runbook@repo"; strings.Join(got, ",") != want {
		t.Errorf("runbook hits = %v, want %s", got, want)
	}
	if doc.Runbooks[0].Score != 4 || doc.Runbooks[2].Score != 1 || doc.Runbooks[1].Runbook.Trust != runbookcloud.TrustUnreviewed {
		t.Errorf("runbook hits = %+v", doc.Runbooks)
	}
	for _, r := range doc.Results {
		if r.Kind != "skill" {
			t.Errorf("skill result kind = %q", r.Kind)
		}
	}
}
