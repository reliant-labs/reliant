package tools

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/automationpolicy"
	"github.com/reliant-labs/reliant/internal/ctxkeys"
	"github.com/reliant-labs/reliant/internal/daemon"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rctx"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

const testEnvID = "7b0c5a0e-3f0d-4b7a-9a43-1d1c2f3e4a5b"

type fakeSecretCatalog struct {
	found []SecretUseCandidate
	err   error
	calls int
}

func (f *fakeSecretCatalog) FindSecrets(_ context.Context, userID string, q SecretUseQuery) ([]SecretUseCandidate, error) {
	f.calls++
	if userID != "owner" {
		return nil, errors.New("wrong user")
	}
	return f.found, f.err
}

type fakeSecretMachines struct {
	machine  SecretExecMachine
	prepErr  error
	prep     secretexec.PrepareResponse
	prepares []secretexec.PrepareRequest
	runs     []*daemon.RunCommandRequest
	result   *daemon.CommandResult
}

func (f *fakeSecretMachines) RunMachine(context.Context, string) (SecretExecMachine, error) {
	return f.machine, nil
}

func (f *fakeSecretMachines) Prepare(_ context.Context, _ string, daemonID string, req secretexec.PrepareRequest) (secretexec.PrepareResponse, error) {
	f.prepares = append(f.prepares, req)
	if f.prepErr != nil {
		return secretexec.PrepareResponse{}, f.prepErr
	}
	out := f.prep
	out.ArgvSHA256 = secretexec.ArgvDigest(req.Argv)
	if req.Keygen {
		out.ExecID = "exec-1"
		out.RecipientPublicKey = "cHVibGljLWtleQ=="
	}
	return out, nil
}

// fakeRunDaemon is the tool's daemon client: only RunCommand is reached.
type fakeRunDaemon struct {
	daemon.Client
	f *fakeSecretMachines
}

func (d fakeRunDaemon) RunCommand(_ context.Context, req *daemon.RunCommandRequest) (*daemon.CommandResult, error) {
	d.f.runs = append(d.f.runs, req)
	return d.f.result, nil
}

type fakeSecretResolver struct {
	tickets []secretexec.TicketInput
	res     secretexec.Resolution
	err     error
}

func (f *fakeSecretResolver) Resolve(_ context.Context, t secretexec.TicketInput) (secretexec.Resolution, error) {
	f.tickets = append(f.tickets, t)
	return f.res, f.err
}

type secretUseFixture struct {
	catalog  *fakeSecretCatalog
	machines *fakeSecretMachines
	resolver *fakeSecretResolver
	tool     Tool
}

func newSecretUseFixture() *secretUseFixture {
	f := &secretUseFixture{
		catalog: &fakeSecretCatalog{found: []SecretUseCandidate{
			{OrgID: "org-1", OrgName: "Reliant", Project: "reliant", Environment: "prod", EnvironmentID: testEnvID, Name: "CLOUDFLARE_API_TOKEN", Protected: true, IsSet: true, Version: 7, Exec: SecretExecAllowed},
			{OrgID: "org-1", OrgName: "Reliant", Project: "reliant", Environment: "staging", EnvironmentID: "other-env", Name: "CLOUDFLARE_API_TOKEN", IsSet: true, Version: 2, Exec: SecretExecAllowed},
		}},
		machines: &fakeSecretMachines{
			machine: SecretExecMachine{DaemonID: "daemon-1", Name: "laptop", SecretExec: true},
			prep: secretexec.PrepareResponse{
				Files:        []secretexec.PreparedFile{{ArgvIndex: 0, Path: "/src/reliant/scripts/downloads-cdn.sh", SHA256: "aaaa"}},
				ScriptSHA256: "digest-a", InCheckout: true, Head: "abc123", Dirty: true, Diff: "+echo hi",
			},
			result: &daemon.CommandResult{ExitCode: 0, Combined: "applied 3 rules\nAuthorization: Bearer [secret:CLOUDFLARE_API_TOKEN]\n"},
		},
		resolver: &fakeSecretResolver{res: secretexec.Resolution{ExecID: "cp-audit-1", Values: []secretexec.ResolvedVar{
			{Ref: secretexec.SecretRef{Environment: testEnvID, Name: "CLOUDFLARE_API_TOKEN"}, EnvironmentID: testEnvID, Version: 7, Protected: true, Sealed: "c2VhbGVk"},
		}}},
	}
	f.tool = NewRunWithSecretsTool(triggerCallerStore{chat: &db.Chat{ID: "chat", UserID: "owner"}}, f.catalog, f.machines, f.resolver)
	return f
}

