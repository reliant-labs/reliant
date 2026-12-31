// Copyright (c) 2026 Reliant Labs

package personaldata

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	forgeredact "github.com/reliant-labs/forge/pkg/redact"
)

// The credentials here are made up. The ones in a provider's own shape are
// joined at run time, so no secret scanner reads this file as a leak.
var (
	jwt       = "eyJhbGciOiJIUzI1NiJ9" + ".eyJzdWIiOiIxMjM0In0" + ".c2lnbmF0dXJlLXZhbHVl"
	githubPAT = "ghp" + "_16C7e42F292c6912E7710c838347Ae178B4a"
	awsSecret = "wJalrXUtnFEMI/K7MDENG" + "/bPxRfiCYEXAMPLEKEY"
	stripeKey = "sk" + "_live_4eC39HqLyjWDarjtT1zdp7dc"
	pemBegin  = "-----BEGIN " + "PRIVATE KEY-----"
	pemEnd    = "-----END " + "PRIVATE KEY-----"
	base62    = "Zq7xW2pLr9TtK4vB8nYd3HsJ6mQcF5gA1uEe"
)

func TestRedact_EachKind(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"email", "no user jane@example.com in org 7", "no user [email] in org 7"},
		{"email with tag and subdomain", "to: jane.doe+test@mail.example.co.uk.", "to: [email]."},
		{"email in angle brackets", "Jane <jane@example.com>", "Jane <[email]>"},
		{"email as a key's value", "user_id=jane@example.com status=404", "user_id=[email] status=404"},
		{"email in code font", "`jane@example.com`", "`[email]`"},
		{"email with an apostrophe", "from o'brien@example.com", "from [email]"},
		{"email URL-encoded", "GET /u?email=jane%40example.com&x=1", "GET /u?email=[email]&x=1"},
		{"email at a digit domain", "jane@163.com", "[email]"},
		{"email cut short", "no user jane@exam…", "no user [email]…"},
		{"email, Unicode", "écrire à jörg@müller.de — 你好", "écrire à [email] — 你好"},
		{"email, Unicode letters around", "用户 李雷@例子.中国 不存在", "用户 [email] 不存在"},
		{"email, full-width at", "jane＠example.com", "[email]"},
		{"email, invisible character", "ja\u200bne@exam\u200bple.com", "[email]"},
		{"two emails", "a@example.com,b@example.com", "[email],[email]"},

		{"ipv4", "dial tcp 203.0.113.7:5432: refused", "dial tcp [ip]:5432: refused"},
		{"ipv4 ends a sentence", "from 203.0.113.7.", "from [ip]."},
		{"ipv4 in a url", "http://10.1.2.3/x", "http://[ip]/x"},
		{"ipv4 in a host name", "ip-10-1-2-3.ec2.internal", "ip-[ip].ec2.internal"},
		{"ipv6", "client 2001:db8::8a2e:370:7334 left", "client [ip] left"},
		{"ipv6 with port", "[2001:db8::1]:443", "[[ip]]:443"},
		{"ipv6 mapped ipv4", "::ffff:203.0.113.7", "[ip]"},

		{"phone, international", "call me on +14155550123 now", "call me on [phone] now"},
		{"phone, international, spaced", "+44 (0)20 7946 0958 rang", "[phone] rang"},
		{"phone, international, before a date", "+1 415 555 0123 2026-10-14", "[phone] 2026-10-14"},
		{"phone, URL-encoded", "?to=%2B14155550123", "?to=[phone]"},
		{"phone, North American", "(415) 555-0123 or 415-555-0123 or 1-415.555.0123", "[phone] or [phone] or [phone]"},
		{"phone, national", "06 12 34 56 78 et 07700 900123", "[phone] et [phone]"},
		{"phone, named", `{"phone":"4155550123"} phone_number=4155550123`, `{"phone":"[phone]"} phone_number=[phone]`},
		{"phone, named, spaced", "they called 415 555 0123 twice", "they called [phone] twice"},

		{"password pair", "login password=hunter2 failed", "login password=[credential] failed"},
		{"password that is a word", "password=hunter", "password=[credential]"},
		{"password in prose", "password: hunter2, then", "password: [credential], then"},
		{"password in JSON", `{"password":"correct horse","user":"x"}`, `{"password":"[credential]","user":"x"}`},
		{"password in escaped JSON", `{\"password\":\"hunter2\",\"a\":1}`, `{\"password\":\"[credential]\",\"a\":1}`},
		{"password in a JSON list", `"api_key": ["abc123"]`, `"api_key": ["[credential]"]`},
		{"environment variable", "STRIPE_SECRET_KEY=abc/def+1 next", "STRIPE_SECRET_KEY=[credential] next"},
		{"camelCase name", "clientSecret: 'abc'", "clientSecret: '[credential]'"},
		{"hex under a credential's name", "session_token=0b0c6d7e1f2a4b3c8d9e0f1a2b3c4d5e", "session_token=[credential]"},
		{"authorization header", "Authorization: Bearer abc12345xyz", "Authorization: Bearer [credential]"},
		{"basic header", "authorization: Basic dXNlcjpwYXNz", "authorization: Basic [credential]"},
		{"bare bearer", "sent bearer 0b0c6d7e1f2a4b3c", "sent bearer [credential]"},
		{"password with a dot", "password=ab1.cd2", "password=[credential]"},
		{"cookie", "Cookie: sid=abc; theme=dark\nHost: x", "Cookie: [credential]\nHost: x"},
		{"connection string", "postgres://app:s3cr3t@db.example.com/app", "postgres://[credential]@db.example.com/app"},
		{"connection string, @ in the password", "postgres://app:p@ss@db/app", "postgres://[credential]@db/app"},
		{"token in a url", "https://abc123@github.com/x", "https://[credential]@github.com/x"},
		{"signed url", "https://b.example/f?X-Amz-Signature=0123456789abcdef0123&x=1", "https://b.example/f?X-Amz-Signature=[credential]&x=1"},
		{"jwt", "got " + jwt + " back", "got [credential] back"},
		{"jwt cut short", "got eyJhbGciOiJIUzI1…", "got [credential]…"},
		{"provider key", "key " + githubPAT + ", " + stripeKey, "key [credential], [credential]"},
		{"aws secret", "found " + awsSecret + " in env", "found [credential] in env"},
		{"unnamed token", "value " + base62 + " rejected", "value [credential] rejected"},
		{"unnamed token in a path", "/invite/" + base62 + "/accept", "/invite/[credential]/accept"},
		{"private key", "a\n" + pemBegin + "\nMIIx\n" + pemEnd + "\nb", "a\n[credential]\nb"},
		{"private key cut short", "a " + pemBegin + "\nMIIx", "a [credential]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Redact(tc.in)
			if got != tc.want {
				t.Fatalf("Redact(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
			if again := Redact(got); again != got {
				t.Errorf("not idempotent: %q became %q", got, again)
			}
		})
	}
}

