package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// runbookFixture is a project with a generated page, a team page, the legacy
// docs/runbook.md and one broken page.
func runbookFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"forge.yaml":                             "name: shop\n",
		"docs/runbooks/README.md":                "# Conventions\n",
		"docs/runbooks/alerts/error-rate_gen.md": "---\nname: alerts/error-rate\ndescription: ServiceErrorRateHigh — errors.\nkind: alert\nbinds:\n  alerts: [error-rate, ServiceErrorRateHigh]\nlinks: [services/orders]\n---\n\n# ServiceErrorRateHigh\n",
		"docs/runbooks/orders-payments.md":       "---\nname: orders-payments\ndescription: Payments timeouts in orders.\nbinds:\n  alerts: [error-rate]\n  services: [orders]\n  envs: [prod]\n---\n\nCheck [[dependencies/stripe]] first.\n",
		"docs/runbooks/broken.md":                "---\nname: Broken\n---\n",
		"docs/runbook.md":                        "# Runbook — shop\n\n## Ownership\n\nThe payments team.\n",
	}
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runRunbook(t *testing.T, dir string, args ...string) (string, string, error) {
	t.Helper()
	root := newTestRootCmd(t)
	var out, errOut strings.Builder
	root.SetOut(&out)
	root.SetErr(&errOut)
	root.SetArgs(append([]string{"-C", dir, "runbook"}, args...))
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestRunbookListAndIndex(t *testing.T) {
	dir := runbookFixture(t)
	out, _, err := runRunbook(t, dir, "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Pages []struct {
			Name      string   `json:"name"`
			Store     string   `json:"store"`
			Path      string   `json:"path"`
			Generated bool     `json:"generated"`
			Legacy    bool     `json:"legacy"`
			Links     []string `json:"links"`
		} `json:"pages"`
		Problems []struct {
			Path string `json:"path"`
		} `json:"problems"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var names []string
	for _, p := range doc.Pages {
		names = append(names, p.Name)
		if p.Store != "repo" {
			t.Errorf("%s: store %q", p.Name, p.Store)
		}
	}
	if got, want := strings.Join(names, ","), "alerts/error-rate,orders-payments,runbook"; got != want {
		t.Errorf("pages = %s, want %s", got, want)
	}
	if !doc.Pages[0].Generated || !doc.Pages[2].Legacy || doc.Pages[2].Path != "docs/runbook.md" {
		t.Errorf("pages = %+v", doc.Pages)
	}
	if got := strings.Join(doc.Pages[1].Links, ","); got != "dependencies/stripe" {
		t.Errorf("orders-payments links %q: body [[links]] are listed", got)
	}
	if len(doc.Problems) != 1 || doc.Problems[0].Path != "docs/runbooks/broken.md" {
		t.Errorf("problems = %+v", doc.Problems)
	}

	out, errOut, err := runRunbook(t, dir, "list", "--kind", "alert")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "alerts/error-rate") || strings.Contains(out, "orders-payments") {
		t.Errorf("list --kind alert:\n%s", out)
	}
	if !strings.Contains(errOut, "docs/runbooks/broken.md") {
		t.Errorf("the broken page is not named on stderr: %q", errOut)
	}
	if _, _, err := runRunbook(t, dir, "list", "--kind", "wiki"); err == nil {
		t.Error("list --kind wiki was accepted")
	}

	out, _, err = runRunbook(t, dir, "index")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## Alerts\n", "- alerts/error-rate — ServiceErrorRateHigh — errors. [alerts=error-rate,ServiceErrorRateHigh]", "## Pages\n", "- orders-payments — Payments timeouts in orders. [alerts=error-rate services=orders envs=prod]"} {
		if !strings.Contains(out, want) {
			t.Errorf("index does not contain %q:\n%s", want, out)
		}
	}
	out, _, err = runRunbook(t, dir, "index", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var idx struct {
		Groups []struct {
			Kind  string            `json:"kind"`
			Pages []json.RawMessage `json:"pages"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(out), &idx); err != nil {
		t.Fatal(err)
	}
	if len(idx.Groups) != 2 || idx.Groups[0].Kind != "alert" || idx.Groups[1].Kind != "page" || len(idx.Groups[1].Pages) != 2 {
		t.Errorf("index groups = %+v", idx.Groups)
	}
}