const secretUseInput = `{"argv":["scripts/downloads-cdn.sh","--apply"],"working_dir":"/src/reliant","secrets":{"CLOUDFLARE_API_TOKEN":"reliant/prod/CLOUDFLARE_API_TOKEN"},"destinations":["api.cloudflare.com"],"reason":"Apply the downloads CDN cache rules the owner asked for"}`

func secretUseCtx(exec automationpolicy.Execution) *rctx.ToolContext {
	ctx := machineToolCtx(exec)
	ctx.Context = context.WithValue(ctx.Context, ctxkeys.ToolCallContextKey, &ctxkeys.ToolCallContext{CurrentToolCallID: "call"})
	return ctx
}

func (f *secretUseFixture) prepare(t *testing.T, input string, unattended bool) (ActivationPreview, bool, error) {
	t.Helper()
	call := ToolCall{ID: "call", Name: ToolRunWithSecrets, Input: input}
	return f.tool.(AutomationApprovalTool).PrepareAutomation(secretUseCtx(automationpolicy.Execution{}), call, unattended)
}

func (f *secretUseFixture) run(t *testing.T, input string, exec automationpolicy.Execution) ToolResponse {
	t.Helper()
	ctx := secretUseCtx(exec).WithDaemon(fakeRunDaemon{f: f.machines})
	resp, err := f.tool.Run(ctx, ToolCall{ID: "call", Name: ToolRunWithSecrets, Input: input})
	require.NoError(t, err)
	return resp
}

func approvedExec(hash string) automationpolicy.Execution {
	return automationpolicy.Execution{Approvals: map[string]string{"call": hash}, ApprovalIDs: map[string]string{"call": "approval-1"}}
}

// A valid call raises a secret_use card naming everything it would do, and
// its body carries every field for a client that knows no typed payload.
func TestRunWithSecretsRaisesACard(t *testing.T) {
	f := newSecretUseFixture()
	preview, ask, err := f.prepare(t, secretUseInput, false)
	require.NoError(t, err)
	require.True(t, ask)
	require.True(t, preview.CardRequired)
	require.Equal(t, PreviewKindSecretUse, preview.Kind)
	require.NotNil(t, preview.SecretUse)
	require.Equal(t, secretUseHash(*preview.SecretUse), preview.Hash)
	require.Equal(t, []string{"org-1"}, preview.Orgs, "the secret's org's approval floor applies too")
	require.Equal(t, []secretexec.PrepareRequest{{Argv: []string{"scripts/downloads-cdn.sh", "--apply"}, WorkingDir: "/src/reliant"}}, f.machines.prepares,
		"the preview asks the machine for digests, never for a key")

	card := preview.SecretUse
	require.Equal(t, []core.SecretUseRef{{EnvVar: "CLOUDFLARE_API_TOKEN", OrgName: "Reliant", Project: "reliant", Environment: "prod", EnvironmentID: testEnvID, Name: "CLOUDFLARE_API_TOKEN", Version: 7, Protected: true}}, card.Secrets)
	require.Equal(t, "daemon-1", card.DaemonID)
	require.Equal(t, "none", card.Credentials, "credentials default to none")
	require.Equal(t, secretexec.ArgvDigest(card.Argv), card.ArgvSHA256)

	require.True(t, strings.HasPrefix(preview.Title, "Run a command on laptop with 1 stored secret?\nCommand: scripts/downloads-cdn.sh --apply\n"), preview.Title)
	require.Contains(t, preview.Title, "Secret: CLOUDFLARE_API_TOKEN = reliant/prod/CLOUDFLARE_API_TOKEN (v7, protected environment")
	require.Contains(t, preview.Title, "Destinations: api.cloudflare.com (declared, not enforced)")
	require.Contains(t, preview.Title, "\n\nTechnical details\nOperation: run_with_secrets\n")
	for _, want := range []string{
		"scripts/downloads-cdn.sh --apply", "reliant/prod/CLOUDFLARE_API_TOKEN", "version 7", "**protected**",
		"laptop", "daemon-1", "/src/reliant", "none (your other credentials", "api.cloudflare.com (declared, not enforced)",
		"Apply the downloads CDN cache rules", card.ArgvSHA256, "/src/reliant/scripts/downloads-cdn.sh", "aaaa",
		"digest-a", "abc123", "(uncommitted changes)", "+echo hi", secretUseWarning,
	} {
		require.Contains(t, preview.Body, want)
	}
}

