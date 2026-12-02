package runlimit_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/errreason"
	"github.com/reliant-labs/reliant/internal/runlimit"
	"github.com/reliant-labs/reliant/internal/store"
)

var t0 = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

// serviceAccount is a request authenticated by service-account key tok-1 of
// org-1, bound the way the API binds one.
func serviceAccount() context.Context {
	return (&auth.Verified{
		Claims:    &auth.JWTClaims{Sub: "svc-user", Credential: auth.CredentialAccessToken, ServiceAccount: true},
		Principal: &fat.Principal{TokenID: "tok-1", OrgID: "org-1", ActingUserID: "svc-user", Scopes: fat.SetOf(fat.ScopeReliantAPI)},
	}).Bind(context.Background())
}

// personalToken is a person's own access token: a machine credential, but no
// service account.
func personalToken() context.Context {
	return (&auth.Verified{
		Claims:    &auth.JWTClaims{Sub: "person", Credential: auth.CredentialAccessToken},
		Principal: &fat.Principal{TokenID: "tok-person", OrgID: "org-1", ActingUserID: "person", Scopes: fat.SetOf(fat.ScopeReliantAPI)},
	}).Bind(context.Background())
}

func session() context.Context {
	return (&auth.Verified{Claims: &auth.JWTClaims{Sub: "person", Credential: auth.CredentialSession}}).Bind(context.Background())
}

func newLimiter(st *runlimit.MockStore, limits store.RunStartLimits) *runlimit.Limiter {
	return runlimit.New(runlimit.Deps{
		Store: st, Limits: limits,
		Now:   func() time.Time { return t0 },
		NewID: func() string { return "adm-1" },
	})
}

func TestAdmit_PeopleAreNeverLimitedOrCounted(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]context.Context{
		"session":        session(),
		"personal token": personalToken(),
		"no caller":      context.Background(),
	} {
		st := &runlimit.MockStore{} // every method unset: a call is an error
		adm, err := newLimiter(st, store.RunStartLimits{}).Admit(ctx)
		if err != nil || adm != nil {
			t.Fatalf("%s: Admit = %v, %v; want nil, nil", name, adm, err)
		}
		if n := len(st.AdmitRunStartCalls()); n != 0 {
			t.Fatalf("%s: %d store reads, want none", name, n)
		}
		// A nil admission's methods do nothing.
		if err := adm.Bind(ctx, "run-1"); err != nil {
			t.Fatalf("%s: Bind: %v", name, err)
		}
		if err := adm.Release(ctx); err != nil {
			t.Fatalf("%s: Release: %v", name, err)
		}
	}
}

func TestAdmit_ServiceAccountIsCountedByKeyAndOrg(t *testing.T) {
	t.Parallel()
	st := &runlimit.MockStore{
		AdmitRunStartFunc: func(context.Context, store.RunStartAdmitArgs) (store.RunStartAdmission, error) {
			return store.RunStartAdmission{Admitted: true}, nil
		},
		BindRunStartFunc:    func(context.Context, string, string) error { return nil },
		ReleaseRunStartFunc: func(context.Context, string) error { return nil },
	}
	ctx := serviceAccount()
	adm, err := newLimiter(st, store.RunStartLimits{KeyStartsPerMinute: 7}).Admit(ctx)
	if err != nil || adm == nil {
		t.Fatalf("Admit = %v, %v; want an admission", adm, err)
	}
	calls := st.AdmitRunStartCalls()
	if len(calls) != 1 {
		t.Fatalf("%d admissions, want 1", len(calls))
	}
	got := calls[0].A
	want := store.RunStartAdmitArgs{
		ID: "adm-1", OrgID: "org-1", TokenID: "tok-1", Now: t0, InFlight: runlimit.InFlight,
		// A zero config field is the built-in default.
		Defaults: store.RunStartLimits{
			KeyStartsPerMinute: 7,
			KeyMaxActiveRuns:   runlimit.Default.KeyMaxActiveRuns,
			OrgStartsPerMinute: runlimit.Default.OrgStartsPerMinute,
			OrgMaxActiveRuns:   runlimit.Default.OrgMaxActiveRuns,
		},
	}
	if got != want {
		t.Fatalf("admitted with %+v, want %+v", got, want)
	}

	if err := adm.Bind(ctx, "run-9"); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	if b := st.BindRunStartCalls(); len(b) != 1 || b[0].ID != "adm-1" || b[0].RunID != "run-9" {
		t.Fatalf("Bind calls = %+v", b)
	}
	if err := adm.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if r := st.ReleaseRunStartCalls(); len(r) != 1 || r[0].ID != "adm-1" {
		t.Fatalf("Release calls = %+v", r)
	}
}

