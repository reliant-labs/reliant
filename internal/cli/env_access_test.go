package cli

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/deployredact"
)

const (
	accessTestSecret = "rlpb_QmV0dGVyTm90TGVha1RoaXNPbmU"
	accessTestLink   = "https://shop.example/pricing?__reliant_bypass=" + accessTestSecret
	accessPersonOnly = "minting a bypass token is a person's act: sign in as a member of the organization (a machine credential cannot)"
)

const (
	accessToken90d  = `{"id":"pbt_1","kind":"token","name":"ci","displayPrefix":"rlpb_QmV0dGV","createdByUserId":"usr_ana","createdAt":"2026-01-01T00:00:00Z","expiresAt":"2026-04-01T00:00:00Z"}`
	accessTokenEver = `{"id":"pbt_2","kind":"token","name":"hook","displayPrefix":"rlpb_AAAAAAA","createdByUserId":"usr_bo","createdAt":"2026-01-01T00:00:00Z"}`
	accessLinkRow   = `{"id":"pbt_3","kind":"share_link","name":"share link","displayPrefix":"rlpb_CCCCCCC","createdByUserId":"usr_ana","createdAt":"2026-01-01T00:00:00Z","expiresAt":"2026-01-02T00:00:00Z"}`
)

// accessReplies is what a control plane answers each access rpc.
func accessReplies() map[string]string {
	return map[string]string{
		"CreateProtectionBypassToken": `{"token":` + accessToken90d + `,"secret":"` + accessTestSecret + `"}`,
		"RotateProtectionBypassToken": `{"token":` + accessToken90d + `,"secret":"` + accessTestSecret + `","previous":` + accessLinkRow + `}`,
		"CreateProtectionShareLink":   `{"url":"` + accessTestLink + `","link":` + accessLinkRow + `}`,
		"ListProtectionBypassTokens":  `{"tokens":[` + accessToken90d + `,` + accessTokenEver + `,` + accessLinkRow + `]}`,
		"RevokeProtectionBypassToken": `{"token":` + accessToken90d + `}`,
	}
}

func runAccess(t *testing.T, f *fakeAppCaller, args ...string) (string, error) {
	t.Helper()
	prev := resolveLifecycleTarget
	t.Cleanup(func() { resolveLifecycleTarget = prev })
	return runAppCLISetup(t, f, false, "", func() {
		resolveLifecycleTarget = func(_ context.Context, env, _, _, _ string) (lifecycleTarget, error) {
			return lifecycleTarget{Client: f, EnvironmentID: "env_" + env, Endpoint: "https://cp.example", Name: env}, nil
		}
	}, append([]string{"env", "access"}, args...)...)
}

// accessVerbs is every verb, whether it makes a token or link, and its rpc.
var accessVerbs = []struct {
	name  string
	args  []string
	proc  string
	makes bool
}{
	{"share", []string{"share", "staging", "https://shop.example/pricing"}, "CreateProtectionShareLink", true},
	{"create", []string{"token", "create", "staging", "--name", "ci"}, "CreateProtectionBypassToken", true},
	{"rotate", []string{"token", "rotate", "staging", "pbt_1"}, "RotateProtectionBypassToken", true},
	{"list", []string{"list", "staging"}, "ListProtectionBypassTokens", false},
	{"revoke", []string{"revoke", "staging", "pbt_1"}, "RevokeProtectionBypassToken", false},
}

