package mcp

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/config"
)

// uv 0.14 refuses --native-tls ("unexpected argument") and exits before the
// server starts, so a uvx server must reach uv with its args as configured.
// The OS trust store is asked for through the environment instead, under the
// name each uv version reads.
func TestClient_UVXGetsItsArgsAsConfiguredAndSystemCertsByEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake uvx is a shell script")
	}
	bin := t.TempDir()
	record := filepath.Join(t.TempDir(), "uvx.txt")
	script := "#!/bin/sh\n{ printf 'ARGS %s\\n' \"$*\"; env | grep '^UV_'; } > \"$UVX_RECORD\"\nexit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(bin, "uvx"), []byte(script), 0o755))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("UVX_RECORD", record)
	t.Setenv("UV_NATIVE_TLS", "")
	os.Unsetenv("UV_NATIVE_TLS") //nolint:errcheck // t.Setenv restores it
	t.Setenv("UV_SYSTEM_CERTS", "")
	os.Unsetenv("UV_SYSTEM_CERTS") //nolint:errcheck // t.Setenv restores it
	t.Setenv("UV_TLS_CA_STORE", "")
	os.Unsetenv("UV_TLS_CA_STORE") //nolint:errcheck // t.Setenv restores it

	launch := func(t *testing.T, env ...string) []string {
		t.Helper()
		require.NoError(t, os.Remove(record), "fresh record") // created below by the fake uvx
		c, err := NewClient("uv-server", config.MCPServer{Type: config.MCPStdio, Command: "uvx", Args: []string{"pkg==1.0.0", "--flag"}, Env: env})
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close() })
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.Error(t, c.Initialize(ctx), "the fake uvx exits without serving")
		got, err := os.ReadFile(record)
		require.NoError(t, err, "uvx was not started")
		return strings.Split(strings.TrimSpace(string(got)), "\n")
	}
	require.NoError(t, os.WriteFile(record, nil, 0o600))

	lines := launch(t)
	assert.Equal(t, "ARGS pkg==1.0.0 --flag", lines[0])
	assert.Contains(t, lines, "UV_SYSTEM_CERTS=1")
	assert.Contains(t, lines, "UV_NATIVE_TLS=1")

	// A store the server's config chooses is kept.
	require.NoError(t, os.WriteFile(record, nil, 0o600))
	lines = launch(t, "UV_TLS_CA_STORE=bundled")
	assert.Equal(t, "ARGS pkg==1.0.0 --flag", lines[0])
	assert.Contains(t, lines, "UV_TLS_CA_STORE=bundled")
	assert.NotContains(t, lines, "UV_SYSTEM_CERTS=1")
	assert.NotContains(t, lines, "UV_NATIVE_TLS=1")
}
