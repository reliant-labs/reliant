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
		{"flag, spaced", "ran login --user bob --password hunter2 --verbose", "ran login --user bob --password [credential] --verbose"},
		{"flag, tight", "deploy --token=abc123 --env prod", "deploy --token=[credential] --env prod"},
		{"flag that is a word", "app --db-password swordfish.", "app --db-password [credential]."},
		{"flag, hex", "cli --api-key 0b0c6d7e1f2a4b3c", "cli --api-key [credential]"},
		{"flag, quoted", `cli --password "correct horse" --secret='a b'`, `cli --password "[credential]" --secret='[credential]'`},
		{"flag, continued line", "cli --token \\\n  abc123", "cli --token \\\n  [credential]"},
		{"flag, single dash", "java -storepass changeit7 -keypass=x9", "java -storepass [credential] -keypass=[credential]"},
		{"flag in an argument list", `args: ["--password", "hunter2", "-v"]`, `args: ["--password", "[credential]", "-v"]`},
		{"flag in markdown", "- `--password hunter2` fails", "- `--password [credential]` fails"},
		{"-p of a command that reads a password", "sshpass -p hunter2 ssh x; mysql -u root -phunter2 app; docker login -u bob -p s3cret", "sshpass -p [credential] ssh x; mysql -u root -p[credential] app; docker login -u bob -p [credential]"},
		{"curl flags", "curl -u bob:s3cret -b 'sid=abc; t=1' --cookie sid=abc https://x.example", "curl -u [credential] -b '[credential]' --cookie [credential] https://x.example"},
		{"cookie in a key", "session_cookie=abc123 path=/", "session_cookie=[credential] path=/"},
		{"cookie in a JSON key", `{"session_cookie":"abc123"}`, `{"session_cookie":"[credential]"}`},
		{"cookie header, several pairs", "cookie: a=1; HttpOnly; b=two words; c=\"q\"; d=4\nHost: x", "cookie: [credential]\nHost: x"},
		{"set-cookie, folded into a log line", `"Set-Cookie": "sid=abc; Path=/; Secure", "Host": "x"`, `"Set-Cookie": "[credential]", "Host": "x"`},
		{"short password with a digit", "password=x9 token: k-1", "password=[credential] token: [credential]"},
		{"list of several", `"api_key": ["k-1", "da39a3ee5e6b4b0d3255bfef95601890afd80709"], "n": 1`, `"api_key": ["[credential]", "[credential]"], "n": 1`},
		{"list over lines", "\"tokens\": [\n  \"k-1\",\n  \"k-2\"\n]", "\"tokens\": [\n  \"[credential]\",\n  \"[credential]\"\n]"},
		{"object", `"credentials": {"user": "bob", "nested": {"pin": 482913}}, "n": 1`, `"credentials": {"user": "[credential]", "nested": {"pin": [credential]}}, "n": 1`},
		{"list, escaped JSON", `{\"tokens\":[\"k-1\",\"k-2\"]}`, `{\"tokens\":[\"[credential]\",\"[credential]\"]}`},
		{"list, cut short", `"api_key": ["k-1", "k-2`, `"api_key": [credential]`},
		{"list, YAML", "api_keys:\n  - k-1\n  - k-2\nname: x", "api_keys:\n  - [credential]\n  - [credential]\nname: x"},
		{"block, YAML", "db:\n  password: |\n    correct\n    horse\n  host: x", "db:\n  password: |\n    [credential]\n  host: x"},
		{"header as a pair", `{"name": "X-Api-Key", "value": "k-1"} ["Authorization", "k-2"]`, `{"name": "X-Api-Key", "value": "[credential]"} ["Authorization", "[credential]"]`},
		{"header as a pair, value first", `{"value": "k-1", "name": "Authorization"}`, `{"value": "[credential]", "name": "Authorization"}`},
		{"header with another scheme", "Authorization: ApiKey k-1", "Authorization: ApiKey [credential]"},
		{"digest header", `Authorization: Digest username="bob", response="0b0c"`, "Authorization: Digest [credential]"},
		{"url parameter", "GET /cb?token=abc&next=/x and /r#access_token=k-1.", "GET /cb?token=[credential]&next=/x and /r#access_token=[credential]."},
		{"url parameter, encoded", "/go?to=%2Fcb%3Ftoken%3Dabc123%26x%3D1", "/go?to=%2Fcb%3Ftoken%3D[credential]%26x%3D1"},
		{"value that starts like a template", "password=$ecret!9 token={abc123 secret='<x9>y'", "password=[credential] token=[credential] secret='[credential]'"},
		{"header whose value is a word", "-H 'X-Api-Key: swordfish' x-auth-token: abc", "-H 'X-Api-Key: [credential]' x-auth-token: [credential]"},
		{"key in a sentence", "invalid API key: k-1", "invalid API key: [credential]"},
		{"session cookie by its usual name", "JSESSIONID=abc123 connect.sid=x", "JSESSIONID=[credential] connect.sid=[credential]"},
		{"dictionary", "cookies={'sid': 'abc123'}", "cookies={'sid': '[credential]'}"},
		{"password with a comma", "password=ab1,cd2 token=k1,user=x", "password=[credential] token=[credential],user=x"},
		{"other flags", "x --bearer abc123 --auth bob:pw", "x --bearer [credential] --auth [credential]"},
		{"claim link", "https://app.example.test/claim#k-1 now", "https://app.example.test/claim#[credential] now"},
		{"xml element", "<password>hunter2</password>", "<password>[credential]</password>"},
		{"password in a sentence", "the password hunter2 was refused", "the password [credential] was refused"},
		{"private key, start cut off", strings.Repeat("Ab3+", 9) + "\n" + strings.Repeat(strings.Repeat("Ab3+", 16)+"\n", 2) + "Zz==\n" + pemEnd + "\nFAIL", "[credential]\nFAIL"},
		{"private key, quoted", "> " + pemBegin + "\n> MIIx\n> " + pemEnd + "\n> b", "> [credential]\n> b"},
		{"private key in one line", `"` + pemBegin + `\nMIIx\n` + pemEnd + `\n"`, `"[credential]\n"`},
		{"private key", "a\n" + pemBegin + "\nMIIx\n" + pemEnd + "\nb", "a\n[credential]\nb"},
		{"private key cut short", "a " + pemBegin + "\nMIIx", "a [credential]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := redactTwice(t, tc.in)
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
			"login --password --verbose", "cli --token-file /run/token", "cli --private-key ~/.ssh/id_rsa", "cli --password $DB_PASSWORD", "cli --token ${TOKEN}", "cli --token <token>",
			"cli --max-tokens 4096", "cli --no-password x", "docker build --secret id=npm,src=.npmrc", "curl --cookie-jar jar.txt x", "curl -b jar.txt x",
			"mkdir -p a1/b2", "docker run -p 8080:80 x", "ssh -p 2222 host", "docker run -u 1000:1000 x", "cp -a src1 dst1", "git push -u origin:main",
			"tokens = []string{}", "tokens[i] = x1", "secrets: { inherit }", "see [secret](docs/a1.md)", "allowed: [Authorization, Content-Type]", "/reset?token=<token>", "/login?password",
			"/a?token=<token>` to the URL.\n</Step>", "exec --secret NAME=<project>/<env> -- x", "`--secret names %s twice`",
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
			"the cookie: a session cookie is set at login", "secret: missing",
			"pass --password to set it", "the --token flag is required", "--password is ignored", "use --password, not --token.", "run it with --token", "pass --token (with --endpoint)", "the --token fallback",
			"the password reset flow", "passwords and tokens expire after 24h", "a session cookie of 4096 bytes", "password sha256 hashing", "the token expired 3 times",
			"set `password` and `token`", "tokens: 4096", "- token: the one you created", "Ünïcödé — 你好 🙂‍↔️",
		},
	} {
		t.Run(name, func(t *testing.T) {
			for _, v := range values {
				for _, format := range []string{"%s", "Seen at %s, then nothing.", "`%s`", "- (%s)", "**Key:** %s · next", `{"id":"%s"}`, "| %s | x |"} {
					if strings.Contains(v, `"`) && strings.Contains(format, `"`) {
						continue
					}
					in := fmt.Sprintf(format, v)
					if got := redactTwice(t, in); got != in {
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
		if got := redactTwice(t, in); got != in {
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
	for in, secret := range map[string]string{
		"value " + jwt: jwt, "value " + githubPAT: githubPAT, "value " + awsSecret: awsSecret, "value " + stripeKey: stripeKey,
		"value rlat" + "_abcdefghij0123": "_abcdefghij0123", "value AKIA" + "IOSFODNN7EXAMPLE": "IOSFODNN7EXAMPLE", "value xoxb" + "-1234567890-abc": "1234567890",
		"cli --db-password hunter2": "hunter2", "cli --api-key=k9x8": "k9x8", "curl --cookie 'a=b1; c=d2'": "b1; c=d2",
		"SESSION_COOKIE=abc123": "abc123", `"set-cookie": ["a=b1; c=d2"]`: "b1; c=d2", "aws_secret_access_key   " + awsSecret: awsSecret,
		"https://app.example.test/claim#k9x8": "k9x8", "postgres://app:k9x8@db/app": "k9x8", "Authorization: token k9x8": "k9x8",
		pemBegin + "\nMIIx9": "MIIx9",
	} {
		if strings.Contains(forgeredact.Secrets(in), secret) {
			t.Fatalf("forge/pkg/redact no longer takes %q from %q: this list is out of date", secret, in)
		}
		if got := redactTwice(t, in); strings.Contains(got, secret) || !strings.Contains(got, Credential) {
			t.Errorf("Redact(%q) = %q", in, got)
		}
	}
}

func TestRedact_UnterminatedCredentialContainers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, key, value string }{
		{"list", `"api_key": `, "[\n  \"k-1\",\n  \"k-2\""},
		{"object", `"credentials": `, "{\n  \"prod\": \"k-1\",\n  \"dev\": \"k-2\""},
		{"escaped list", `\"tokens\": `, "[\n  \\\"k-1\\\",\n  \\\"k-2\\\""},
		{"nested list", `"passwords": `, "[\n  [\"k-1\"],\n  [\"k-2\"]"},
		{"single line", `"api_key": `, `["k-1", "k-2"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := "Evidence: " + tc.key + tc.value
			if len(in) >= maxStructure {
				t.Fatal("regression must exercise a container below the scan bound")
			}
			if got, want := redactTwice(t, in), "Evidence: "+tc.key+Credential; got != want {
				t.Errorf("Redact(%q) = %q, want %q", in, got, want)
			}
		})
	}
}

func TestRedact_MultilineCredentialExemptions(t *testing.T) {
	t.Parallel()
	for _, quote := range []string{`"`, `'`, `\"`} {
		for _, first := range []string{"none", "${PASSWORD}", "{{ password }}", ""} {
			for _, closed := range []bool{false, true} {
				in := "password=" + quote + first + "\nswordfish"
				want := "password=" + quote + Credential
				if closed {
					in += quote + " n=1"
					want += quote + " n=1"
				}
				if got := redactTwice(t, in); got != want {
					t.Errorf("Redact(%q) = %q, want %q", in, got, want)
				}
			}
		}
		// Exemptions still apply when the entire multiline value is a template.
		in := "password=" + quote + "${PASSWORD}\n${OTHER}" + quote
		if got := redactTwice(t, in); got != in {
			t.Errorf("Redact(%q) = %q, want unchanged", in, got)
		}
	}
}

// What an earlier redaction left is redacted again when an agent quotes it. The
// value it replaced may have had no closing quote, and the text written after it
// is no part of it.
func TestRedact_TextAfterAPlaceholder(t *testing.T) {
	t.Parallel()
	for _, value := range []string{
		"password=\"hunter2", "password: 'hunter2", "{\\\"password\\\": \\\"hunter2", "password=\"correct\nhorse", "X-Api-Key: \"k-1",
		"\"api_key\": [\"k-1\", \"k-2", "\"credentials\": {\"a\": \"k-1", "password=\"hunter2\"", "password=hunter2",
	} {
		once := Redact(value)
		if !strings.Contains(once, Credential) {
			t.Fatalf("Redact(%q) = %q", value, once)
		}
		closing := `"`
		if strings.HasSuffix(once, Credential) {
			// Reattach only a matching closer; another quote is still part
			// of the credential, not prose after an earlier redaction.
			q := strings.LastIndexAny(once, `"'`)
			if q >= 0 {
				start := q
				for start > 0 && once[start-1] == '\\' {
					start--
				}
				closing = once[start : q+1]
			}
		}
		for _, after := range []string{
			"\nThe handler returned 500.\n\nIt \"restarted\", and it's up.", ".\nThe handler returned 500.", "` is in the log.\nThe handler returned 500.",
			closing + ",\"n\":1}\nThe handler returned 500.",
		} {
			in := "`" + once + after
			if got := redactTwice(t, in); got != in {
				t.Errorf("Redact(%q)\n got %q", in, got)
			}
		}
		// Every rule still reads it, after a closing code span.
		if got, want := redactTwice(t, "`"+once+"` and token=k-9\nfrom jane@example.com, api_key: \"k-8\""), "`"+once+"` and token=[credential]\nfrom [email], api_key: \"[credential]\""; got != want {
			t.Errorf("after %q\n got %q\nwant %q", once, got, want)
		}
	}
	// With more of the value beside it, a placeholder is not all of it.
	if got, want := redactTwice(t, "password=\"[credential] correct\nhorse\" n=1"), "password=\"[credential]\" n=1"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRedact_PlaceholderLiteralBoundaries(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ in, want string }{
		{`password="[credential]'hunter2" n=1`, `password="[credential]" n=1`},
		{`password='[credential]"hunter2' n=1`, `password='[credential]' n=1`},
		{`password="[credential]\"hunter2" n=1`, `password="[credential]" n=1`},
		{`password='[credential]\'hunter2' n=1`, `password='[credential]' n=1`},
		{`password=\"[credential]"hunter2\" n=1`, `password=\"[credential]\" n=1`},
		{`password=\"[credential]\\\"hunter2\" n=1`, `password=\"[credential]\" n=1`},
		{"password=\"[credential]`hunter2\" n=1", `password="[credential]" n=1`},
		{"``password=\"[credential]`hunter2\"`` n=1", "``password=\"[credential]\"`` n=1"},
		{"\\`password=\"[credential]`hunter2\" n=1", "\\`password=\"[credential]\" n=1"},
		{"`example` password=\"[credential]`hunter2\" n=1", "`example` password=\"[credential]\" n=1"},
		{"`password=\"[credential]` n=1", "`password=\"[credential]` n=1"},
		{"``password=\"[credential]`` n=1", "``password=\"[credential]`` n=1"},
	} {
		if got := redactTwice(t, tc.in); got != tc.want {
			t.Errorf("Redact(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestRedact_CredentialValuesOverLines(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"quoted value", "password=\"correct\nhorse\" n=1", "password=\"[credential]\" n=1"},
		{"quoted value, single quotes", "password: 'correct\n  horse'\nhost: x", "password: '[credential]'\nhost: x"},
		{"quoted value, from the next line", "password=\"\ncorrect\nhorse\"\nn=1", "password=\"[credential]\"\nn=1"},
		{"quoted value, escaped", "{\\\"password\\\": \\\"correct\nhorse\\\", \\\"n\\\": 1}", "{\\\"password\\\": \\\"[credential]\\\", \\\"n\\\": 1}"},
		{"quoted value, cut short", "password=\"correct\nhorse", "password=\"[credential]"},
		{"element", "<password>correct\nhorse</password> x", "<password>[credential]</password> x"},
		{"element, on lines of its own", "<password>\n  correct\n</password>\nx", "<password>[credential]</password>\nx"},
		{"list, a quote lost", "\"api_key\": [\"k-1, \"k-2\", \"swordfish\"]\nFAIL", "\"api_key\": [credential]"},
		{"object, a quote lost", "\"credentials\": {\"prod\": \"k-1, \"dev\": \"swordfish\"}", "\"credentials\": [credential]"},
		{"list, cut off after a bracket in a value", "\"api_key\": [\n  \"k-1\",\n  \"sword]fish", "\"api_key\": [credential]"},

		{"a string that ends in a name", `log("password: ")` + "\nnext(\"x\")", `log("password: ")` + "\nnext(\"x\")"},
		{"a placeholder in prose", "send <token> with it\nand <token> again", "send <token> with it\nand <token> again"},
		{"an apostrophe in a list", "tokens: [don't retry] now", "tokens: [don't retry] now"},
	} {
		got := redactTwice(t, tc.in)
		if got != tc.want {
			t.Errorf("%s: Redact(%q)\n got %q\nwant %q", tc.name, tc.in, got, tc.want)
		}
		if again := Redact(got); again != got {
			t.Errorf("%s: not idempotent: %q became %q", tc.name, got, again)
		}
	}
}

// A bracket that ends a code span in a sentence opens no list, but a list that
// is quoted or fenced does.
func TestRedact_CredentialContainerMention(t *testing.T) {
	t.Parallel()
	for _, in := range []string{
		"The log ends at `token: [`, then nothing was written.\nThe worker had restarted.",
		"The output stops at `\"api_key\": [`.\n\nThe handler didn't answer, and returned 500 to [email].\n\n- `a.go:12` is next",
	} {
		if got := redactTwice(t, in); got != in {
			t.Errorf("Redact(%q) = %q, want no change", in, got)
		}
	}
	for name, in := range map[string]string{
		"fence":                     "The log ends here:\n```\n\"api_key\": [\n\"swordfish\",\n```\nswordfish",
		"fence, on one line":        "The log ends at ```\"api_key\": [``` swordfish",
		"quote":                     "> The log ends at\n> \"api_key\": [\n> \"swordfish\",",
		"code font, alone":          "`api_key: [`\nswordfish horse",
		"code font, values":         "The log ends at `api_key: [`\nswordfish",
		"code font, quoted values":  "The log ends at `api_key: [`\n`\"swordfish\", \"horse\"`",
		"code font, values in list": "The log ends at `api_key: [`:\n\n- swordfish\n- horse",
		"code font, words in list":  "The log ends at `api_key: [` and goes on.\n\n- correct swordfish horse",
		"code font, words quoted":   "The log ends at `api_key: [` and goes on.\n> correct swordfish horse",
		"code font, then a fence":   "The log ends at `api_key: [` and goes on.\n\nThe rest of it:\n```\ncorrect swordfish horse",
		"code font, value beside":   "The log ends at `api_key: [` swordfish",
		"code font, values within":  "The log ends at `api_key: [\"swordfish\", `",
		"code font, value in prose": "The log ends at `api_key: [` and the rest of the output is swordfish9 again",
	} {
		if got := redactTwice(t, in); strings.Contains(got, "swordfish") {
			t.Errorf("%s: Redact(%q) = %q", name, in, got)
		}
	}
}

func TestRedact_TemplateDefaults(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"password=${DB_PASSWORD:-hunter2}":             "password=[credential]}",
		`password: "${DB_PASSWORD:-hunter2}"`:          `password: "[credential]"`,
		"password=${DB_PASSWORD:-}":                    "password=${DB_PASSWORD:-}",
		"password=${DB_PASSWORD:-${OTHER}}":            "password=${DB_PASSWORD:-${OTHER}}",
		"password=${DB_PASSWORD:-${OTHER:-hunter2}}":   "password=[credential]}}",
		"token=${TOKEN:?required} max_tokens=${N:-64}": "token=${TOKEN:?required} max_tokens=${N:-64}",
	} {
		if got := redactTwice(t, in); got != want {
			t.Errorf("Redact(%q)\n got %q\nwant %q", in, got, want)
		}
	}
}

func TestRedact_PlainWordsInYAML(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, in, want string }{
		{"map", "credentials:\n  user: bob\n  password: swordfish\nhost: x", "credentials:\n  user: bob\n  password: [credential]\nhost: x"},
		{"list", "api_keys:\n  - swordfish\n  - correct-horse\nhost: x", "api_keys:\n  - [credential]\n  - [credential]\nhost: x"},
		{"value", "db_password:\n  value: swordfish", "db_password:\n  value: [credential]"},

		{"a schema", "api_key:\n  in: header\n  name: Authorization\n  type: string", "api_key:\n  in: header\n  name: Authorization\n  type: string"},
		{"names of secrets", "secrets:\n  - database-url\n  - app-token\n", "secrets:\n  - database-url\n  - app-token\n"},
		{"names of variables", "passwords:\n  - DB_PASSWORD\n", "passwords:\n  - DB_PASSWORD\n"},
		{"a markdown list", "Tokens:\n- refresh\n- access\n", "Tokens:\n- refresh\n- access\n"},
	} {
		if got := redactTwice(t, tc.in); got != tc.want {
			t.Errorf("%s: Redact(%q)\n got %q\nwant %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestRedact_OversizedCredentialContainers(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, key, open, item, close string }{
		{"list", `"api_key": `, "[", "  \"k-2\",\n", "]"},
		{"object", `"credentials": `, "{", "  \"prod\": \"k-2\",\n", "}"},
		{"escaped list", `\"tokens\": `, "[", "  \\\"k-2\\\",\n", "]"},
		{"unterminated", `"passwords": `, "[", "  \"k-2\",\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := "Evidence: " + tc.key + tc.open + "\n" + strings.Repeat(tc.item, maxStructure/len(tc.item)+1) + tc.close + "\ntrailing text"
			want := "Evidence: " + tc.key + Credential
			if got := redactTwice(t, in); got != want {
				t.Errorf("oversized container was not omitted: %q", got)
			}
		})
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
		"api_keys":      []any{"k-1", "da39a3ee5e6b4b0d3255bfef95601890afd80709", map[string]any{"prod": []any{"k-2", int64(7731), true, nil, ""}}},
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
		"nested":      []any{"at [ip]", map[string]any{"token": map[string]any{"a": "[credential]"}}},
		"api_keys":    []any{"[credential]", "[credential]", map[string]any{"prod": []any{"[credential]", "[credential]", true, nil, ""}}},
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

// A name says what a value is, at any depth and in any of the shapes a request
// or a command line is written in.
func TestValue_NamedCredentials(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		in, want any
	}{
		{"list", map[string]any{"api_key": []any{"k-1"}}, map[string]any{"api_key": []any{Credential}}},
		{"header list", map[string]any{"Authorization": []any{"k-1", "Bearer 0b0c"}}, map[string]any{"Authorization": []any{Credential, Credential}}},
		{"nested map", map[string]any{"secret": map[string]any{"db": map[string]any{"value": "k-1", "n": 7731.0}}}, map[string]any{"secret": map[string]any{"db": map[string]any{"value": Credential, "n": Credential}}}},
		{"bytes", map[string]any{"token": []any{[]byte("k-1")}}, map[string]any{"token": []any{[]byte(Credential)}}},
		{"plural", map[string]any{"cookies": []any{"abc"}, "passwords": "x1"}, map[string]any{"cookies": []any{Credential}, "passwords": Credential}},
		{"header pair", map[string]any{"headers": []any{map[string]any{"name": "Authorization", "value": "k-1"}, map[string]any{"name": "Host", "value": "x-1"}}}, map[string]any{"headers": []any{map[string]any{"name": "Authorization", "value": Credential}, map[string]any{"name": "Host", "value": "x-1"}}}},
		{"header pair as a list", []any{[]any{"X-Api-Key", "k-1"}}, []any{[]any{"X-Api-Key", Credential}}},
		{"arguments", []any{"app", "--password", "hunter2", "--token", "--env", "prod"}, []any{"app", "--password", Credential, "--token", "--env", "prod"}},
		{"arguments, -p", []any{"sshpass", "-p", "hunter2", "ssh"}, []any{"sshpass", "-p", Credential, "ssh"}},
		{"arguments, other -p", []any{"mkdir", "-p", "a1"}, []any{"mkdir", "-p", "a1"}},
		{"phones", map[string]any{"phone": []any{"4155550123"}}, map[string]any{"phone": []any{Phone}}},
		{"counts and placeholders", map[string]any{"max_tokens": 4096.0, "secrets": int64(2), "token": []any{"$TOKEN", "missing", "[credential]"}}, map[string]any{"max_tokens": 4096.0, "secrets": int64(2), "token": []any{"$TOKEN", "missing", "[credential]"}}},
		{"header names", map[string]any{"allow": []any{"Authorization", "Content-Type"}}, map[string]any{"allow": []any{"Authorization", "Content-Type"}}},
	} {
		got := Value(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Value(%v)\n got %v\nwant %v", tc.name, tc.in, got, tc.want)
		}
		if again := Value(got); !reflect.DeepEqual(again, got) {
			t.Errorf("%s: not idempotent: %v became %v", tc.name, got, again)
		}
	}
}

func TestRedactAdded(t *testing.T) {
	t.Parallel()
	body := strings.Repeat("Ab3+", 16) + "\n" + "Zz==\n"
	key := pemBegin + "\n" + body + pemEnd
	const base = "# Page\nAsk oncall@acme.example or 203.0.113.7.\nExample: password=hunter2\n## End\nBye."
	for _, tc := range []struct{ name, base, in, want string }{
		{"nothing added", base, base, base},
		{"key added", base, strings.Replace(base, "## End", key+"\n## End", 1), strings.Replace(base, "## End", Credential+"\n## End", 1)},
		{"key added, no end line", base, strings.Replace(base, "## End", pemBegin+"\n"+body+"## End", 1), strings.Replace(base, "## End", Credential+"\n## End", 1)},
		{"key whose first line the page had", base + "\n" + pemBegin, base + "\n" + key, base + "\n" + Credential},
		{"key whose body the page had", base + "\n" + body, base + "\n" + key, base + "\n" + Credential},
		{"key added, CRLF", "a\r\nb", "a\r\n" + strings.ReplaceAll(key, "\n", "\r\n") + "\r\nb", "a\r\n" + Credential + "\r\nb"},
		{"value on a line that changed", base, base + " Now password=hunter3, a@example.com", base + " Now password=[credential], [email]"},
		{"empty base", "", "a@example.com\n" + key, Email + "\n" + Credential},
	} {
		if got := RedactAdded(tc.in, tc.base); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
	if got, want := RedactCredentials("a@example.com +14155550123 203.0.113.7 password=x1 "+key), "a@example.com +14155550123 203.0.113.7 password=[credential] "+Credential; got != want {
		t.Errorf("RedactCredentials = %q, want %q", got, want)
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
		"flags": "--password ", "short flags": "curl -u ", "lists": `"token":[`, "objects": `"token":{"a":`, "pem ends": pemEnd + "\n", "pem lines": "Ab3+\n", "yaml": "token:\n", "yaml block": "token: |\n ", "defaults": "${a:-", "mentions": "a log ends at `token: [` ", "open quotes": "token=\"\n", "elements": "<token>\n", "backslashes": `\`, "escaped quotes": `\"`,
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