func TestEnvAccess_Requests(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		proc string
		want map[string]any
	}{
		{"a token ends after 90 days", []string{"token", "create", "staging", "--name", "ci"}, "CreateProtectionBypassToken",
			map[string]any{"environmentId": "env_staging", "name": "ci", "ttl": "7776000s"}},
		{"a token with its own lifetime", []string{"token", "create", "staging", "--name", "ci", "--for", "12h"}, "CreateProtectionBypassToken",
			map[string]any{"environmentId": "env_staging", "name": "ci", "ttl": "43200s"}},
		{"a token without an end", []string{"token", "create", "staging", "--name", "ci", "--for", "never"}, "CreateProtectionBypassToken",
			map[string]any{"environmentId": "env_staging", "name": "ci"}},
		{"a link", []string{"share", "staging", "https://shop.example/pricing"}, "CreateProtectionShareLink",
			map[string]any{"environmentId": "env_staging", "url": "https://shop.example/pricing"}},
		{"a link with a lifetime and a name", []string{"share", "staging", "https://shop.example/", "--for", "3d", "--name", "for Ana"}, "CreateProtectionShareLink",
			map[string]any{"environmentId": "env_staging", "url": "https://shop.example/", "ttl": "259200s", "name": "for Ana"}},
		{"a rotation", []string{"token", "rotate", "staging", "pbt_1"}, "RotateProtectionBypassToken",
			map[string]any{"environmentId": "env_staging", "id": "pbt_1"}},
		{"a rotation with a grace", []string{"token", "rotate", "staging", "pbt_1", "--grace", "1h"}, "RotateProtectionBypassToken",
			map[string]any{"environmentId": "env_staging", "id": "pbt_1", "grace": "3600s"}},
		{"the list", []string{"list", "staging"}, "ListProtectionBypassTokens", map[string]any{"environmentId": "env_staging"}},
		{"the whole list", []string{"list", "staging", "--all"}, "ListProtectionBypassTokens",
			map[string]any{"environmentId": "env_staging", "includeInactive": true}},
		{"a revocation", []string{"revoke", "staging", "pbt_1"}, "RevokeProtectionBypassToken",
			map[string]any{"environmentId": "env_staging", "id": "pbt_1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAppCaller{replies: accessReplies()}
			if _, err := runAccess(t, f, tc.args...); err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(f.called(tc.proc)[0].req)
			want, _ := json.Marshal(tc.want)
			if len(f.calls) != 1 || string(got) != string(want) {
				t.Errorf("%d calls, sent %s, want %s", len(f.calls), got, want)
			}
		})
	}
}

// A zero lifetime would be a token without an end on the control plane, so it
// never leaves this machine, nor does a token nobody named.
func TestEnvAccess_RefusedBeforeAnyCall(t *testing.T) {
	for _, args := range [][]string{
		{"token", "create", "staging"},
		{"token", "create", "staging", "--name", " "},
		{"token", "create", "staging", "--name", "ci", "--for", "0s"},
		{"token", "create", "staging", "--name", "ci", "--for", "-1d"},
		{"token", "create", "staging", "--name", "ci", "--for", "10ms"},
		{"token", "create", "staging", "--name", "ci", "--for", ""},
		{"token", "create", "staging", "--name", "ci", "--for", "forever"},
		{"share", "staging", "https://shop.example/", "--for", "0s"},
		{"token", "rotate", "staging", "pbt_1", "--grace", "0s"},
	} {
		f := &fakeAppCaller{replies: accessReplies()}
		if _, err := runAccess(t, f, args...); err == nil || len(f.calls) != 0 {
			t.Errorf("%q: err = %v after %d calls, want a refusal before any", args, err, len(f.calls))
		}
	}
}

// The plaintext appears once, on the stdout of the verb that made it, and
// forge's redaction knows it from then on.
func TestEnvAccess_TheSecretIsPrintedOnceAndNowhereElse(t *testing.T) {
	for _, verb := range accessVerbs {
		for _, mode := range []string{"text", "json"} {
			t.Run(verb.name+"/"+mode, func(t *testing.T) {
				args := slices.Clone(verb.args)
				if mode == "json" {
					args = append(args, "--json")
				}
				// Its own secret: redaction is process-wide, so a shared one
				// would hide a verb that does not register it.
				secret := "rlpb_Secret" + verb.name + mode
				replies := accessReplies()
				for proc, reply := range replies {
					replies[proc] = strings.ReplaceAll(reply, accessTestSecret, secret)
				}
				out, err := runAccess(t, &fakeAppCaller{replies: replies}, args...)
				if err != nil {
					t.Fatal(err)
				}
				want := 0
				if verb.makes {
					want = 1
					if got := deployredact.Text("log line " + secret); strings.Contains(got, secret) {
						t.Errorf("redaction left %q", got)
					}
				}
				if n := strings.Count(out, secret); n != want {
					t.Errorf("the secret is printed %d times, want %d:\n%s", n, want, out)
				}
				if mode == "json" {
					var doc struct {
						Schema string `json:"schema"`
						Env    string `json:"env"`
					}
					if err := json.Unmarshal([]byte(out), &doc); err != nil || doc.Schema != accessSchema || doc.Env != "staging" {
						t.Errorf("document %+v, err %v", doc, err)
					}
				}
			})
		}
	}
}

