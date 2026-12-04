package cli

import (
	"strings"
	"testing"
)

func TestResolveNewAuthMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		changed   bool
		value     string
		kind      string
		frontends []string
		want      string
		wantErr   string
	}{
		// Not passed: "" keeps today's default whatever else is set.
		{name: "unset", want: ""},
		{name: "unset with a frontend", frontends: []string{"web"}, want: ""},
		{name: "none", changed: true, value: "none", frontends: []string{"web"}, want: authModeNone},
		{name: "native", changed: true, value: "native", frontends: []string{"web"}, want: authModeNative},
		{name: "case and space", changed: true, value: " None ", frontends: []string{"web"}, want: authModeNone},
		{name: "explicit service kind", changed: true, value: "none", kind: "service", frontends: []string{"web"}, want: authModeNone},
		// none with no frontend is what such a project gets anyway.
		{name: "none without a frontend", changed: true, value: "none", want: authModeNone},
		{name: "unknown value", changed: true, value: "jwt", frontends: []string{"web"}, wantErr: `invalid --auth-mode "jwt"`},
		{name: "empty value", changed: true, value: "", frontends: []string{"web"}, wantErr: "invalid --auth-mode"},
		{name: "site kind", changed: true, value: "none", kind: "site", wantErr: "--kind site has none to pick"},
		{name: "cli kind", changed: true, value: "none", kind: "cli", wantErr: "--kind cli has none to pick"},
		{name: "native needs a frontend", changed: true, value: "native", wantErr: "--auth-mode native needs a --frontend"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := resolveNewAuthMode(tc.changed, tc.value, tc.kind, tc.frontends)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("mode = %q, want %q", got, tc.want)
			}
		})
	}
}

// The --auth-mode flag parses on the real command, so `forge start app` and
// the skills can advertise it.
func TestProjectNewHasAuthModeFlag(t *testing.T) {
	t.Parallel()
	f := newNewCmd().Flags().Lookup("auth-mode")
	if f == nil {
		t.Fatal("`forge project new` has no --auth-mode flag")
	}
	if f.DefValue != "" {
		t.Errorf("--auth-mode defaults to %q: it must stay optional, with today's behaviour as the default", f.DefValue)
	}
}

// project new always says which sign-in system it scaffolded, and names the
// flag that picks the other.
func TestNewAuthSummary(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		mode        string
		hasFrontend bool
		signInOff   bool
		want        []string
	}{
		{"", true, false, []string{"native sign-in", "--auth-mode none"}},
		{authModeNative, true, false, []string{"native sign-in", "--auth-mode none"}},
		{authModeNone, true, false, []string{"Auth: none", "auth_required: false", "401"}},
		{"", false, false, []string{"no sign-in system", "no login broker", "auth_required: false"}},
		{authModeNone, false, false, []string{"no sign-in system"}},
		{"", true, true, []string{"--disable sign_in", "no identity, dev IdP, login broker", "fails closed"}},
		{"", false, true, []string{"no sign-in system"}},
		// --auth-mode none says more than --disable sign_in: the frontend is public.
		{authModeNone, true, true, []string{"Auth: none"}},
	} {
		got := newAuthSummary(tc.mode, tc.hasFrontend, tc.signInOff)
		for _, w := range tc.want {
			if !strings.Contains(got, w) {
				t.Errorf("newAuthSummary(%q, %v, %v) = %q, want it to mention %q", tc.mode, tc.hasFrontend, tc.signInOff, got, w)
			}
		}
	}
}

func TestDisablesSignIn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		disable []string
		want    bool
	}{
		{nil, false},
		{[]string{"ci", "deploy"}, false},
		{[]string{"sign_in"}, true},
		{[]string{"ci", " Sign_In "}, true},
	} {
		if got := disablesSignIn(tc.disable); got != tc.want {
			t.Errorf("disablesSignIn(%q) = %v, want %v", tc.disable, got, tc.want)
		}
	}
}
