// Copyright (c) 2025 Reliant Labs
package mcp

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestMaskSecretValue(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  string
	}{
		{"empty", "", ""},
		{"short is fully masked", "abc123", secretMaskPrefix},
		{"eleven chars is fully masked", "01234567890", secretMaskPrefix},
		{"twelve chars shows the last four", "0123456789ab", secretMaskPrefix + "89ab"},
		{"long token shows the last four", "ghp_abcdefghijklmnopqrstuvwxyz0123456789", secretMaskPrefix + "6789"},
		{"multibyte value masks by character", "ключ-секрет-12345", secretMaskPrefix + "2345"},
		{"braced reference is shown", "${GITHUB_TOKEN}", "${GITHUB_TOKEN}"},
		{"bare reference is shown", "$GITHUB_TOKEN", "$GITHUB_TOKEN"},
		{"bearer reference is shown", "Bearer ${GITHUB_TOKEN}", "Bearer ${GITHUB_TOKEN}"},
		{"two references are shown", "${USER}:${PASS}", "${USER}:${PASS}"},
		{"reference with a literal prefix is masked", "ghp_literal0123${SUFFIX}", secretMaskPrefix + "FIX}"},
		{"reference with a default is masked", "${TOKEN:-sk-live-0123456789}", secretMaskPrefix + "789}"},
		{"bearer literal is masked", "Bearer sk-live-0123456789", secretMaskPrefix + "6789"},
		{"short bearer literal is fully masked", "Bearer abc", secretMaskPrefix},
		{"scheme word does not count toward the length", "Bearer abcde", secretMaskPrefix},
		{"short basic credential is fully masked", "Basic dXNlcjpw", secretMaskPrefix},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, maskSecretValue(tt.value))
		})
	}
}

func TestMaskedValueNeverContainsMoreThanTheTail(t *testing.T) {
	secret := "sk-live-ABCDEFGHIJ-0123456789"
	masked := maskSecretValue(secret)
	require.NotContains(t, masked, "sk-live")
	require.True(t, strings.HasSuffix(secret, strings.TrimPrefix(masked, secretMaskPrefix)))
	require.Len(t, []rune(strings.TrimPrefix(masked, secretMaskPrefix)), secretMaskTail)
}

const (
	maskTestToken  = "ghp_0123456789abcdefghijklmnopqrstuv"
	maskTestHeader = "Bearer hdr-token-0123456789wxyz"
)

