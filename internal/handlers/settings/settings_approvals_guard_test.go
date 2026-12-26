package settings

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
)

// The approvals setting decides what agents do without asking, so the
// credential a machine's runs hold may not write it; the person's app session
// and their own access token may.
func TestApprovalsSettingRefusesAMachinesCredential(t *testing.T) {
	token := func(p *fat.Principal) context.Context {
		return auth.WithMachineToken(auth.WithCredential(context.Background(), auth.CredentialAccessToken), p)
	}
	machine := token(&fat.Principal{Scopes: fat.SetOf(fat.ScopeDaemonConnect), Resource: &fat.Resource{Kind: fat.ResourceDaemon, ID: "d"}})
	require.Equal(t, connect.CodePermissionDenied, svcerr.Code(guardSettingWrite(machine, automationpolicy.ApprovalSettingKey)))
	require.NoError(t, guardSettingWrite(machine, "theme"))
	require.NoError(t, guardSettingWrite(token(&fat.Principal{Scopes: fat.SetOf(fat.ScopeReliantAPI)}), automationpolicy.ApprovalSettingKey))
	require.NoError(t, guardSettingWrite(auth.WithCredential(context.Background(), auth.CredentialSession), automationpolicy.ApprovalSettingKey))
}