// What a report is useless without. Each is checked alone and inside the
// sentences and markdown a report puts it in.
func TestRedact_Survives(t *testing.T) {
	t.Parallel()
	for name, values := range map[string][]string{
		"commit sha":        {"fe5c203b0ec3", "4155550", "0123456", "613490581e", "da39a3ee5e6b4b0d3255bfef95601890afd80709"},
		"digest":            {"sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", "h1:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="},
		"issue key":         {"0b0c6d7e1f2a4b3c8d9e0f1a2b3c4d5e", "ISS-7f3a01"},
		"alert fingerprint": {"1111111111111111", "7d3c9a1b2e4f6a8c", "aaaaaaaaaaaaaaaa"},
		"uuid":              {"0b0c6d7e-1f2a-4b3c-8d9e-0f1a2b3c4d5e", "0B0C6D7E-1F2A-4B3C-8D9E-0F1A2B3C4D5E", "12345678-1234-1234-1234-123456789012"},
		"trace id":          {"4bf92f3577b34da6a3ce929d0e0e4736", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"},
		"version": {
			"v1.61.4", "1.2.3", "v1.2.3.4", "version 1.2.3.4", "Chrome/120.0.0.0", "131.0.6778.86", "1.3.6.1.4.1",
			"v1.61.4-0.20261229183835-fe5c203b0ec3", "react@18.2.0", "forge@v1.61.4-rc.next", "pkg@latest",
		},
		"file and line": {"internal/workflow/cel/env.go:12", "src/cart.tsx:42:7", "at token.go:128", "auth/password_test.go:9"},
		"console url": {
			"https://app.example.test/forge/p/shop/observability/errors?env=prod&issue=0B0C6D7E-1F2A-4B3C-8D9E-0F1A2B3C4D5E",
			"https://github.com/acme/shop/issues/40#issuecomment-2259763135",
			"https://app.example.test:8443/a/b@2x",
		},
		"timestamp": {
			"2026-10-14T20:00:00Z", "2026-10-14 20:00:00.123456+00:00", "2026-10-14T20:00:00.123456789Z", "20261014T200000Z",
			"1760472000", "1760472000123", "1760472000123456789", "14/Oct/2026:20:00:00 +0000",
			"20:01:03 2026-10-14", "Oct 08 2026-10-14", "03 14-10-2026", "08.10.2026 12",
		},
		"metric value": {
			"12.5%", "p95 1204 ms", "210 340 1200", "4155550123 bytes", "+12345678 bytes", "1e+10", "0.05", "1,204,331", "3.14159265358979",
			"tokens: 4096", "max_tokens=200000", "token_count: 512", "input_tokens 81234", "+1200 -300 lines",
		},
		"code": {
			`token := r.Header.Get("X-Token")`, `password = os.Getenv("DB_PASSWORD")`, "if token == \"\" {", "password: string",
			"apiKey: config.apiKey", "api_key=settings.API_KEY", "secret: ${{ secrets.DEPLOY }}", "password=password", "secret: []byte(signingSecret)", "cfg.Credentials = NoCredentials{}", `credentials: "include"`,
			`"Authorization": "Bearer ${TOKEN}"`, `"Authorization": "Bearer " + token`, "f(db_password=db_password)", "std::vector<int>",
			"Add::Bad", "a1::b2", "git@github.com:acme/app.git", "ssh://git@github.com/acme/app", "this@MainActivity.onCreate",
			"127.0.0.1:8080", "0.0.0.0", "::1", "10.0.0.0/8", "169.254.169.254", "getty@tty1.service",
			"TestOnCall_FiledIssueTitleAndBodyDoNotCarryTheAttackerText2", "TestNoBuildRecipeSetsTheSelfUpdateE2ETag",
			"api-server-7d9f8b6c5d-x2x4z", "reliant-gate-cache-reliant-labs-control_plane-cca132ff50d9",
			"github.com/reliant-labs/reliant/internal/workflow/builtin/scenarios_test",
			"resp_5c66275b97b9baef1ed95550adb3b7ec13b17aafd1d2f11b",
		},
		"prose": {
			"token: refused", "the password: must not be empty", "basic functionality", "bearer authentication", "authorization: bearer token missing",
			"the cookie: a session cookie is set at login", "secret: missing", "Ünïcödé — 你好 🙂‍↔️",
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, v := range values {
				for _, format := range []string{"%s", "Seen at %s, then nothing.", "`%s`", "- (%s)", "**Key:** %s · next", `{"id":"%s"}`, "| %s | x |"} {
					if strings.Contains(v, `"`) && strings.Contains(format, `"`) {
						continue
					}
					in := fmt.Sprintf(format, v)
					if got := Redact(in); got != in {
						t.Errorf("Redact(%q) = %q", in, got)
					}
				}
			}
		})
	}
}

