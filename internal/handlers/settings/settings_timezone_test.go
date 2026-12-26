package settings

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
)

// timezoneService is the service over an in-memory setting row per key,
// recording who it rescheduled.
func timezoneService(t *testing.T, rescheduleErr error) (*Service, map[string]string, *[]string) {
	rows := map[string]string{}
	rescheduled := []string{}
	write := func(_ context.Context, s *db.Setting) error {
		rows[s.Key] = s.Value
		return nil
	}
	repo := &MockRepository{
		CreateSettingFunc: write,
		UpdateSettingFunc: write,
		GetSettingFunc: func(_ context.Context, userID string, projectID *string, key string) (*db.Setting, error) {
			value, ok := rows[key]
			if !ok {
				return nil, svcerr.NotFound("setting")
			}
			return &db.Setting{ID: key, UserID: userID, ProjectID: projectID, Key: key, Value: value}, nil
		},
		DeleteSettingFunc: func(_ context.Context, id string) error {
			delete(rows, id)
			return nil
		},
	}
	svc := NewTestSettings(t, WithPlaceholderDeps())
	svc.deps.Repo = repo
	svc.deps.Refetch = &MockUserRefetch{EmitUserRefetchFunc: func(context.Context, string, core.RefetchType, core.RefetchOpts) error { return nil }}
	svc.deps.Timezones = &MockTimezones{RescheduleFunc: func(_ context.Context, userID string) error {
		rescheduled = append(rescheduled, userID)
		return rescheduleErr
	}}
	return svc, rows, &rescheduled
}

// Every write path of the time zone setting validates it and moves the
// person's schedules; other settings and project settings move nothing.
func TestWritingTheTimezoneReschedules(t *testing.T) {
	ctx := auth.WithUser(context.Background(), "user-1", "", "")
	svc, rows, rescheduled := timezoneService(t, nil)

	_, err := svc.CreateSetting(ctx, connect.NewRequest(&reliantv1.CreateSettingRequest{Key: "timezone", Value: "Asia/Tokyo"}))
	require.NoError(t, err)
	value := "Europe/Berlin"
	_, err = svc.UpdateSetting(ctx, connect.NewRequest(&reliantv1.UpdateSettingRequest{Key: "timezone", Value: &value}))
	require.NoError(t, err)
	_, err = svc.BatchUpsertSettings(ctx, connect.NewRequest(&reliantv1.BatchUpsertSettingsRequest{Settings: []*reliantv1.SettingWrite{
		{Key: "theme", Value: "dark"}, {Key: "timezone", Value: "America/New_York"},
	}}))
	require.NoError(t, err)
	assert.Equal(t, "America/New_York", rows["timezone"])
	_, err = svc.DeleteSetting(ctx, connect.NewRequest(&reliantv1.DeleteSettingRequest{Key: "timezone"}))
	require.NoError(t, err)
	assert.Equal(t, []string{"user-1", "user-1", "user-1", "user-1"}, *rescheduled)

	project := "project-1"
	_, err = svc.CreateSetting(ctx, connect.NewRequest(&reliantv1.CreateSettingRequest{Key: "timezone", Value: "Asia/Tokyo", ProjectId: &project}))
	require.NoError(t, err)
	_, err = svc.CreateSetting(ctx, connect.NewRequest(&reliantv1.CreateSettingRequest{Key: "theme", Value: "light"}))
	require.NoError(t, err)
	assert.Len(t, *rescheduled, 4)
}

func TestAnUnknownTimezoneIsRefused(t *testing.T) {
	ctx := auth.WithUser(context.Background(), "user-1", "", "")
	svc, rows, rescheduled := timezoneService(t, nil)
	rows["timezone"] = "UTC"

	for _, zone := range []string{"Mars/Olympus", "Local", "owner", ""} {
		_, updateErr := svc.UpdateSetting(ctx, connect.NewRequest(&reliantv1.UpdateSettingRequest{Key: "timezone", Value: &zone}))
		_, batchErr := svc.BatchUpsertSettings(ctx, connect.NewRequest(&reliantv1.BatchUpsertSettingsRequest{Settings: []*reliantv1.SettingWrite{{Key: "timezone", Value: zone}}}))
		for _, err := range []error{updateErr, batchErr} {
			assert.ErrorIs(t, err, svcerr.ErrInvalidArgument, "zone %q", zone)
		}
	}
	assert.Equal(t, "UTC", rows["timezone"])
	assert.Empty(t, *rescheduled)
}

// The row is saved before the schedules move: a failure says so, so the person
// knows their zone stuck and that saving again retries.
func TestAFailedRescheduleSaysTheTimezoneIsSaved(t *testing.T) {
	ctx := auth.WithUser(context.Background(), "user-1", "", "")
	svc, rows, _ := timezoneService(t, errors.New("temporal down"))

	_, err := svc.CreateSetting(ctx, connect.NewRequest(&reliantv1.CreateSettingRequest{Key: "timezone", Value: "Asia/Tokyo"}))
	require.ErrorIs(t, err, svcerr.ErrUnavailable)
	assert.Contains(t, err.Error(), "your time zone is saved")
	assert.Equal(t, "Asia/Tokyo", rows["timezone"])
}
