// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/cmd/reliant/cliconn/cliconntest"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/orgfunding"
)

var updateProvidersGolden = flag.Bool("update-providers-golden", false,
	"rewrite testdata/providers/*.golden from the current output")

// checkProvidersGolden compares got with testdata/providers/<name>.
// Regenerate with: go test ./cmd/reliant/usercmd -run TestProviders -update-providers-golden
func checkProvidersGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "providers", name)
	if *updateProvidersGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading %s (regenerate with -update-providers-golden): %v", path, err)
	}
	if got != string(want) {
		t.Errorf("%s differs (regenerate with -update-providers-golden)\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

// --- fakes ---------------------------------------------------------------

type fakeProviderAccounts struct {
	reliantv1connect.UnimplementedProviderAccountServiceHandler
	accounts []*reliantv1.ProviderAccount
}

func (f *fakeProviderAccounts) ListProviderAccounts(context.Context, *connect.Request[reliantv1.ListProviderAccountsRequest]) (*connect.Response[reliantv1.ListProviderAccountsResponse], error) {
	return connect.NewResponse(&reliantv1.ListProviderAccountsResponse{Accounts: f.accounts}), nil
}

// fakeOrgProviderAccounts refuses the CLI login as the server does on managed
// Reliant (person_required), unless asPerson.
type fakeOrgProviderAccounts struct {
	reliantv1connect.UnimplementedOrgProviderAccountServiceHandler
	asPerson bool
	keys     []*reliantv1.OrgProviderAccount
}

func (f *fakeOrgProviderAccounts) ListOrgProviderAccounts(context.Context, *connect.Request[reliantv1.ListOrgProviderAccountsRequest]) (*connect.Response[reliantv1.ListOrgProviderAccountsResponse], error) {
	if !f.asPerson {
		return nil, svcerr.ToConnect(svcerr.WithReason(svcerr.PermissionDenied("only a person signed in to the app can list an organization's AI accounts"), "person_required"))
	}
	return connect.NewResponse(&reliantv1.ListOrgProviderAccountsResponse{Accounts: f.keys}), nil
}

type fakeSettings struct {
	reliantv1connect.UnimplementedSettingsServiceHandler
	values map[string]string
}

func (f *fakeSettings) GetSetting(_ context.Context, req *connect.Request[reliantv1.GetSettingRequest]) (*connect.Response[reliantv1.GetSettingResponse], error) {
	v, ok := f.values[req.Msg.GetKey()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	return connect.NewResponse(&reliantv1.GetSettingResponse{Setting: &reliantv1.Setting{Key: req.Msg.GetKey(), Value: v}}), nil
}

type providersHarness struct {
	accounts *fakeProviderAccounts
	org      *fakeOrgProviderAccounts
	settings *fakeSettings
}

func newProvidersHarness(t *testing.T) *providersHarness {
	t.Helper()
	cliconntest.Isolate(t)
	h := &providersHarness{
		accounts: &fakeProviderAccounts{},
		org:      &fakeOrgProviderAccounts{},
		settings: &fakeSettings{values: map[string]string{}},
	}
	mux := http.NewServeMux()
	p1, h1 := reliantv1connect.NewProviderAccountServiceHandler(h.accounts)
	mux.Handle(p1, h1)
	p2, h2 := reliantv1connect.NewOrgProviderAccountServiceHandler(h.org)
	mux.Handle(p2, h2)
	p3, h3 := reliantv1connect.NewSettingsServiceHandler(h.settings)
	mux.Handle(p3, h3)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cliconntest.LoginFor(t, srv.URL, "rlat_FAKE_login_fixture_not_a_credential")
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	return h
}

func (h *providersHarness) run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	return execute(t, args...)
}

func sampleAccounts() []*reliantv1.ProviderAccount {
	return []*reliantv1.ProviderAccount{
		{Id: "a1", Provider: "claude", Label: "alice@example.com", PlanDisplay: strp("Max 20×"),
			Status: reliantv1.ProviderAccountStatus_PROVIDER_ACCOUNT_STATUS_AVAILABLE, Funding: reliantv1.ProviderAccountFunding_PROVIDER_ACCOUNT_FUNDING_PERSONAL},
		{Id: "a2", Provider: "anthropic", Label: "anthropic key …a1b2",
			Status: reliantv1.ProviderAccountStatus_PROVIDER_ACCOUNT_STATUS_PAUSED},
		{Id: "a3", Provider: "claude", Label: "alice@acme.com", PlanDisplay: strp("Team"),
			Status: reliantv1.ProviderAccountStatus_PROVIDER_ACCOUNT_STATUS_LIMITED, LimitedUntil: strp("2026-11-13T15:40:00Z"),
			Funding: reliantv1.ProviderAccountFunding_PROVIDER_ACCOUNT_FUNDING_ORG_SEAT, FundingOrgId: strp("org-acme")},
		{Id: "a4", Provider: "reliant", Label: "Reliant",
			Status:  reliantv1.ProviderAccountStatus_PROVIDER_ACCOUNT_STATUS_AVAILABLE,
			Funding: reliantv1.ProviderAccountFunding_PROVIDER_ACCOUNT_FUNDING_ORG_WALLET, FundingOrgId: strp("org-acme")},
	}
}

func strp(s string) *string { return &s }

// --- providers list ------------------------------------------------------

func TestProvidersListGroupsAccountsByWhoPays(t *testing.T) {
	h := newProvidersHarness(t)
	h.accounts.accounts = sampleAccounts()
	stdout, stderr, err := h.run(t, "providers", "list")
	if err != nil {
		t.Fatalf("providers list: %v (stderr %s)", err, stderr)
	}
	checkProvidersGolden(t, "list.golden", stdout)
}

// From the CLI the org's own keys are refused (person_required): the list says
// where to see them, and the person's choices for the org are read and shown.
func TestProvidersListOrgFromTheCLI(t *testing.T) {
	h := newProvidersHarness(t)
	h.accounts.accounts = sampleAccounts()
	h.settings.values[orgfunding.SettingKey] = `{"org-acme":{"order":"org_first","on_org_limit":"wait"}}`
	stdout, stderr, err := h.run(t, "providers", "list", "--org", "org-acme")
	if err != nil {
		t.Fatalf("providers list --org: %v (stderr %s)", err, stderr)
	}
	checkProvidersGolden(t, "list_org_cli.golden", stdout)
}

// Where the server does take the credential as a person (a self-host shared
// key), the org's keys are listed, without their key.
func TestProvidersListOrgAsAPerson(t *testing.T) {
	h := newProvidersHarness(t)
	h.org.asPerson = true
	h.org.keys = []*reliantv1.OrgProviderAccount{{Account: &reliantv1.ProviderAccount{
		Id: "k1", Provider: "anthropic", Label: "Acme prod", Status: reliantv1.ProviderAccountStatus_PROVIDER_ACCOUNT_STATUS_AVAILABLE,
		Funding: reliantv1.ProviderAccountFunding_PROVIDER_ACCOUNT_FUNDING_ORG_KEY, FundingOrgId: strp("org-acme"),
	}}}
	h.settings.values[orgfunding.SettingKey] = `{"org-acme":{"order":"org_only"}}`
	stdout, stderr, err := h.run(t, "providers", "list", "--org", "org-acme")
	if err != nil {
		t.Fatalf("providers list --org: %v (stderr %s)", err, stderr)
	}
	checkProvidersGolden(t, "list_org_person.golden", stdout)
}

func TestProvidersListJSON(t *testing.T) {
	h := newProvidersHarness(t)
	h.accounts.accounts = sampleAccounts()[2:3]
	stdout, stderr, err := h.run(t, "providers", "list", "--org", "org-acme", "--json")
	if err != nil {
		t.Fatalf("providers list --json: %v (stderr %s)", err, stderr)
	}
	checkProvidersGolden(t, "list_org.json.golden", stdout)
}
