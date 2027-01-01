package release

import (
	"strings"
	"testing"
)

func TestValidateAssociatedDomain(t *testing.T) {
	for _, ok := range []string{"app.acme.example", "acme.example", "a-b.c1.example.co", "x.io"} {
		if err := ValidateAssociatedDomain(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"", "localhost", "https://app.acme.example", "app.acme.example:8443", "app.acme.example/path",
		"*.acme.example", "App.Acme.Example", "10.0.0.1", "acme.example.", "-a.acme.example", "a_b.acme.example",
	} {
		if err := ValidateAssociatedDomain(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestParseUniversalLink(t *testing.T) {
	host, path, err := ParseUniversalLink("https://links.acme.dev/auth/handoff/callback")
	if err != nil || host != "links.acme.dev" || path != "/auth/handoff/callback" {
		t.Fatalf("got %q %q %v", host, path, err)
	}
	for link, want := range map[string]string{
		"http://links.acme.dev/cb":       "exact https URL",
		"https://links.acme.dev/cb?x=1":  "exact https URL",
		"https://links.acme.dev/cb#f":    "exact https URL",
		"https://u@links.acme.dev/cb":    "exact https URL",
		"https://links.acme.dev:8443/cb": "has a port",
		"https://localhost/cb":           "bare lowercase hostname",
		"https://10.0.0.1/cb":            "bare lowercase hostname",
		"https://Links.Acme.Dev/cb":      "bare lowercase hostname",
		"https://links.acme.dev":         "names no path",
		"https://links.acme.dev/":        "names no path",
		"https://*.acme.dev/cb":          "exact https URL",
		"":                               "exact https URL",
		"com.acme.mobile:/auth/cb":       "exact https URL",
	} {
		if _, _, err := ParseUniversalLink(link); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: err = %v, want one containing %q", link, err, want)
		}
	}
}
