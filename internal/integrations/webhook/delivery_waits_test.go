package webhook

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
	"github.com/reliant-labs/reliant/internal/waits"
)

// seedWait stores an open wait in a new chat, due in an hour, watching
// family events on the GitHub repository resource.
func seedWait(t *testing.T, f *receiptFixture, id, resource, family string) {
	t.Helper()
	now := time.Now().UTC()
	require.NoError(t, store.CreateChat(t.Context(), f.ORM, &store.Chat{
		ID: "chat-" + id, Title: id, ProjectID: storetest.SeedProjectID, UserID: storetest.SeedUserID,
		CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	due := now.Add(time.Hour)
	_, created, err := store.InsertWait(t.Context(), f.ORM, &core.Wait{
		ID: id, UserID: storetest.SeedUserID, ChatID: "chat-" + id, ThreadID: "thread-" + id, ToolCallID: "call-" + id,
		Title: "PR #7 merged", Mode: core.WaitModeAny, Deadline: now.Add(72 * time.Hour), State: core.WaitOpen, NextCheckAt: &due,
		Conditions: json.RawMessage(`[{"githubPullRequest":{"repository":"acme/app","repositoryId":"` + resource + `","number":7,"until":"UNTIL_MERGED"}}]`),
	}, []core.WaitWatch{{Provider: "github", Resource: resource, Family: family}})
	require.NoError(t, err)
	require.True(t, created)
}

// A stored GitHub delivery makes the open waits watching its repository's
// events due now, before routing: only those, and only nudged — nothing of
// the event is stored on them.
func TestDeliveryInboxNudgesTheWaitsWatchingIt(t *testing.T) {
	f := newReceiptFixture(t)
	f.relay.WithDeliveryConsumer(Consumers(nil, WaitsConsumer(waits.NewConsumer(store.NewWaitExtStore(f.Repo.ORM())))))
	seedWait(t, f, "w_watching", "123456", "pull_request")
	seedWait(t, f, "w_other_repo", "999", "pull_request")
	seedWait(t, f, "w_other_family", "123456", "push")

	require.Equal(t, http.StatusOK, f.github("pull_request", "wait-delivery-1", gitHubFixture(t, "pull_request.labeled")).Code)
	f.drain(t, 1)

	f.count(t, "SELECT count(*) FROM waits WHERE id = 'w_watching' AND state = 'open' AND next_check_at <= now()", 1)
	f.count(t, "SELECT count(*) FROM waits WHERE id <> 'w_watching' AND next_check_at > now()", 2)
	f.count(t, "SELECT count(*) FROM waits WHERE outcome IS NOT NULL OR last_error IS NOT NULL", 0)
}

type failingConsumer struct{ calls int }

func (c *failingConsumer) ConsumeDelivery(context.Context, string, string, time.Time, []Event) error {
	c.calls++
	return errors.New("pr records unavailable")
}

type failingNudges struct{ calls int }

func (n *failingNudges) NudgeWaitsByWatch(context.Context, string, string, string) (int64, error) {
	n.calls++
	return 0, errors.New("database is down")
}

// Waits never fail a delivery: a nudge that cannot be made is theirs to
// recover (the backstop poll). Beside a consumer that fails, they still run,
// and the delivery retries for that consumer alone's sake.
func TestConsumers_WaitsNeverFailADelivery(t *testing.T) {
	t.Parallel()
	nudges := &failingNudges{}
	w := WaitsConsumer(waits.NewConsumer(nudges))
	events := []Event{{Type: "pull_request.closed", ResourceKey: "123456"}}

	require.NoError(t, w.ConsumeDelivery(t.Context(), "github", "d1", time.Now(), events))
	assert.Equal(t, 1, nudges.calls)

	records := &failingConsumer{}
	err := Consumers(records, nil, w).ConsumeDelivery(t.Context(), "github", "d1", time.Now(), events)
	require.ErrorContains(t, err, "pr records unavailable")
	assert.Equal(t, 1, records.calls)
	assert.Equal(t, 2, nudges.calls, "the waits consumer runs after a failing one")

	assert.Nil(t, Consumers(nil, nil))
	assert.Same(t, records, Consumers(nil, records))
}
