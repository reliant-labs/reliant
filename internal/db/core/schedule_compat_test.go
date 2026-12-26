package core

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOwnerScheduleStoredProjection(t *testing.T) {
	cfg := ScheduleConfig{Cron: []string{"0 8 * * *"}, Timezone: "owner"}
	data, err := json.Marshal(cfg)
	require.NoError(t, err)
	// The released parser sees an ordinary IANA zone and ignores additive metadata.
	var old struct {
		Timezone string `json:"timezone"`
	}
	require.NoError(t, json.Unmarshal(data, &old))
	require.Equal(t, "UTC", old.Timezone)
	var restored ScheduleConfig
	require.NoError(t, json.Unmarshal(data, &restored))
	require.Equal(t, cfg, restored)
	require.NoError(t, json.Unmarshal([]byte(`{"timezone":"America/New_York"}`), &restored))
	require.Equal(t, "America/New_York", restored.Timezone)
}
