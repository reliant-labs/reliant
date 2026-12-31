// Copyright (c) 2025 Reliant Labs
package cliconn

import (
	"strings"
	"testing"
)

// TestDeriveGatewayURL pins the host-rewriting rule directly, including the
// env-label cases that must keep working alongside the `api.` fix.
func TestDeriveGatewayURL(t *testing.T) {
	cases := []struct {
		name   string
		server string
		want   string
	}{
		// `api` names the service, so the gateway is its SIBLING, not a
		// prefixed form of it. Verified live: gateway.reliantapi.com resolves,
		// gateway-api.reliantapi.com is NXDOMAIN.
		{"prod api host", "https://api.reliantapi.com", "https://gateway.reliantapi.com"},
		// A leading label that is NOT the service name keeps the prefix form.
		// This is the general rule the `api` case above is the exception to,
		// so it stays covered even though the deployments that originally
		// exercised it (staging, preprod) no longer exist.
		{"non-service label", "https://eu.reliantapi.com", "https://gateway-eu.reliantapi.com"},
		{"deep subdomain", "https://cell-1.reliantapi.com", "https://gateway-cell-1.reliantapi.com"},
		{"apex", "https://reliantapi.com", "https://gateway.reliantapi.com"},
		{"localhost untouched", "http://localhost:3091", "http://localhost:3091"},
		{"loopback untouched", "http://127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"port preserved", "https://api.reliantapi.com:8443", "https://gateway.reliantapi.com:8443"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deriveGatewayURL(tc.server); got != tc.want {
				t.Errorf("deriveGatewayURL(%q) = %q, want %q", tc.server, got, tc.want)
			}
		})
	}
}

func TestDescribeServerNamesTheSource(t *testing.T) {
	cases := []struct {
		name string
		conn *Connection
		want []string
	}{
		{
			name: "flag",
			conn: &Connection{ServerURL: "http://x:1", ServerSource: SourceFlag},
			want: []string{"http://x:1", "--server flag"},
		},
		{
			name: "env",
			conn: &Connection{ServerURL: "http://localhost:3091", ServerSource: SourceEnv},
			want: []string{"http://localhost:3091", "RELIANT_SERVER_URL"},
		},
		{
			name: "default",
			conn: &Connection{ServerURL: "http://localhost:8080", ServerSource: SourceDefault},
			want: []string{"http://localhost:8080", "default", "no --server flag"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.conn.DescribeServer()
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("describeServer() = %q, want it to contain %q", got, want)
				}
			}
		})
	}
}