// The hash covers every field the card shows: change any one and it is
// another card.
func TestRunWithSecretsHashBindsEveryField(t *testing.T) {
	f := newSecretUseFixture()
	preview, _, err := f.prepare(t, secretUseInput, false)
	require.NoError(t, err)
	base := *preview.SecretUse
	base.Files = append(base.Files, core.SecretUseFile{ArgvIndex: 1, Path: "/x", SHA256: "b"})
	baseHash := secretUseHash(base)

	var mutate func(v reflect.Value, path string)
	mutate = func(v reflect.Value, path string) {
		switch v.Kind() {
		case reflect.Struct:
			for i := 0; i < v.NumField(); i++ {
				mutate(v.Field(i), path+"."+v.Type().Field(i).Name)
			}
			return
		case reflect.Slice:
			if v.Type().Elem().Kind() == reflect.Struct {
				for i := 0; i < v.Len(); i++ {
					mutate(v.Index(i), path)
				}
				return
			}
		}
		orig := reflect.ValueOf(v.Interface())
		switch v.Kind() {
		case reflect.String:
			v.SetString(v.String() + "x")
		case reflect.Bool:
			v.SetBool(!v.Bool())
		case reflect.Int:
			v.SetInt(v.Int() + 1)
		case reflect.Uint32:
			v.SetUint(v.Uint() + 1)
		case reflect.Slice:
			v.Set(reflect.Append(v, reflect.ValueOf("x")))
		default:
			t.Fatalf("%s: a field of kind %s is not covered by this test", path, v.Kind())
		}
		require.NotEqual(t, baseHash, secretUseHash(base), "changing %s must change the card's hash", path)
		v.Set(orig)
		require.Equal(t, baseHash, secretUseHash(base), "restoring %s", path)
	}
	mutate(reflect.ValueOf(&base).Elem(), "SecretUse")
}

// An unattended run never raises a card, and never reaches the machine or
// the catalog; its execution refuses too.
func TestRunWithSecretsUnattendedNeverRaisesACard(t *testing.T) {
	f := newSecretUseFixture()
	preview, ask, err := f.prepare(t, secretUseInput, true)
	require.False(t, ask)
	require.Empty(t, preview.Hash)
	require.Error(t, err)
	require.Contains(t, ActivationRefusalReason(err), "unattended: run_with_secrets needs a person to approve each use")
	require.Zero(t, f.catalog.calls)
	require.Empty(t, f.machines.prepares)

	resp := f.run(t, secretUseInput, automationpolicy.Execution{Unattended: true, Approvals: map[string]string{"call": "anything"}})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "unattended: run_with_secrets needs a person to approve each use")
	require.Empty(t, f.resolver.tickets)
	require.Empty(t, f.machines.runs)
}

