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

	"github.com/reliant-labs/reliant/internal/projectconfig"
)

// uv 0.14 refuses --native-tls ("unexpected argument") and exits before the
// server starts, so a uvx server must reach uv with its args as configured.
// The OS trust store is asked for through the environment instead, under the
// name each uv version reads.
//
// The fake is chosen through resolveCommand, never by PATH: the finder looks
// in common install paths (/usr/local/bin, ~/.local/bin, ...) first, so a
// real uvx there would otherwise run and reach the network. A decoy uvx in
// one of those paths proves the seam wins.
func TestClient_UVXGetsItsArgsAsConfiguredAndSystemCertsByEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake uvx is a shell script")
	}
	record := filepath.Join(t.TempDir(), "uvx.txt")
	writeScript := func(path, marker string) {
		t.Helper()
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		script := "#!/bin/sh\n{ printf '" + marker + " %s\\n' \"$*\"; env | grep '^UV_'; } > \"$UVX_RECORD\"\nexit 1\n"
		require.NoError(t, os.WriteFile(path, []byte(script), 0o755))
	}

	// The decoy sits where the real finder looks before PATH.
	home := t.TempDir()
	t.Setenv("HOME", home)
	writeScript(filepath.Join(home, ".local", "bin", "uvx"), "DECOY")

	fake := filepath.Join(t.TempDir(), "uvx")
	writeScript(fake, "ARGS")
	prev := resolveCommand
	resolveCommand = func(name string) (string, error) {
		if name != "uvx" {
			t.Errorf("resolved %q, want only uvx", name)
		}
		return fake, nil
	}
	t.Cleanup(func() { resolveCommand = prev })

	t.Setenv("UVX_RECORD", record)
	for _, key := range []string{"UV_NATIVE_TLS", "UV_SYSTEM_CERTS", "UV_TLS_CA_STORE"} {
		t.Setenv(key, "")
		os.Unsetenv(key) //nolint:errcheck // t.Setenv restores it
	}

	launch := func(t *testing.T, env ...string) []string {
		t.Helper()
		require.NoError(t, os.WriteFile(record, nil, 0o600))
		c, err := NewClient("uv-server", projectconfig.MCPServer{Type: projectconfig.MCPStdio, Command: "uvx", Args: []string{"pkg==1.0.0", "--flag"}, Env: env})
		require.NoError(t, err)
		t.Cleanup(func() { _ = c.Close() })
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		require.Error(t, c.Initialize(ctx), "the fake uvx exits without serving")
		got, err := os.ReadFile(record)
		require.NoError(t, err)
		lines := strings.Split(strings.TrimSpace(string(got)), "\n")
		require.NotEmpty(t, lines[0], "uvx was not started")
		return lines
	}

	lines := launch(t)
	assert.Equal(t, "ARGS pkg==1.0.0 --flag", lines[0], "the decoy in a common path ran instead of the fake")
	assert.Contains(t, lines, "UV_SYSTEM_CERTS=1")
	assert.Contains(t, lines, "UV_NATIVE_TLS=1")

	// A store the server's config chooses is kept.
	lines = launch(t, "UV_TLS_CA_STORE=bundled")
	assert.Equal(t, "ARGS pkg==1.0.0 --flag", lines[0])
	assert.Contains(t, lines, "UV_TLS_CA_STORE=bundled")
	assert.NotContains(t, lines, "UV_SYSTEM_CERTS=1")
	assert.NotContains(t, lines, "UV_NATIVE_TLS=1")
}
