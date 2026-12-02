package cli

import (
	"slices"
	"strings"
	"testing"
)

func TestResolveNewEnvs(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		changed   bool
		values    []string
		kind      string
		claimable bool
		want      []string // nil: every env, as before the flag
		wantErr   string
	}{
		{name: "unset keeps every env", want: nil},
		{name: "unset with claimable", claimable: true, want: nil},
		{name: "every env", changed: true, values: []string{"dev", "staging", "prod"}, want: []string{"staging", "prod"}},
		{name: "dev alone", changed: true, values: []string{"dev"}, want: []string{}},
		{name: "promotion order, case and space", changed: true, values: []string{" Prod", "dev "}, want: []string{"prod"}},
		{name: "duplicates collapse", changed: true, values: []string{"dev", "staging", "staging"}, want: []string{"staging"}},
		{name: "claimable with prod", changed: true, values: []string{"dev", "prod"}, claimable: true, want: []string{"prod"}},
		{name: "explicit service kind", changed: true, values: []string{"dev"}, kind: "service", want: []string{}},
		{name: "dev is required", changed: true, values: []string{"staging", "prod"}, wantErr: "--envs must include dev"},
		{name: "empty value", changed: true, values: []string{""}, wantErr: "--envs must include dev"},
		{name: "unknown env", changed: true, values: []string{"dev", "production"}, wantErr: `--envs "production"`},
		{name: "claimable without prod", changed: true, values: []string{"dev", "staging"}, claimable: true, wantErr: "--claimable"},
		{name: "site kind", changed: true, values: []string{"dev"}, kind: "site", wantErr: "--kind site"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := resolveNewEnvs(tc.changed, tc.values, tc.kind, tc.claimable)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if (got == nil) != (tc.want == nil) || !slices.Equal(got, tc.want) {
				t.Errorf("envs = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestProjectNewHasEnvsFlag(t *testing.T) {
	t.Parallel()
	f := newNewCmd().Flags().Lookup("envs")
	if f == nil {
		t.Fatal("`forge project new` has no --envs flag")
	}
	if f.DefValue != "[]" {
		t.Errorf("--envs default = %q, want unset (every env)", f.DefValue)
	}
}