// A daemon that predates exec.secret_env is refused before anything is read
// or resolved, at the preview and again at execution.
func TestRunWithSecretsRefusesAnOldDaemonBeforeResolving(t *testing.T) {
	f := newSecretUseFixture()
	preview, _, err := f.prepare(t, secretUseInput, false)
	require.NoError(t, err)

	f.machines.machine.SecretExec = false
	f.catalog.calls = 0
	f.machines.prepares = nil
	_, ask, err := f.prepare(t, secretUseInput, false)
	require.False(t, ask)
	require.Contains(t, ActivationRefusalReason(err), "update this machine's daemon to use run_with_secrets: daemon daemon-1 predates exec.secret_env")

	resp := f.run(t, secretUseInput, approvedExec(preview.Hash))
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "update this machine's daemon to use run_with_secrets")
	require.Zero(t, f.catalog.calls, "nothing is read for an old daemon")
	require.Empty(t, f.machines.prepares)
	require.Empty(t, f.resolver.tickets)
	require.Empty(t, f.machines.runs)
}

// A script edited between the card and the run changes its digest: the run
// is refused before any ticket is minted or value resolved.
func TestRunWithSecretsRefusesAScriptChangedAfterApproval(t *testing.T) {
	f := newSecretUseFixture()
	preview, _, err := f.prepare(t, secretUseInput, false)
	require.NoError(t, err)

	f.machines.prep.Files[0].SHA256 = "bbbb"
	f.machines.prep.ScriptSHA256 = "digest-b"
	resp := f.run(t, secretUseInput, approvedExec(preview.Hash))
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "the script changed after approval?")
	require.Contains(t, resp.Content, "approve again")
	require.Empty(t, f.resolver.tickets)
	require.Empty(t, f.machines.runs)
}

// A secret the person may see but not use asks for an admin's grant, in one
// line; a deleted environment's or a self-run store's is refused.
func TestRunWithSecretsRefusalsNameTheFix(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*SecretUseCandidate)
		want   string
	}{
		{"needs grant", func(c *SecretUseCandidate) { c.Exec = SecretExecNeedsGrant }, "an org admin can grant secret:use on reliant/prod"},
		{"unsupported kind", func(c *SecretUseCandidate) { c.Exec = SecretExecUnsupportedKind }, "not in a hosted environment's store"},
		{"orphaned", func(c *SecretUseCandidate) { c.Orphaned = true }, "deleted environment"},
		{"not set", func(c *SecretUseCandidate) { c.IsSet = false }, "has no current value"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSecretUseFixture()
			tc.mutate(&f.catalog.found[0])
			_, ask, err := f.prepare(t, secretUseInput, false)
			require.False(t, ask)
			require.Contains(t, ActivationRefusalReason(err), tc.want)
			require.Empty(t, f.machines.prepares, "refused before the machine is asked")
		})
	}

	f := newSecretUseFixture()
	_, _, err := f.prepare(t, strings.Replace(secretUseInput, "reliant/prod/CLOUDFLARE_API_TOKEN", "reliant/dev/CLOUDFLARE_API_TOKEN", 1), false)
	require.Contains(t, ActivationRefusalReason(err), "no stored secret reliant/dev/CLOUDFLARE_API_TOKEN that you can use (did you mean reliant/prod/CLOUDFLARE_API_TOKEN, reliant/staging/CLOUDFLARE_API_TOKEN?)")

	f = newSecretUseFixture()
	dup := f.catalog.found[0]
	dup.OrgID, dup.OrgName, dup.EnvironmentID = "org-2", "Acme", "env-2"
	f.catalog.found = append(f.catalog.found, dup)
	_, _, err = f.prepare(t, secretUseInput, false)
	require.Contains(t, ActivationRefusalReason(err), "is ambiguous: it exists in orgs Acme, Reliant")
}