// Ids are random: a rule that takes one in ten thousand would lose an issue
// key in production and pass every example above.
func TestRedact_RandomIDsSurvive(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewSource(1))
	id := func(n int) string {
		b := make([]byte, (n+1)/2)
		r.Read(b)
		return hex.EncodeToString(b)[:n]
	}
	for i := range 1500 {
		h := id(32)
		uuid := h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
		at := time.Unix(r.Int63n(4e9), r.Int63n(1e9)).UTC().Format(time.RFC3339Nano)
		in := fmt.Sprintf("Issue key: %s · %s (%s) commit `%s` trace %s, digest sha256:%s, %s at %s, id %d.",
			h, uuid, strings.ToUpper(uuid), id(7+i%34), id(16), id(64), "issue-"+uuid, at, r.Int63())
		if got := Redact(in); got != in {
			t.Fatalf("Redact changed an id\n in  %s\n got %s", in, got)
		}
	}
}

func TestRedact_RandomTokensAreCaught(t *testing.T) {
	t.Parallel()
	r := rand.New(rand.NewSource(1))
	const draws = 1000
	missed := 0
	for range draws {
		b := make([]byte, 32)
		r.Read(b)
		if tok := base64.RawURLEncoding.EncodeToString(b); strings.Contains(Redact("saw "+tok+" there"), tok) {
			missed++
		}
	}
	if missed > draws/50 {
		t.Errorf("%d of %d random 256-bit tokens were kept", missed, draws)
	}
}

