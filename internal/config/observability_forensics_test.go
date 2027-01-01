package config

import "testing"

// observability.forensics defaults on; only an explicit false turns the
// generated forensics capture off.
func TestObservabilityForensics(t *testing.T) {
	for src, want := range map[string]bool{
		"name: shop\n": true,
		"name: shop\nobservability: {forensics: true}\n":  true,
		"name: shop\nobservability: {forensics: false}\n": false,
		"name: shop\nobservability: {log_level: info}\n":  true,
	} {
		cfg, err := loadIn(t, src)
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		if got := cfg.Observability.ForensicsEnabled(); got != want {
			t.Errorf("%q: ForensicsEnabled() = %v, want %v", src, got, want)
		}
	}
}

// observability.forensics_requests loads, under the strict key check, one
// version before anything reads it, and changes nothing about forensics.
func TestObservabilityAcceptsForensicsRequests(t *testing.T) {
	for src, want := range map[string]struct{ set, value, forensics bool }{
		"name: shop\nobservability: {log_level: info}\n":                            {false, false, true},
		"name: shop\nobservability: {forensics_requests: true}\n":                   {true, true, true},
		"name: shop\nobservability: {forensics_requests: false}\n":                  {true, false, true},
		"name: shop\nobservability: {forensics: false, forensics_requests: true}\n": {true, true, false},
	} {
		cfg, err := loadIn(t, src)
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		got := cfg.Observability.ForensicsRequests
		if (got != nil) != want.set || (got != nil && *got != want.value) {
			t.Errorf("%q: ForensicsRequests = %v, want set %v, value %v", src, got, want.set, want.value)
		}
		if on := cfg.Observability.ForensicsEnabled(); on != want.forensics {
			t.Errorf("%q: ForensicsEnabled() = %v, want %v", src, on, want.forensics)
		}
	}
	if _, err := loadIn(t, "name: shop\nobservability: {forensics_request: false}\n"); err == nil {
		t.Error("a mistyped key must still be refused")
	}
}