// Approved: the ticket binds the approval, the chat, the machine, the refs
// and the digests; the machine gets only sealed values; the result is the
// exit code, an injected line per secret and the masked output.
func TestRunWithSecretsRunsTheApprovedCommand(t *testing.T) {
	f := newSecretUseFixture()
	preview, _, err := f.prepare(t, secretUseInput, false)
	require.NoError(t, err)

	resp := f.run(t, secretUseInput, approvedExec(preview.Hash))
	require.False(t, resp.IsError, resp.Content)
	require.Equal(t, "exit code: 0\ninjected: CLOUDFLARE_API_TOKEN (reliant/prod, v7)\n\napplied 3 rules\nAuthorization: Bearer [secret:CLOUDFLARE_API_TOKEN]", resp.Content)

	ref := secretexec.SecretRef{Environment: testEnvID, Name: "CLOUDFLARE_API_TOKEN"}
	require.Equal(t, []secretexec.TicketInput{{
		ApprovalID: "approval-1", ChatID: "chat", ThreadID: "thread", OwnerUserID: "owner", DaemonID: "daemon-1",
		Refs: []secretexec.SecretRef{ref}, ArgvSHA256: preview.SecretUse.ArgvSHA256, ScriptSHA256: "digest-a", RecipientPublicKey: "cHVibGljLWtleQ==",
	}}, f.resolver.tickets)
	require.Len(t, f.machines.prepares, 2)
	require.True(t, f.machines.prepares[1].Keygen, "execution asks for this run's key")

	require.Len(t, f.machines.runs, 1)
	req := f.machines.runs[0]
	require.Equal(t, []string{"scripts/downloads-cdn.sh", "--apply"}, req.Argv)
	require.Empty(t, req.Command, "never a shell string")
	require.Equal(t, "/src/reliant", req.WorkingDir)
	require.Equal(t, "none", req.Credentials)
	require.Equal(t, &secretexec.SealedSecretEnv{ExecID: "exec-1", ArgvSHA256: preview.SecretUse.ArgvSHA256, ScriptSHA256: "digest-a",
		Vars: []secretexec.SealedVar{{EnvVar: "CLOUDFLARE_API_TOKEN", Ref: ref, Version: 7, Sealed: "c2VhbGVk"}}}, req.SecretEnv)
	wire, err := json.Marshal(req)
	require.NoError(t, err)
	require.NotContains(t, string(wire), `"env":`, "no value travels in the plain environment")
}

// Refusals from the control plane reach the agent as their one line; any
// other failure asks for a new approval, and nothing runs.
func TestRunWithSecretsResolveFailures(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"refused", &secretexec.RefusedError{Line: "you do not hold secret:use on reliant/prod"}, "you do not hold secret:use on reliant/prod; nothing ran."},
		{"unavailable", errors.New("503"), "secret resolution unavailable; nothing ran: approve again."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSecretUseFixture()
			preview, _, err := f.prepare(t, secretUseInput, false)
			require.NoError(t, err)
			f.resolver.err = tc.err
			resp := f.run(t, secretUseInput, approvedExec(preview.Hash))
			require.True(t, resp.IsError)
			require.Equal(t, tc.want, resp.Content)
			require.Empty(t, f.machines.runs)
		})
	}

	f := newSecretUseFixture()
	preview, _, err := f.prepare(t, secretUseInput, false)
	require.NoError(t, err)
	f.resolver.res.Values[0].Version = 8
	resp := f.run(t, secretUseInput, approvedExec(preview.Hash))
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "changed since the card (v7 approved, v8 now)")
	require.Empty(t, f.machines.runs)
}

