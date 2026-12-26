package settings

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	fat "github.com/reliant-labs/forge/pkg/accesstoken"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/automationpolicy"
)

// An agent's shell holds its machine's credential: through no write rpc may it
// turn approvals off for its owner. Each is refused before anything is read,
// so the service needs no store.
func TestAMachineCannotSkipApprovals(t *testing.T) {
	ctx := context.WithValue(context.Background(), auth.UserIDContextKey, "owner")
	ctx = auth.WithMachineToken(auth.WithCredential(ctx, auth.CredentialAccessToken),
		&fat.Principal{AllScopes: true, Resource: &fat.Resource{Kind: fat.ResourceDaemon, ID: "d"}})
	s := &Service{}
	key, value := automationpolicy.ApprovalSettingKey, string(automationpolicy.ApprovalSkipAll)
	for name, write := range map[string]func() error{
		"create": func() error {
			_, err := s.CreateSetting(ctx, connect.NewRequest(&reliantv1.CreateSettingRequest{Key: key, Value: value}))
			return err
		},
		"update": func() error {
			_, err := s.UpdateSetting(ctx, connect.NewRequest(&reliantv1.UpdateSettingRequest{Key: key, Value: value}))
			return err
		},
		"batch": func() error {
			_, err := s.BatchUpsertSettings(ctx, connect.NewRequest(&reliantv1.BatchUpsertSettingsRequest{Settings: []*reliantv1.SettingUpsert{{Key: key, Value: value}}}))
			return err
		},
		"delete": func() error {
			_, err := s.DeleteSetting(ctx, connect.NewRequest(&reliantv1.DeleteSettingRequest{Key: key}))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			require.Equal(t, connect.CodePermissionDenied, svcerr.Code(write()))
		})
	}
}