func installMaskTestServer(t *testing.T) (context.Context, *Service, string) {
	t.Helper()
	ctx, base, manager, projectID := setupMCPServiceToggleTest(t)
	manager.startErr = nil
	svc := newMCPService(t, base.deps.Repo, newFakeMCPDaemonRouter(manager))
	require.NoError(t, svc.deps.ProjectConfigs.UpsertProjectConfigRecord(ctx, &core.ProjectConfigRecord{
		ProjectID: projectID,
		DaemonID:  "daemon-test",
		PushedAt:  time.Now().UTC(),
	}))

	url := "https://mcp.example.com/mcp"
	resp, err := svc.InstallServer(ctx, connect.NewRequest(&reliantv1.InstallServerRequest{
		ProjectId: projectID,
		Name:      "masked",
		Scope:     reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT,
		Config: &reliantv1.MCPServerConfig{
			Type: "http",
			Url:  &url,
			Env: []string{
				"API_TOKEN=" + maskTestToken,
				"SHORT=abc123",
				"FROM_ENV=${GITHUB_TOKEN}",
			},
			Headers: map[string]string{
				"Authorization": maskTestHeader,
				"X-Ref":         "Bearer ${GITHUB_TOKEN}",
			},
		},
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success, resp.Msg.Message)
	return ctx, svc, projectID
}

func storedMaskTestConfig(t *testing.T, ctx context.Context, svc *Service, projectID string) MCPServerConfig {
	t.Helper()
	cfg, err := svc.readMCPConfigForScope(ctx, projectID, reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT)
	require.NoError(t, err)
	return cfg.MCPServers["masked"]
}

func requireMaskedView(t *testing.T, server *reliantv1.MCPServer) {
	t.Helper()
	require.ElementsMatch(t, []string{
		"API_TOKEN=" + secretMaskPrefix + "stuv",
		"SHORT=" + secretMaskPrefix,
		"FROM_ENV=${GITHUB_TOKEN}",
	}, server.Config.Env)
	require.Equal(t, map[string]string{
		"Authorization": secretMaskPrefix + "wxyz",
		"X-Ref":         "Bearer ${GITHUB_TOKEN}",
	}, server.Config.Headers)
	encoded := mustJSON(t, server)
	for _, secret := range []string{maskTestToken, maskTestHeader, "abc123", "hdr-token"} {
		require.NotContains(t, encoded, secret)
	}
}

func TestListAndGetServerMaskEnvAndHeaders(t *testing.T) {
	ctx, svc, projectID := installMaskTestServer(t)

	list, err := svc.ListServers(ctx, connect.NewRequest(&reliantv1.ListServersRequest{ProjectId: projectID}))
	require.NoError(t, err)
	require.Len(t, list.Msg.Servers, 1)
	requireMaskedView(t, list.Msg.Servers[0])

	got, err := svc.GetServer(ctx, connect.NewRequest(&reliantv1.GetServerRequest{ProjectId: projectID, Name: "masked"}))
	require.NoError(t, err)
	requireMaskedView(t, got.Msg.Server)

	stored := storedMaskTestConfig(t, ctx, svc, projectID)
	require.Equal(t, maskTestToken, stored.Env["API_TOKEN"], "masking is at the API boundary: the stored config keeps the real value")
	require.Equal(t, maskTestHeader, stored.Headers["Authorization"])
}

func TestInstallServerKeepsUnchangedMaskedValuesAndReplacesEditedOnes(t *testing.T) {
	ctx, svc, projectID := installMaskTestServer(t)

	list, err := svc.ListServers(ctx, connect.NewRequest(&reliantv1.ListServersRequest{ProjectId: projectID}))
	require.NoError(t, err)
	shown := list.Msg.Servers[0].Config

	// The form round trip: what the list showed goes back, one value replaced,
	// one header dropped, one added.
	cfg := &reliantv1.MCPServerConfig{Type: shown.Type, Url: shown.Url, Headers: map[string]string{}}
	for _, entry := range shown.Env {
		if strings.HasPrefix(entry, "SHORT=") {
			entry = "SHORT=a-new-short"
		}
		cfg.Env = append(cfg.Env, entry)
	}
	cfg.Headers["Authorization"] = shown.Headers["Authorization"]
	cfg.Headers["X-New"] = "fresh-header-value"

	resp, err := svc.InstallServer(ctx, connect.NewRequest(&reliantv1.InstallServerRequest{
		ProjectId: projectID, Name: "masked", Scope: reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT, Config: cfg,
	}))
	require.NoError(t, err)
	require.True(t, resp.Msg.Success, resp.Msg.Message)

	stored := storedMaskTestConfig(t, ctx, svc, projectID)
	require.Equal(t, map[string]string{
		"API_TOKEN": maskTestToken,
		"SHORT":     "a-new-short",
		"FROM_ENV":  "${GITHUB_TOKEN}",
	}, stored.Env, "an untouched masked value keeps the stored secret, an edited one replaces it")
	require.Equal(t, map[string]string{
		"Authorization": maskTestHeader,
		"X-New":         "fresh-header-value",
	}, stored.Headers, "an omitted header is removed")
}

func TestInstallServerRefusesAPlaceholderWithNothingToStandFor(t *testing.T) {
	ctx, svc, projectID := installMaskTestServer(t)
	before := storedMaskTestConfig(t, ctx, svc, projectID)

	for name, cfg := range map[string]*reliantv1.MCPServerConfig{
		"env for a key that is not stored":     {Env: []string{"OTHER=" + secretMaskPrefix + "abcd"}},
		"env whose tail no longer matches":     {Env: []string{"API_TOKEN=" + secretMaskPrefix + "zzzz"}},
		"header for a key that is not stored":  {Headers: map[string]string{"X-Other": secretMaskPrefix}},
		"short placeholder for a longer value": {Env: []string{"API_TOKEN=" + secretMaskPrefix}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := svc.InstallServer(ctx, connect.NewRequest(&reliantv1.InstallServerRequest{
				ProjectId: projectID, Name: "masked", Scope: reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT, Config: cfg,
			}))
			require.Error(t, err)
			require.True(t, svcerr.IsInvalidArgument(err), "%v", err)
			require.NotContains(t, err.Error(), maskTestToken)
			require.Equal(t, before, storedMaskTestConfig(t, ctx, svc, projectID), "a refused write changes nothing")
		})
	}

	t.Run("placeholder for a server that does not exist", func(t *testing.T) {
		_, err := svc.InstallServer(ctx, connect.NewRequest(&reliantv1.InstallServerRequest{
			ProjectId: projectID, Name: "brand-new", Scope: reliantv1.ConfigScope_CONFIG_SCOPE_PROJECT,
			Config: &reliantv1.MCPServerConfig{Env: []string{"API_TOKEN=" + secretMaskPrefix + "stuv"}},
		}))
		require.True(t, svcerr.IsInvalidArgument(err), "%v", err)
	})
}

func TestUpdateServerConfigKeepsMaskedAndReplacesEditedEnv(t *testing.T) {
	ctx, svc, projectID := installMaskTestServer(t)

	update := func(env map[string]string) error {
		_, err := svc.UpdateServerConfig(ctx, connect.NewRequest(&reliantv1.UpdateServerConfigRequest{
			ProjectId: projectID, Name: "masked", Env: env,
		}))
		return err
	}

	require.NoError(t, update(map[string]string{
		"API_TOKEN": secretMaskPrefix + "stuv",
		"SHORT":     "a-new-short",
		"ADDED":     "added-value",
	}))
	stored := storedMaskTestConfig(t, ctx, svc, projectID)
	require.Equal(t, maskTestToken, stored.Env["API_TOKEN"])
	require.Equal(t, "a-new-short", stored.Env["SHORT"])
	require.Equal(t, "added-value", stored.Env["ADDED"])
	require.Equal(t, "${GITHUB_TOKEN}", stored.Env["FROM_ENV"])
	require.Equal(t, maskTestHeader, stored.Headers["Authorization"], "headers are not touched")

	err := update(map[string]string{"SHORT": "changed-too", "API_TOKEN": secretMaskPrefix + "nope"})
	require.True(t, svcerr.IsInvalidArgument(err), "%v", err)
	after := storedMaskTestConfig(t, ctx, svc, projectID)
	require.Equal(t, "a-new-short", after.Env["SHORT"], "a refused update applies none of its values")
	require.Equal(t, maskTestToken, after.Env["API_TOKEN"])
}
