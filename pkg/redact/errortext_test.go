package redact

import (
	"strings"
	"testing"
)

// fakeKey is built from parts so a secret scanner does not read the test as a
// leaked key.
const fakeKey = "sk-ant-" + "FAKE-not-a-real-key-0000"

// What an error says besides a credential is what it is read for.
func TestErrorTextKeepsOrdinaryErrors(t *testing.T) {
	for _, s := range []string{
		"refresh token: dial tcp 10.0.0.7:5432: connect: connection refused",
		"get secret: context deadline exceeded",
		"parse token: token is expired by 5m",
		"unauthenticated: missing bearer token",
		"basic auth failed for user app",
		"fetch token: EOF",
		"exchange token: oauth2: cannot fetch token: 401 Unauthorized",
		"verify token: x509: certificate signed by unknown authority",
		"hash password: bcrypt: password length exceeds 72 bytes",
		"read session cookie: securecookie: the value is not valid",
		"max_tokens: 8192 > 4096, which is the maximum allowed",
		"rpc error: code = Unauthenticated desc = invalid token: signature is invalid",
		`ERROR: duplicate key value violates unique constraint "organization_memberships_organization_id_user_id_key" (SQLSTATE 23505)`,
		`ERROR: relation "idx_2026_organization_memberships_by_user_v2" does not exist (SQLSTATE 42P01)`,
		`ERROR: invalid input syntax for type uuid: "123e4567-e89b-12d3-a456" (SQLSTATE 22P02)`,
		"failed to connect to `user=app database=orders`: 10.0.0.7:5432 (db): dial error: timeout: context deadline exceeded",
		`unavailable: Post "https://api.example.test/orders.v1.Orders/Get": dial tcp: lookup api.example.test: no such host`,
		`secrets "db-credentials" is forbidden: User "system:serviceaccount:prod:api" cannot get resource "secrets" in API group "" in the namespace "prod"`,
		`Operation cannot be fulfilled on deployments.apps "api": the object has been modified; please apply your changes to the latest version and try again`,
		"Back-off pulling image registry.example.test/api@sha256:" + strings.Repeat("0a1b2c3d", 8) + ": not found",
		"open /var/run/secrets/kubernetes.io/serviceaccount/token: no such file or directory",
		"run 123e4567-e89b-12d3-a456-426614174000 of org_01HZX3VJ8Q9K2M4N6P8R0S2T4V, trace 4bf92f3577b34da6a3ce929d0e0e4736",
		"built from 6d6ffcf96c1e0b7d2f5a8e3c4b9d0a1f2e3c4d5e",
		"main.(*Server).ListWorkflowExecutionsByCorrelationIdentifier(0xc000123456)\n\t/src/internal/handlers/orders/rpc_list.go:42 +0x1d",
	} {
		if got := ErrorText(s); got != s {
			t.Errorf("ErrorText changed ordinary text\n in: %s\nout: %s", s, got)
		}
	}
}