// What a link opens and what a revocation leaves open are said where they
// matter.
func TestEnvAccess_SaysHowFarItReaches(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"share", "staging", "https://shop.example/pricing"}, "everything else behind the access gate of staging"},
		{[]string{"revoke", "staging", "pbt_1"}, "already open lasts until it closes"},
	} {
		out, err := runAccess(t, &fakeAppCaller{replies: accessReplies()}, tc.args...)
		if err != nil || !strings.Contains(out, tc.want) {
			t.Errorf("%q: err %v, no %q in:\n%s", tc.args, err, tc.want, out)
		}
	}
}

type brokenWriter struct{}

func (brokenWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// A token that could not be printed is lost: the error names the record to
// revoke and not the secret.
func TestShowAccessSecret_ThatCannotBePrinted(t *testing.T) {
	doc := accessDocument{Env: "staging", Credential: accessCredential{ID: "pbt_1", Kind: "token"}, Secret: accessTestSecret}
	for _, jsonOut := range []bool{false, true} {
		err := showAccessSecret(brokenWriter{}, jsonOut, doc, accessTestSecret)
		if err == nil || strings.Contains(err.Error(), accessTestSecret) || !strings.Contains(err.Error(), "env access revoke staging pbt_1") {
			t.Errorf("json %v: %v", jsonOut, err)
		}
	}
}

// A token without an end says so wherever it is made or listed, in the list on
// its own line.
func TestEnvAccess_NoEndIsMarked(t *testing.T) {
	replies := accessReplies()
	replies["CreateProtectionBypassToken"] = `{"token":` + accessTokenEver + `,"secret":"` + accessTestSecret + `"}`
	replies["RotateProtectionBypassToken"] = `{"token":` + accessTokenEver + `,"secret":"` + accessTestSecret + `","previous":` + accessToken90d + `}`
	for _, args := range [][]string{
		{"token", "create", "staging", "--name", "hook", "--for", "never"},
		{"token", "rotate", "staging", "pbt_9"},
		{"list", "staging"},
	} {
		out, err := runAccess(t, &fakeAppCaller{replies: replies}, args...)
		if err != nil || !strings.Contains(out, "NO END") || !strings.Contains(out, "until somebody revokes it") {
			t.Errorf("%q: err %v, output does not mark the token without an end:\n%s", args, err, out)
		}
	}
	out, err := runAccess(t, &fakeAppCaller{replies: replies}, "list", "staging")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(out) {
		if id, _, _ := strings.Cut(line, " "); strings.HasPrefix(id, "pbt_") && strings.Contains(line, "NO END") != (id == "pbt_2") {
			t.Errorf("only pbt_2 has no end: %q", line)
		}
	}
	out, err = runAccess(t, &fakeAppCaller{replies: replies}, "list", "staging", "--json")
	var doc accessListDocument
	if err != nil || json.Unmarshal([]byte(out), &doc) != nil || len(doc.Credentials) != 3 {
		t.Fatalf("err %v, output %s", err, out)
	}
	for i, never := range []bool{false, true, false} {
		if doc.Credentials[i].NeverExpires != never {
			t.Errorf("credential %d: never_expires = %v", i, !never)
		}
	}
	if out, err := runAccess(t, &fakeAppCaller{replies: accessReplies()}, "token", "create", "staging", "--name", "ci"); err != nil || strings.Contains(out, "NO END") {
		t.Errorf("a token with an end is marked as having none: err %v\n%s", err, out)
	}
}

func TestWriteAccessList_States(t *testing.T) {
	now := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	doc := accessListDocument{Env: "staging", Credentials: []accessCredential{
		{ID: "live", Kind: "token", Name: "a\x1b[31mb", ExpiresAt: "2026-04-01T00:00:00Z"},
		{ID: "over", Kind: "share_link", Name: "b", ExpiresAt: "2026-01-02T00:00:00Z"},
		{ID: "gone", Kind: "token", Name: "c", NeverExpires: true, RevokedAt: "2026-01-05T00:00:00Z"},
	}}
	var out strings.Builder
	if err := writeAccessList(&out, doc, true, now); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"2026-04-01 00:00 UTC", "ended 2026-01-02 00:00 UTC", "revoked 2026-01-05 00:00 UTC", "share link"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("no %q in:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "\x1b") || strings.Contains(out.String(), "NO END") {
		t.Errorf("a control character, or a revoked token counted as live without an end:\n%q", out.String())
	}
}

// A refusal of the credential's kind exits 9 with the commands a person runs.
func TestEnvAccess_SoftwareIsToldWhoRunsIt(t *testing.T) {
	t.Run("by the reason, whatever the message", func(t *testing.T) {
		softwareIsToldWhoRunsIt(t, &cloud.Error{Code: cloud.CodePermissionDenied, Reason: reasonAccessPersonRequired, Message: "reworded"})
	})
	t.Run("by the message of a control plane that sends no reason", func(t *testing.T) {
		softwareIsToldWhoRunsIt(t, &cloud.Error{Code: cloud.CodePermissionDenied, Message: accessPersonOnly})
	})
}

func softwareIsToldWhoRunsIt(t *testing.T, refused *cloud.Error) {
	t.Helper()
	for _, tc := range []struct{ args, retry []string }{
		{[]string{"share", "staging", "https://shop.example/a?b=1&c=2", "--for", "3d"}, []string{"forge env access share staging 'https://shop.example/a?b=1&c=2' --for 72h0m0s"}},
		{[]string{"token", "create", "staging", "--name", "e2e in CI"}, []string{"forge env access token create staging --name 'e2e in CI' --for 90d"}},
		{[]string{"token", "create", "staging", "--name", "hook", "--for", "never"}, []string{"forge env access token create staging --name hook --for never"}},
		{[]string{"token", "rotate", "staging", "pbt_1", "--grace", "1h"}, []string{"forge env access token rotate staging pbt_1 --grace 1h0m0s"}},
	} {
		f := &fakeAppCaller{errs: map[string]error{}}
		for _, v := range accessVerbs {
			f.errs[v.proc] = refused
		}
		_, err := runAccess(t, f, tc.args...)
		if exitCodeForError(err) != exitNeedsHuman {
			t.Fatalf("%q: exit %d, %v", tc.args, exitCodeForError(err), err)
		}
		for _, want := range append(tc.retry, refused.Message, "standalone forge", "their own terminal", "  forge login\n", "sign out again afterwards: forge logout") {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: no %q in:\n%v", tc.args, want, err)
			}
		}
	}
}

// Any other refusal is the control plane's own sentence, without advice to
// sign in that would not help.
func TestEnvAccess_OtherRefusals(t *testing.T) {
	for _, v := range accessVerbs {
		for _, tc := range []struct {
			err  error
			want string
			exit int
		}{
			{&cloud.Error{Code: cloud.CodePermissionDenied, Message: "you need deploy:write"}, "you need deploy:write", exitNeedsHuman},
			{&cloud.Error{Code: cloud.CodePermissionDenied, Reason: "scope_missing", Message: accessPersonOnly}, accessPersonOnly, exitNeedsHuman},
			{&cloud.Error{Code: cloud.CodeInvalidArgument, Message: "url must be https"}, "url must be https", exitWrong},
			{&cloud.Error{Code: cloud.CodeUnimplemented}, "older control plane", exitWrong},
		} {
			_, err := runAccess(t, &fakeAppCaller{errs: map[string]error{v.proc: tc.err}}, v.args...)
			if exitCodeForError(err) != tc.exit || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "forge login") {
				t.Errorf("%s: exit %d, %v; want exit %d and %q", v.name, exitCodeForError(err), err, tc.exit, tc.want)
			}
		}
	}
}