// The credential shapes are forge/pkg/redact's: what that package calls a
// credential here, this one must too.
func TestRedact_CoversForgesCredentialShapes(t *testing.T) {
	t.Parallel()
	for _, secret := range []string{jwt, githubPAT, awsSecret, stripeKey, "rlat" + "_abcdefghij0123", "AKIA" + "IOSFODNN7EXAMPLE", "xoxb" + "-1234567890-abc"} {
		in := "value " + secret + " end"
		if strings.Contains(forgeredact.Secrets(in), secret) {
			t.Fatalf("forge/pkg/redact no longer takes %q: this list is out of date", secret)
		}
		if got := Redact(in); got != "value [credential] end" {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
}

func TestValue(t *testing.T) {
	t.Parallel()
	in := map[string]any{
		"user_id":       "jane@example.com",
		"password":      "hunter",
		"api_key":       int64(12345),
		"phone":         int64(4155550123),
		"secret":        "",
		"count":         int64(4155550123),
		"ok":            true,
		"none":          nil,
		"fingerprint":   "7d3c9a1b2e4f6a8c",
		"nested":        []any{"at 203.0.113.7", map[string]any{"token": map[string]any{"a": "b@example.com"}}},
		"b@example.com": "second",
		"a@example.com": "first",
	}
	want := map[string]any{
		"user_id":     "[email]",
		"password":    "[credential]",
		"api_key":     "[credential]",
		"phone":       "[phone]",
		"secret":      "",
		"count":       int64(4155550123),
		"ok":          true,
		"none":        nil,
		"fingerprint": "7d3c9a1b2e4f6a8c",
		"nested":      []any{"at [ip]", map[string]any{"token": map[string]any{"a": "[email]"}}},
		"[email]":     "first",
		"[email] 2":   "second",
	}
	for range 20 { // map order must not show
		if got := Value(in); !reflect.DeepEqual(got, want) {
			t.Fatalf("Value\n got %v\nwant %v", got, want)
		}
	}
	if in["user_id"] != "jane@example.com" {
		t.Error("Value modified its input")
	}
}

// Every rule is RE2, so none backtracks; this holds the callbacks and the
// repeated searches to the same. 30 kB takes tens of milliseconds, and a
// quadratic rule would take most of a minute, so the bound is far from both and
// does not measure how busy the machine is.
func TestRedact_LongInputStaysLinear(t *testing.T) {
	t.Parallel()
	for name, unit := range map[string]string{
		"one long word": "a", "digits": "1", "dots": "1.", "colons": "a:", "ats": "a@", "dashes": "0-", "plus": "+1", "spaces": "phone ",
		"quotes": `token="`, "key prefix": "password", "eyJ": "eyJ", "pem": pemBegin, "url": "a://b:", "percent": "%40",
		"prose": "The handler returned 500 for jane@example.com from 203.0.113.7. ",
	} {
		t.Run(name, func(t *testing.T) {
			start := time.Now()
			Redact(strings.Repeat(unit, 30_000/len(unit)))
			if took := time.Since(start); took > 15*time.Second {
				t.Errorf("30 kB took %s", took)
			}
		})
	}
}

func BenchmarkRedact(b *testing.B) {
	in := strings.Repeat("The handler at internal/x/y.go:12 returned 500 for jane@example.com (trace 4bf92f3577b34da6a3ce929d0e0e4736). ", 500)
	b.SetBytes(int64(len(in)))
	for b.Loop() {
		Redact(in)
	}
}