func TestRunbookShow(t *testing.T) {
	dir := runbookFixture(t)
	out, _, err := runRunbook(t, dir, "show", "orders-payments")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "---\nname: orders-payments\n") || !strings.Contains(out, "[[dependencies/stripe]]") {
		t.Errorf("show prints the file:\n%s", out)
	}
	out, _, err = runRunbook(t, dir, "show", "runbook", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Page struct {
			Name   string `json:"name"`
			Kind   string `json:"kind"`
			Legacy bool   `json:"legacy"`
			Body   string `json:"body"`
		} `json:"page"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Page.Name != "runbook" || doc.Page.Kind != "page" || !doc.Page.Legacy || !strings.Contains(doc.Page.Body, "The payments team.") {
		t.Errorf("show runbook --json = %+v", doc.Page)
	}
	if _, _, err := runRunbook(t, dir, "show", "nope"); err == nil || !strings.Contains(err.Error(), "runbook list") {
		t.Errorf("show of a missing page: %v", err)
	}
}

func TestRunbookResolve(t *testing.T) {
	dir := runbookFixture(t)
	out, _, err := runRunbook(t, dir, "resolve", "--alert", "error-rate", "--service", "orders", "--env", "prod", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Query   map[string]string `json:"query"`
		Matches []struct {
			Name  string   `json:"name"`
			Store string   `json:"store"`
			On    []string `json:"on"`
		} `json:"matches"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Query["env"] != "prod" || len(doc.Matches) != 2 || doc.Matches[0].Name != "orders-payments" || strings.Join(doc.Matches[0].On, ",") != "alert,service" || doc.Matches[1].Name != "alerts/error-rate" {
		t.Errorf("resolve = %s", out)
	}

	out, _, err = runRunbook(t, dir, "resolve", "--alert", "ServiceErrorRateHigh", "--env", "staging")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "alerts/error-rate") || strings.Contains(out, "orders-payments") {
		t.Errorf("resolve --env staging:\n%s", out)
	}
	out, _, err = runRunbook(t, dir, "resolve", "--service", "billing", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"matches": []`) {
		t.Errorf("an empty resolve is not an empty array:\n%s", out)
	}
	if _, _, err := runRunbook(t, dir, "resolve", "--env", "prod"); err == nil {
		t.Error("resolve with only --env was accepted")
	}
}

func TestRunbookAdopt(t *testing.T) {
	dir := runbookFixture(t)
	out, _, err := runRunbook(t, dir, "adopt", "--dry-run", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var res struct {
		Written []struct {
			Name string `json:"name"`
			Path string `json:"path"`
		} `json:"written"`
		DryRun bool `json:"dry_run"`
	}
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || len(res.Written) != 1 || res.Written[0].Path != "docs/runbooks/ownership.md" {
		t.Errorf("adopt --dry-run = %s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs/runbooks/ownership.md")); !os.IsNotExist(err) {
		t.Fatal("--dry-run wrote a file")
	}
	out, _, err = runRunbook(t, dir, "adopt")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Wrote docs/runbooks/ownership.md") || !strings.Contains(out, "docs/runbook.md is unchanged") {
		t.Errorf("adopt:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, "docs/runbook.md")); err != nil {
		t.Errorf("adopt removed docs/runbook.md: %v", err)
	}
	out, _, err = runRunbook(t, dir, "show", "ownership")
	if err != nil || !strings.Contains(out, "The payments team.") {
		t.Errorf("the adopted page: %v\n%s", err, out)
	}

	if err := os.Remove(filepath.Join(dir, "docs/runbook.md")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runRunbook(t, dir, "adopt"); err == nil || !strings.Contains(err.Error(), "no docs/runbook.md") {
		t.Errorf("adopt with no docs/runbook.md: %v", err)
	}
}

// The verbs read a repo that is not a forge project: forge is usable piece by
// piece.
func TestRunbookOutsideAForgeProject(t *testing.T) {
	dir := runbookFixture(t)
	if err := os.Remove(filepath.Join(dir, "forge.yaml")); err != nil {
		t.Fatal(err)
	}
	out, _, err := runRunbook(t, dir, "resolve", "--alert", "error-rate")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "alerts/error-rate") {
		t.Errorf("resolve outside a forge project:\n%s", out)
	}
}
