package db

import (
	"context"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chatupdates"
	"github.com/reliant-labs/reliant/internal/store"
)

// TestCreateChatUpdateStampsUTC pins the wall clock every workflow event
// carries.
//
// chat_updates.created_at is TIMESTAMP WITHOUT TIME ZONE, so the driver
// discards the offset and keeps the wall-clock reading. A local time.Now()
// therefore round-trips as that local reading RELABELLED UTC, and the server
// serializes it with time.RFC3339 — correct code, already-wrong value — so the
// stream emits "23:50:11Z" for an event that happened at 03:50:11Z. Events
// stamped elsewhere (the follower's own synthetic terminal events, which use
// time.Now().UTC()) carry true UTC, so a single stream mixes two clocks hours
// apart, both claiming Zulu. Any timeline rebuilt from those artifacts is
// wrong, and nothing downstream can detect it.
//
// Run in a child with a non-UTC TZ from process startup. Reassigning time.Local
// races with the warm database supply's background copies and drops, even in
// a non-parallel test. The child still runs the real database assertions below.
func TestCreateChatUpdateStampsUTC(t *testing.T) {
	testkit.Slow(t, "runs the timestamp regression in a separate process with a non-UTC timezone")
	if os.Getenv("RELIANT_TEST_CHAT_TIMESTAMP_CHILD") != "1" {
		binary, err := os.Executable()
		require.NoError(t, err)
		cmd := exec.CommandContext(context.Background(), binary, "-test.run=^TestCreateChatUpdateStampsUTC$")
		cmd.Env = append(os.Environ(), "TZ=Etc/GMT+4", "RELIANT_TEST_CHAT_TIMESTAMP_CHILD=1")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}
	_, offset := time.Now().Zone()
	require.Equal(t, -4*60*60, offset, "the regression must run outside UTC")

	repo, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()

	chatID := uuid.New().String()
	now := time.Now().UTC()
	require.NoError(t, store.InsertChat(ctx, repo.ORM(), &Chat{
		ID:         chatID,
		Title:      "timestamp chat",
		ProjectID:  "test-project",
		UserID:     "test-user",
		CreatedAt:  now,
		UpdatedAt:  now,
		LastActive: now,
	}))

	before := time.Now().UTC()
	require.NoError(t, chatupdates.Over(repo).CreateChatUpdate(ctx, chatID,
		reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION, "node-1", `{"event_type":"started"}`))
	after := time.Now().UTC()

	updates, err := chatupdates.Over(repo).GetUpdatesSince(ctx, chatID, 0, 10)
	require.NoError(t, err)
	require.Len(t, updates, 1)

	// The stored instant must be the real one. Under the bug this is off by
	// the local zone offset — four hours, for the zone pinned above.
	got := updates[0].CreatedAt.UTC()
	require.False(t, got.Before(before.Add(-time.Second)),
		"created_at %s predates the write (%s) — a local wall clock was stored as UTC", got, before)
	require.False(t, got.After(after.Add(time.Second)),
		"created_at %s postdates the write (%s) — a local wall clock was stored as UTC", got, after)

	// And the value the gRPC layer serializes must render as true Zulu.
	require.Equal(t, "Z", got.Format(time.RFC3339)[len(got.Format(time.RFC3339))-1:],
		"chat update timestamps must serialize as Zulu")
}