func TestErrorTextRemovesCredentials(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"dial postgres://app:hunter2@db:5432/x: refused", "dial postgres://[redacted]@db:5432/x: refused"},
		{"dial postgres://app:p@ss@db:5432/x", "dial postgres://[redacted]@db:5432/x"},
		{"redis://:hunter2@cache:6379/0: timeout", "redis://[redacted]@cache:6379/0: timeout"},
		{"open app:hunter2@tcp(db:3306)/x", "open app:[redacted]@tcp(db:3306)/x"},
		{"login with password: hunter2", "login with password: [redacted]"},
		{"login with password: letmein", "login with password: [redacted]"},
		{"token: password: hunter2", "token: password: [redacted]"},
		{"bad token: " + fakeKey, "bad token: [redacted]"},
		{"token=abc", "token=[redacted]"},
		{"Authorization: Bearer abc.def", "Authorization: [redacted]"},
		{"bearer basic abc123", "bearer basic [redacted]"},
		{`{"client_secret": "word"}`, `{"client_secret": "[redacted]"}`},
		{"Cookie: a=b; c=d", "Cookie: [redacted]"},
		{"AccountKey=abc/def==;Suffix", "AccountKey=[redacted];Suffix"},
		{"passphrase=abc", "passphrase=[redacted]"},
		{"GET https://b.example.test/o?X-Amz-Signature=0a1b2c&x=1", "GET https://b.example.test/o?X-Amz-Signature=[redacted]&x=1"},
		{"GET https://b.example.test/o?sv=1&sig=a%2Bb", "GET https://b.example.test/o?sv=1&sig=[redacted]"},
		{"key ASIA" + "ABCDEFGHIJKLMNOP", "key [redacted]"},
		{"npm_" + strings.Repeat("a1", 18), "[redacted]"},
		{"hf_" + strings.Repeat("Ab", 17), "[redacted]"},
		{"rk_live_" + strings.Repeat("0", 16), "[redacted]"},
		{"whsec_" + strings.Repeat("0", 20), "[redacted]"},
		{"SG." + strings.Repeat("a", 20) + "." + strings.Repeat("b", 20), "[redacted]"},
		{"xapp-1-" + strings.Repeat("A0", 8), "[redacted]"},
		{awsSecret, "[redacted]"},
		{strings.Repeat("a1", 32), "[redacted]"},
	} {
		got := ErrorText(tc.in)
		if got != tc.want {
			t.Errorf("ErrorText(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if again := ErrorText(got); again != got {
			t.Errorf("ErrorText is not idempotent: ErrorText(%q) = %q", got, again)
		}
	}
}

// Hints only save work: with every pattern run, the result is the same.
func FuzzHintsNeverHideAMatch(f *testing.F) {
	for _, s := range []string{
		"dial postgres://app:hunter2@db/x", "app:pw@tcp(db)/x", "app:pw@unix(/s)/x", "-----BEGIN " + "PRIVATE KEY-----\nabc",
		"https://a.test/claim#abc", "Cookie: a=b", "curl --cookie a=b", "secret_key " + awsSecret, "--db-password x",
		"PASSPHRASE=x", "passwd=x", "account_key=x", "a\u017fecret=x", "api_\u212aey=x", "Basic abc123", "x BEARER abc123",
		"token \t\n= x", `"api-key" : "x"`, "access-key_id=x", "secret token: x", "tokentoken'=x", "set-cookie: a=b",
		"secretaccess_key " + awsSecret, "SecretAccessKey " + awsSecret, "--api-key-key x", "eyJabcdef.abcdef.abc", "?sig=a", "&Signature=a", "?X-Goog-Signature=a", fakeKey, "sk-" + strings.Repeat("a", 20),
		"sk_test_" + strings.Repeat("a", 9), "rk_live_" + strings.Repeat("a", 9), "whsec_" + strings.Repeat("a", 16),
		"npm_" + strings.Repeat("a", 30), "hf_" + strings.Repeat("a", 30), "SG." + strings.Repeat("a", 16) + "." + strings.Repeat("b", 16),
		"rlat_" + strings.Repeat("a", 10), "dpat_" + strings.Repeat("a", 10), "rcl_" + strings.Repeat("a", 10),
		"gho_" + strings.Repeat("a", 10), "ghp_" + strings.Repeat("a", 10), "ghu_" + strings.Repeat("a", 10),
		"ghs_" + strings.Repeat("a", 10), "ghr_" + strings.Repeat("a", 10), "github_pat_" + strings.Repeat("a", 10),
		"glpat-" + strings.Repeat("a", 10), "xoxe-" + strings.Repeat("a", 10), "xapp-" + strings.Repeat("a", 10),
		"AIza" + strings.Repeat("a", 20), "ya29.a", awsKeyID, "ASIA" + strings.Repeat("A", 16), awsSecret, strings.Repeat("a1", 30),
	} {
		f.Add(s)
	}
	all := make([]pattern, len(secretPatterns))
	for i, p := range secretPatterns {
		p.need = 0
		all[i] = p
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, errorText := range []bool{false, true} {
			if got, want := apply(s, secretPatterns, errorText), apply(s, all, errorText); got != want {
				t.Errorf("apply(%q, errorText=%v) = %q with hints, %q without: hintWords lacks a word", s, errorText, got, want)
			}
		}
	})
}