// A card that could not be raised, or an approved call that could not be
// prepared, says what failed: never that the person declined, and never a
// guess about working_dir.
func TestRunWithSecretsSaysWhyItCouldNotPrepare(t *testing.T) {
	for _, tc := range []struct {
		name       string
		catalogErr error
		prepErr    error
		want       string
	}{
		{"no sign-in", svcerr.FailedPrecondition("no live sign-in to act as the user: they can send a message in this chat"), nil,
			"the stored secrets could not be listed: no live sign-in to act as the user: they can send a message in this chat"},
		{"inspect failed, reason known", nil, RefuseSecretUse("the machine is cleaning up a workspace; nothing ran", errors.New("refused")),
			"the machine is cleaning up a workspace; nothing ran"},
		{"inspect failed, reason unknown", nil, errors.New("nats: internal detail"),
			"the machine could not inspect the command (the cause is logged server-side); nothing ran"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newSecretUseFixture()
			approved, _, err := f.prepare(t, secretUseInput, false)
			require.NoError(t, err)
			f.catalog.err, f.machines.prepErr = tc.catalogErr, tc.prepErr

			_, ask, err := f.prepare(t, secretUseInput, false)
			require.False(t, ask)
			require.Equal(t, tc.want+".", ActivationRefusalReason(err))

			resp := f.run(t, secretUseInput, approvedExec(approved.Hash))
			require.True(t, resp.IsError)
			require.Equal(t, tc.want+".", resp.Content)
			require.Empty(t, f.resolver.tickets)
			require.Empty(t, f.machines.runs)
		})
	}
}

// Without the approval, or with an approval for another card, nothing is
// resolved.
func TestRunWithSecretsNeedsItsOwnApproval(t *testing.T) {
	f := newSecretUseFixture()
	resp := f.run(t, secretUseInput, automationpolicy.Execution{})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "needs the person's approval card")

	resp = f.run(t, secretUseInput, approvedExec(secretUseHashPrefix+"other"))
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "approve again")

	preview, _, err := f.prepare(t, secretUseInput, false)
	require.NoError(t, err)
	resp = f.run(t, secretUseInput, automationpolicy.Execution{Approvals: map[string]string{"call": preview.Hash}})
	require.True(t, resp.IsError, "an approval whose id did not reach the call cannot bind a ticket")
	require.Empty(t, f.resolver.tickets)
	require.Empty(t, f.machines.runs)
}

func TestRunWithSecretsValidatesTheCall(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{`{"argv":["bash","-c","curl x"],"working_dir":"/w","secrets":{"T":"p/e/T"},"reason":"r"}`, "must not be a shell string"},
		{`{"argv":[],"working_dir":"/w","secrets":{"T":"p/e/T"},"reason":"r"}`, "argv is required"},
		{`{"argv":["x"],"working_dir":"rel","secrets":{"T":"p/e/T"},"reason":"r"}`, "working_dir must be an absolute path"},
		{`{"argv":["x"],"working_dir":"","secrets":{"T":"p/e/T"},"reason":"r"}`, "working_dir must be an absolute path"},
		{`{"argv":["x"],"secrets":{"T":"p/e/T"},"reason":"r"}`, "working_dir must be an absolute path"},
		{`{"argv":["x"],"working_dir":"/w","secrets":{"PATH":"p/e/T"},"reason":"r"}`, "cannot be injected as PATH"},
		{`{"argv":["x"],"working_dir":"/w","secrets":{"T":"T"},"reason":"r"}`, "is not <project>/<env>/<NAME>"},
		{`{"argv":["x"],"working_dir":"/w","secrets":{"T":"p/e/T"},"reason":" "}`, "reason is required"},
		{`{"argv":["x"],"working_dir":"/w","secrets":{"T":"p/e/T"},"reason":"r","credentials":"all"}`, "not one of none, inherit"},
	} {
		f := newSecretUseFixture()
		_, _, err := f.prepare(t, tc.input, false)
		require.Contains(t, ActivationRefusalReason(err), tc.want, tc.input)
	}

	q, err := parseSecretUseRef("CLOUDFLARE_API_TOKEN", "reliant/prod")
	require.NoError(t, err)
	require.Equal(t, SecretUseQuery{Project: "reliant", Environment: "prod", Name: "CLOUDFLARE_API_TOKEN"}, q, "<project>/<env> names the variable's own secret")
	q, err = parseSecretUseRef("T", testEnvID+"/CF")
	require.NoError(t, err)
	require.Equal(t, SecretUseQuery{Environment: testEnvID, ByID: true, Name: "CF"}, q)
}