// wantLimited checks a refusal is RESOURCE_EXHAUSTED, reason rate_limited,
// with the wait in Retry-After and in a RetryInfo detail.
func wantLimited(t *testing.T, err error, wantSecs string, wantDelay time.Duration) {
	t.Helper()
	ce := svcerr.ToConnect(err)
	if ce == nil || ce.Code() != connect.CodeResourceExhausted {
		t.Fatalf("err = %v, want RESOURCE_EXHAUSTED", err)
	}
	if got := ce.Meta().Get(svcerr.ReasonHeader); got != errreason.RateLimited {
		t.Fatalf("reason = %q, want %q", got, errreason.RateLimited)
	}
	if got := ce.Meta().Get(errreason.RetryAfterHeader); got != wantSecs {
		t.Fatalf("Retry-After = %q, want %q", got, wantSecs)
	}
	var info *errdetails.RetryInfo
	for _, d := range ce.Details() {
		v, derr := d.Value()
		if derr != nil {
			t.Fatalf("detail: %v", derr)
		}
		if ri, ok := v.(*errdetails.RetryInfo); ok {
			info = ri
		}
	}
	if info == nil || info.GetRetryDelay().AsDuration() != wantDelay {
		t.Fatalf("RetryInfo = %v, want a retry delay of %s", info, wantDelay)
	}
}

func TestAdmit_OverARateLimitWaitsForTheWindow(t *testing.T) {
	t.Parallel()
	st := &runlimit.MockStore{
		AdmitRunStartFunc: func(context.Context, store.RunStartAdmitArgs) (store.RunStartAdmission, error) {
			return store.RunStartAdmission{Exceeded: store.RunStartLimitKeyRate, Limit: 20, RetryAt: t0.Add(12500 * time.Millisecond)}, nil
		},
	}
	adm, err := newLimiter(st, store.RunStartLimits{}).Admit(serviceAccount())
	if adm != nil {
		t.Fatalf("a refused start got an admission")
	}
	// 12.5s rounds up to whole seconds.
	wantLimited(t, err, "13", 13*time.Second)
}

func TestAdmit_OverAnActiveRunLimitSuggestsAPollingInterval(t *testing.T) {
	t.Parallel()
	st := &runlimit.MockStore{
		AdmitRunStartFunc: func(context.Context, store.RunStartAdmitArgs) (store.RunStartAdmission, error) {
			return store.RunStartAdmission{Exceeded: store.RunStartLimitOrgActive, Limit: 25}, nil
		},
	}
	_, err := newLimiter(st, store.RunStartLimits{}).Admit(serviceAccount())
	wantLimited(t, err, "30", 30*time.Second)
}

func TestLimitedError_NeverAsksForLessThanASecond(t *testing.T) {
	t.Parallel()
	wantLimited(t, runlimit.LimitedError(store.RunStartLimitOrgRate, 60, -time.Second), "1", time.Second)
}

func TestAdmit_AStoreFailureRefusesTheStart(t *testing.T) {
	t.Parallel()
	st := &runlimit.MockStore{
		AdmitRunStartFunc: func(context.Context, store.RunStartAdmitArgs) (store.RunStartAdmission, error) {
			return store.RunStartAdmission{}, errors.New("database is down")
		},
	}
	adm, err := newLimiter(st, store.RunStartLimits{}).Admit(serviceAccount())
	if adm != nil || connect.CodeOf(svcerr.ToConnect(err)) != connect.CodeInternal {
		t.Fatalf("Admit = %v, %v; want INTERNAL and no admission", adm, err)
	}
}
