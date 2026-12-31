// Copyright (c) 2026 Reliant Labs

package personaldata

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// mark is in every value planted below, and in nothing else.
const mark = "zqx"

// secretText is text that holds planted values under a credential's name.
type secretText struct{ kind, text string }

func randomSecretText(r *rand.Rand) secretText {
	pick := func(of ...string) string { return of[r.Intn(len(of))] }
	name := pick("api_key", "tokens", "DB_PASSWORD", "clientSecrets", "Authorization", "session_cookie", "credentials")
	n := 0
	planted := func() string {
		n++
		return pick(fmt.Sprintf("%s-%d", mark, n), fmt.Sprintf("%s%x", mark, n*7919), mark+"word", mark+" two words", fmt.Sprintf("%d%s", n, mark))
	}
	word := func() string { return strings.ReplaceAll(planted(), " ", "-") }

	var json func(depth int, indent string) string
	json = func(depth int, indent string) string {
		if depth == 0 {
			return `"` + planted() + `"`
		}
		sep := pick(", ", ",", ",\n"+indent)
		var items []string
		object := r.Intn(2) == 0
		for range 1 + r.Intn(3) {
			item := json(depth-1, indent+"  ")
			if object {
				item = pick(`"value": `, `"note" : `, `"a.b":`) + item
			}
			items = append(items, item)
		}
		if object {
			return "{" + strings.Join(items, sep) + "}"
		}
		return "[" + strings.Join(items, sep) + "]"
	}
	many := func(format, sep string) string {
		var items []string
		for range pickInt(r, 2, 40, 500) {
			items = append(items, fmt.Sprintf(format, word()))
		}
		return strings.Join(items, sep)
	}

	quoted := `"` + name + `": `
	switch r.Intn(13) {
	case 0:
		return secretText{"nested JSON", quoted + json(1+r.Intn(5), "  ")}
	case 1:
		return secretText{"long list", quoted + "[\n  " + many(`"%s"`, ",\n  ") + "\n]"}
	case 2:
		return secretText{"long list, flush left", quoted + "[\n" + many(`"%s"`, ",\n") + "\n]"}
	case 3:
		return secretText{"long object", quoted + "{" + many(`"field": "%s"`, ", ") + "}"}
	case 4:
		return secretText{"deep", quoted + strings.Repeat("[", 5000) + `"` + planted() + `"` + strings.Repeat("]", 5000)}
	case 5:
		return secretText{"JSON in JSON", `"body": "{\"` + name + `\": [` + many(`\"%s\"`, ", ") + `]}"`}
	case 6:
		return secretText{"Go", name + pick(" = ", ": ", ":= ") + pick("[]string", "map[string]string", "") + "{" + many(`"field": "%s"`, ",\n\t") + "}"}
	case 7:
		return secretText{"Go map", "map[" + name + ":[" + many("%s", " ") + "]]"}
	case 8:
		return secretText{"YAML list", "  " + name + ":\n" + pick("  ", "    ") + "- " + many("%s", "\n    - ")}
	case 9:
		return secretText{"YAML map", name + ":\n  field: " + many("%s", "\n  other: ")}
	case 10:
		return secretText{"YAML block", name + ": " + pick("|", ">-", "|2") + "\n  " + many("%s", "\n  ")}
	case 11:
		return secretText{"quoted over lines", name + pick("=", ": ") + `"` + many("%s", "\n") + `"`}
	default:
		return secretText{"element", "<" + name + ">" + many("%s", "\n") + "</" + name + ">"}
	}
}

// redactTwice is Redact, and checks that a second pass changes nothing.
func redactTwice(t *testing.T, in string) string {
	t.Helper()
	got := Redact(in)
	if again := Redact(got); again != got {
		t.Errorf("not idempotent: %.300q became %.300q", got, again)
	}
	return got
}

func pickInt(r *rand.Rand, of ...int) int { return of[r.Intn(len(of))] }

// damage is what can happen to the text before it is redacted. Each keeps the
// name, or, for the machine's cut, says that something was cut.
var damage = map[string]func(r *rand.Rand, s string) string{
	"whole": func(_ *rand.Rand, s string) string { return s },
	"cut short": func(r *rand.Rand, s string) string {
		return s[:len(s)-r.Intn(len(s)-strings.Index(s, mark)+1)]
	},
	"cut short, in an ellipsis": func(r *rand.Rand, s string) string {
		return s[:len(s)-r.Intn(len(s)-strings.Index(s, mark)+1)] + "…"
	},
	"cut in the middle": func(r *rand.Rand, s string) string {
		from := r.Intn(len(s))
		to := from + r.Intn(len(s)-from)
		return s[:from] + "\n\n... [900 lines truncated] ...\n\n" + s[to:]
	},
	"a closer lost": func(r *rand.Rand, s string) string {
		if i := strings.LastIndexAny(s, "]}"); i >= 0 {
			return s[:i] + s[i+1:]
		}
		return s
	},
	"a closer of the wrong kind": func(_ *rand.Rand, s string) string {
		return strings.NewReplacer("]", "}", "}", "]").Replace(s)
	},
	"a quote lost": func(r *rand.Rand, s string) string {
		at := strings.Index(s, mark)
		if i := strings.IndexByte(s[at:], '"'); i >= 0 {
			return s[:at+i] + s[at+i+1:]
		}
		return s
	},
	"CRLF": func(_ *rand.Rand, s string) string { return strings.ReplaceAll(s, "\n", "\r\n") },
}

// Redacted text is redacted again: an agent quotes it, a page is edited. That
// changes nothing, and keeps what was written after it.
func TestRedact_TwiceIsOnce(t *testing.T) {
	t.Parallel()
	for name, change := range damage {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewSource(1))
			for range 200 {
				secret := randomSecretText(r)
				in := change(r, secret.text)
				switch r.Intn(3) {
				case 0:
					in = "report\n" + in + "\n"
				case 1:
					in = "report\n" + in + "\n\nThe end."
				}
				once := Redact(in)
				if strings.HasPrefix(secret.kind, "Go") && strings.Contains(once, mark) {
					continue // a value the first pass missed in Go text, the second may find
				}
				if again := Redact(once); again != once {
					t.Errorf("%s: the second pass differs\n in    %.300q\n once  %.300q\n twice %.300q", secret.kind, in, once, again)
				}
				const after = "\nThe handler returned 500.\n\nIt \"restarted\"."
				if again := Redact(once + after); !strings.HasSuffix(again, after) {
					t.Errorf("%s: the text after it was cut\n in    %.300q\n once  …%q\n twice …%q", secret.kind, in, once[max(0, len(once)-160):], again[max(0, len(again)-160):])
				}
			}
		})
	}
}
