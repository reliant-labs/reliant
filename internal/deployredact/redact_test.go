package deployredact

import (
	"encoding/json"
	"strings"
	"testing"
)

const token = "rcl_8Q2v7mWbX1kZcYt4pLrN0eHs9aGfDjKuVoIqTyRwEzM"

func TestText(t *testing.T) {
	t.Setenv(ControlPlaneTokenEnv, "rlat_fromTheEnvironment42")
	Secret("rlat_anonymousAccessToken")
	Secret("short") // ignored: would match ordinary words
	for _, c := range []struct{ in, want string }{
		{"  Claim:  https://app.reliant.dev/claim#" + token + "\n", "  Claim:  " + ClaimLink + "\n"},
		{`{"claim_url": "https://app.reliant.dev/claim#` + token + `"}`, `{"claim_url": "` + ClaimLink + `"}`},
		{"claim=https://app.reliant.dev/claim#rcl_9f3KQe next: …", "claim=" + ClaimLink + " next: …"},
		{"the token " + token + " alone", "the token rcl_" + Redacted + " alone"},
		{"Authorization: Bearer abc.def-ghi_jkl", "Authorization: Bearer " + Redacted},
		{"FORGE_CONTROL_PLANE_TOKEN=abc123xyz forge env deploy", "FORGE_CONTROL_PLANE_TOKEN=" + Redacted + " forge env deploy"},
		{"used rlat_fromTheEnvironment42 and rlat_anonymousAccessToken", "used " + Redacted + " and " + Redacted},
		{"a short word and a plain https://app.reliant.dev/claim page", "a short word and a plain https://app.reliant.dev/claim page"},
	} {
		if got := Text(c.in); got != c.want {
			t.Errorf("Text(%q)\n  = %q\nwant %q", c.in, got, c.want)
		}
	}
}

// A redacted JSON document is still JSON.
func TestTextKeepsJSONValid(t *testing.T) {
	doc, _ := json.Marshal(map[string]string{"claim_url": "https://app.reliant.dev/claim#" + token, "auth": "Bearer abcdefghij"})
	out := Text(string(doc))
	if !json.Valid([]byte(out)) || strings.Contains(out, token) || strings.Contains(out, "abcdefghij") {
		t.Errorf("Text(%s) = %s", doc, out)
	}
}
