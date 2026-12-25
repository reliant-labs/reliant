// Copyright (c) 2026 Reliant Labs
package memory_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/memory"
)

func TestValidNamespace(t *testing.T) {
	for name, want := range map[string]bool{
		"general": true, "pr-review": true, "gtm": true, "a": true, "x9-y": true,
		"a" + strings.Repeat("b", 31): true, "a" + strings.Repeat("b", 32): false,
		"": false, "GTM": false, "9gtm": false, "-gtm": false, "g_tm": false, "gtm ": false, "gmt.x": false,
	} {
		require.Equalf(t, want, memory.ValidNamespace(name), "%q", name)
	}
}

func TestBuiltinNamespaces(t *testing.T) {
	seen := map[string]bool{}
	for _, b := range memory.BuiltinNamespaces() {
		require.True(t, memory.ValidNamespace(b.Name), b.Name)
		require.False(t, seen[b.Name], "named twice: %s", b.Name)
		require.NotEmpty(t, b.DisplayName)
		seen[b.Name] = true
	}
	for _, n := range []string{memory.NamespaceGeneral, memory.NamespaceRoutine, memory.NamespacePRReview, memory.NamespaceGTM, memory.NamespaceSEO} {
		require.True(t, memory.IsBuiltinNamespace(n), n)
	}
	require.False(t, memory.IsBuiltinNamespace("my-workflow"))
	require.Equal(t, memory.NamespaceGeneral, memory.BuiltinNamespaces()[0].Name, "General is listed first")
}

func TestResolvePolicy(t *testing.T) {
	cases := []struct {
		name    string
		spec    memory.PolicySpec
		want    memory.Policy
		wantErr string
	}{
		{name: "nothing declared is general", spec: memory.PolicySpec{}, want: memory.DefaultPolicy()},
		{name: "shorthand writes it and reads it then general", spec: memory.PolicySpec{Namespace: "gtm"},
			want: memory.Policy{Read: []string{"gtm", "general"}, Write: "gtm"}},
		{name: "shorthand general is general only", spec: memory.PolicySpec{Namespace: "general"}, want: memory.DefaultPolicy()},
		{name: "strict isolation", spec: memory.PolicySpec{Read: []string{"gtm"}, Write: "gtm"},
			want: memory.Policy{Read: []string{"gtm"}, Write: "gtm"}},
		{name: "read alone writes its first", spec: memory.PolicySpec{Read: []string{"seo", "general"}},
			want: memory.Policy{Read: []string{"seo", "general"}, Write: "seo"}},
		{name: "write must be read", spec: memory.PolicySpec{Read: []string{"general"}, Write: "gtm"}, wantErr: "must contain"},
		{name: "namespace and write disagree", spec: memory.PolicySpec{Namespace: "gtm", Write: "seo"}, wantErr: "disagree"},
		{name: "a bad name", spec: memory.PolicySpec{Namespace: "GTM"}, wantErr: "not a namespace"},
		{name: "a repeated read", spec: memory.PolicySpec{Read: []string{"gtm", "gtm"}}, wantErr: "twice"},
		{name: "too many reads", spec: memory.PolicySpec{Read: []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"}}, wantErr: "at most 8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := memory.ResolvePolicy(tc.spec)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestContentHashNormalises(t *testing.T) {
	require.Equal(t, memory.ContentHash("Prod DB", "is  PG16"), memory.ContentHash(" prod db ", "IS PG16\n"))
	require.Equal(t, memory.ContentHash("Café", "x"), memory.ContentHash("Cafe\u0301", "x"), "NFC")
	require.NotEqual(t, memory.ContentHash("a", "b c"), memory.ContentHash("a b", "c"), "subject and body stay apart")
	require.Len(t, memory.ContentHash("a", "b"), 64)
}

func TestCitationValidate(t *testing.T) {
	ok := []memory.Citation{
		{Kind: memory.CiteCode, Ref: map[string]any{"repo_key": "github.com/acme/api", "path": "a.go", "line_start": 3, "line_end": 9}},
		{Kind: memory.CiteObs, Ref: map[string]any{"env": "prod", "service": "checkout-api", "endpoint": "POST /v1/checkout"}},
		{Kind: memory.CiteURL, Ref: map[string]any{"url": "https://docs.example.com/x"}},
		{Kind: memory.CitePR, Ref: map[string]any{"repo": "acme/api", "number": 42}},
	}
	for _, c := range ok {
		require.NoError(t, c.Validate(), c.Kind)
	}
	bad := []memory.Citation{
		{Kind: "magic", Ref: map[string]any{}},
		{Kind: memory.CiteCode, Ref: map[string]any{"path": "a.go"}},
		{Kind: memory.CiteCode, Ref: map[string]any{"repo_key": "r", "path": "a.go", "line_start": 9, "line_end": 3}},
		{Kind: memory.CiteURL, Ref: map[string]any{"url": "http://insecure.example.com"}},
		{Kind: memory.CiteChat, Ref: map[string]any{}},
	}
	for _, c := range bad {
		require.Error(t, c.Validate(), c.Kind)
	}
}
