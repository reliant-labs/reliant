package obsquery

import (
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/redact"
)

// What the recorder's redaction (observe, error_text.go) does to grouping: an
// error that quotes no credential, or one in a URL, stays the issue it was.
func TestRedactedTextAndGrouping(t *testing.T) {
	fingerprint := func(typ, text string) string {
		attrs := map[string]string{LogKeyError: text}
		if typ != "" { // a record with an error value; else its text was logged as a string
			attrs[LogKeyExceptionType], attrs[LogKeyExceptionMessage] = typ, text
		}
		return ServerFingerprint(ServerErrorRecord{ServiceName: "api", ScopeName: "app", Body: "rpc failed", Attributes: attrs})
	}
	secret := "not-a-real-" + "password"
	for _, tc := range []struct {
		name, typ, text string
		regroups        bool
	}{
		{"no credential", "*errors.errorString", "refresh token: dial tcp 10.0.0.7:5432: connect: connection refused", false},
		{"credential in a URL", "*errors.errorString", "dial postgres://app:" + secret + "@db:5432/orders: refused", false},
		{"no type, SQLSTATE", "", "password=" + secret + ": ERROR: relation does not exist (SQLSTATE 42P01)", false},
		{"typed error", "*pgconn.PgError", "password=" + secret + " refused", false},
		{"generic error, credential outside a URL", "*fmt.wrapError", "login with password=" + secret + " refused", true},
	} {
		red := redact.ErrorText(tc.text)
		if strings.Contains(red, secret) {
			t.Errorf("%s: not redacted: %s", tc.name, red)
		}
		if got := fingerprint(tc.typ, red) != fingerprint(tc.typ, tc.text); got != tc.regroups {
			t.Errorf("%s: regroups = %v, want %v (%s)", tc.name, got, tc.regroups, red)
		}
	}
}