func TestShellJoinQuotesForDisplay(t *testing.T) {
	require.Equal(t, `scripts/x.sh --apply 'a b' 'it'\''s' ''`, ShellJoin([]string{"scripts/x.sh", "--apply", "a b", "it's", ""}))
}

type fakeLister struct {
	filters []SecretFilter
	listing SecretListing
}

func (f *fakeLister) ListUsableSecrets(_ context.Context, _ string, filter SecretFilter) (SecretListing, error) {
	f.filters = append(f.filters, filter)
	return f.listing, nil
}

// The catalog reads list_secrets' listing with metadata, narrowed to the
// project (or environment id) and name, and reports a self-run store's
// secret as not usable for exec even before the control plane says so.
func TestListerCatalogNarrowsAndMaps(t *testing.T) {
	l := &fakeLister{listing: SecretListing{Secrets: []UsableSecret{
		{OrgID: "o", Project: "reliant", Environment: "prod", EnvironmentID: testEnvID, Name: "T", Protected: true, Store: "hosted", Exec: SecretExecUnknown,
			Metadata: &UsableSecretMetadata{IsSet: true, CurrentVersion: 4}},
		{OrgID: "o", Project: "control-plane", Environment: "prod", EnvironmentID: "prod", Name: "T", Store: "self-run", Exec: SecretExecUnknown},
	}}}
	got, err := ListerCatalog{Lister: l}.FindSecrets(context.Background(), "owner", SecretUseQuery{Project: "reliant", Environment: "prod", Name: "T"})
	require.NoError(t, err)
	require.Equal(t, []SecretFilter{{Project: "reliant", NameContains: "T", IncludeMetadata: true}}, l.filters)
	require.Equal(t, SecretUseCandidate{OrgID: "o", Project: "reliant", Environment: "prod", EnvironmentID: testEnvID, Name: "T", Protected: true, IsSet: true, Version: 4, Exec: SecretExecUnknown}, got[0])
	require.Equal(t, SecretExecUnsupportedKind, got[1].Exec)

	_, err = ListerCatalog{Lister: l}.FindSecrets(context.Background(), "owner", SecretUseQuery{Environment: testEnvID, ByID: true, Name: "T"})
	require.NoError(t, err)
	require.Equal(t, SecretFilter{Environment: testEnvID, NameContains: "T", IncludeMetadata: true}, l.filters[1])
}

// A run with no machine client refuses before anything is resolved, and an
// org's forced `credentials: none` (the wrapped client) holds over inherit
// without dropping the sealed values.
func TestRunWithSecretsRunsOnlyThroughTheToolsClient(t *testing.T) {
	f := newSecretUseFixture()
	input := strings.Replace(secretUseInput, `"reason"`, `"credentials":"inherit","reason"`, 1)
	preview, _, err := f.prepare(t, input, false)
	require.NoError(t, err)
	require.Equal(t, "inherit", preview.SecretUse.Credentials)

	resp, err := f.tool.Run(secretUseCtx(approvedExec(preview.Hash)), ToolCall{ID: "call", Name: ToolRunWithSecrets, Input: input})
	require.NoError(t, err)
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "this run has none")
	require.Empty(t, f.resolver.tickets)

	ctx := secretUseCtx(approvedExec(preview.Hash)).WithDaemon(daemon.ForceCredentialsNone(fakeRunDaemon{f: f.machines}))
	resp, err = f.tool.Run(ctx, ToolCall{ID: "call", Name: ToolRunWithSecrets, Input: input})
	require.NoError(t, err)
	require.False(t, resp.IsError, resp.Content)
	require.Len(t, f.machines.runs, 1)
	require.Equal(t, "none", f.machines.runs[0].Credentials, "the org's rule wins over inherit")
	require.NotNil(t, f.machines.runs[0].SecretEnv)
}
