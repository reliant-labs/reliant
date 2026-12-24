// Copyright (c) 2026 Reliant Labs
package run

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store/triggertest"
)

// logMembers is a membership that counts what it is asked.
type logMembers struct {
	left map[string]bool
	down bool
	asks int
}

func (m *logMembers) IsMember(_ context.Context, _, orgID string) (member, ok bool, err error) {
	m.asks++
	if m.down {
		return false, true, errors.New("control plane is down")
	}
	return !m.left[orgID], true, nil
}

// countedRuns and countedRunLists count the reads one page costs.
type countedRuns struct {
	Repository
	runs int
}

func (c *countedRuns) ListRuns(ctx context.Context, f db.RunListFilters) ([]*db.RunListItem, bool, error) {
	c.runs++
	return c.Repository.ListRuns(ctx, f)
}

type countedRunLists struct {
	RunLists
	events, orgs int
}

func (c *countedRunLists) ListUnlaunchedTriggerEvents(ctx context.Context, f db.RunListFilters) ([]*db.UnlaunchedTriggerEvent, bool, error) {
	c.events++
	return c.RunLists.ListUnlaunchedTriggerEvents(ctx, f)
}

func (c *countedRunLists) ListRunLogOrgs(ctx context.Context, userID string, limit int) ([]string, error) {
	c.orgs++
	return c.RunLists.ListRunLogOrgs(ctx, userID, limit)
}

// trigger adds a trigger of orgID ("": none), named by its id.
func (f *runListFixture) trigger(t *testing.T, id, orgID string, at time.Time) {
	t.Helper()
	require.NoError(t, triggertest.Create(f.ctx, f.repo, &core.Trigger{
		ID: id, UserID: f.userID, ProjectID: f.project(), Name: id, Kind: core.TriggerKindSchedule, Enabled: true,
		Workflow: "wf", Config: []byte(`{"interval":"1h"}`), CreatedAt: at, UpdatedAt: at,
	}))
	f.setOrg(t, "triggers", id, orgID)
}

// firing adds a skipped firing of a trigger.
func (f *runListFixture) firing(t *testing.T, id, triggerID string, at time.Time) {
	t.Helper()
	_, err := rowreads.Of(f.repo).CreateTriggerEvent(f.ctx, &core.TriggerEvent{
		ID: id, TriggerID: &triggerID, UserID: f.userID, Kind: core.TriggerEventKindSchedule,
		DedupeKey: id, OccurredAt: at, Outcome: core.TriggerEventSkipped, CreatedAt: at,
	})
	require.NoError(t, err)
}

func (f *runListFixture) setOrg(t *testing.T, table, id, orgID string) {
	t.Helper()
	_, err := f.repo.ORM().Bun().NewRaw(`UPDATE `+table+` SET org_id = NULLIF(?, '') WHERE id = ?`, orgID, id).Exec(f.ctx)
	require.NoError(t, err)
}

// logPage reads a page of the log: the ids of its runs' chats and its firings,
// and of the oldest row of both, which its token must name.
func (f *runListFixture) logPage(ctx context.Context, limit int32, token string) (ids []string, last, next string, err error) {
	events := true
	resp, err := f.svc.ListRuns(ctx, connect.NewRequest(&reliantv1.ListRunsRequest{IncludeUnlaunchedEvents: &events, Limit: limit, PageToken: &token}))
	if err != nil {
		return nil, "", "", err
	}
	var oldest int64
	add := func(id string, atMs int64) {
		ids = append(ids, id)
		if last == "" || atMs < oldest {
			last, oldest = id, atMs
		}
	}
	for _, r := range resp.Msg.GetRuns() {
		add(r.GetSessionId(), r.GetCreatedAtMs())
	}
	for _, e := range resp.Msg.GetUnlaunchedEvents() {
		add(e.GetId(), e.GetOccurredAtMs())
	}
	return ids, last, resp.Msg.GetNextPageToken(), nil
}

// Someone who loses an org between two pages gets every run and firing still
// theirs, once, and no page or token tells of the org's.
func TestListRuns_AccessLostBetweenPages(t *testing.T) {
	f := newRunListFixture(t)
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	f.trigger(t, "t-mine", "", base)
	f.trigger(t, "t-theirs", "acme", base)
	var mine []string
	theirs := map[string]bool{}
	for i := range 12 {
		id, at := fmt.Sprintf("row-%02d", i), base.Add(time.Duration(i)*time.Minute)
		own := i%3 == 0
		if i%2 == 0 {
			f.seed(t, id, "wf", db.Completed(), at)
			if !own {
				f.setOrg(t, "chats", id, "acme")
			}
		} else if own {
			f.firing(t, id, "t-mine", at)
		} else {
			f.firing(t, id, "t-theirs", at)
		}
		if own {
			mine = append(mine, id)
		} else {
			theirs[id] = true
		}
	}
	for limit := int32(1); limit <= 4; limit++ {
		for leaveAfter := range 4 { // 0: left before the first page
			t.Run(fmt.Sprintf("pages of %d, left after %d", limit, leaveAfter), func(t *testing.T) {
				members := &logMembers{left: map[string]bool{"acme": leaveAfter == 0}}
				ctx := authz.WithMembership(f.ctx, members)
				seen := map[string]int{}
				token := ""
				for page := 1; ; page++ {
					require.Less(t, page, 40, "paging did not end")
					ids, last, next, err := f.logPage(ctx, limit, token)
					require.NoError(t, err)
					for _, id := range ids {
						seen[id]++
						assert.False(t, members.left["acme"] && theirs[id], "%s was listed", id)
					}
					if next == "" {
						break
					}
					require.NotEmpty(t, ids, "a token came with an empty page")
					cursor, err := decodeRunCursor(next)
					require.NoError(t, err)
					assert.Equal(t, last, cursor.ChatID, "a token names the last row of its page")
					token = next
					if page == leaveAfter {
						members.left["acme"] = true
					}
				}
				for _, id := range mine {
					assert.Equal(t, 1, seen[id], id)
				}
				for id, n := range seen {
					assert.Equal(t, 1, n, "%s came twice", id)
				}
			})
		}
	}
}

// However many rows are denied, a page costs two reads of each source and one
// membership question for each org, whichever source the org is in, and a
// membership nobody can check fails the page instead of leaving rows out.
func TestListRuns_ManyDeniedRowsCostNoMore(t *testing.T) {
	f := newRunListFixture(t)
	base := time.Now().UTC().Truncate(time.Second).Add(-time.Hour)
	f.trigger(t, "t-mine", "", base)
	f.trigger(t, "t-theirs", "globex", base) // an org none of their chats is in
	f.seed(t, "run-mine", "wf", db.Completed(), base)
	f.firing(t, "event-mine", "t-mine", base.Add(time.Second))
	for i := range 30 {
		at := base.Add(time.Duration(i+1) * time.Minute)
		id := fmt.Sprintf("run-theirs-%02d", i)
		f.seed(t, id, "wf", db.Completed(), at)
		f.setOrg(t, "chats", id, "acme")
		f.firing(t, fmt.Sprintf("event-theirs-%02d", i), "t-theirs", at)
	}
	repo, lists := f.svc.deps.Repo, f.svc.deps.RunLists
	for _, limit := range []int32{1, 2, 100} {
		runs, others := &countedRuns{Repository: repo}, &countedRunLists{RunLists: lists}
		f.svc.deps.Repo, f.svc.deps.RunLists = runs, others
		members := &logMembers{left: map[string]bool{"acme": true, "globex": true}}
		ids, _, next, err := f.logPage(authz.WithMembership(f.ctx, members), limit, "")
		require.NoError(t, err)
		if limit == 1 {
			assert.Equal(t, []string{"event-mine"}, ids)
			assert.NotEmpty(t, next)
		} else {
			assert.ElementsMatch(t, []string{"run-mine", "event-mine"}, ids)
			assert.Empty(t, next)
		}
		assert.Equal(t, 2, runs.runs, "reads of the runs, pages of %d", limit)
		assert.Equal(t, 2, others.events, "reads of the firings, pages of %d", limit)
		assert.Equal(t, 1, others.orgs)
		assert.Equal(t, 2, members.asks, "one question for each org")
	}

	members := &logMembers{down: true}
	_, _, _, err := f.logPage(authz.WithMembership(f.ctx, members), 100, "")
	assert.True(t, svcerr.IsUnavailable(err), "%v", err)
	assert.LessOrEqual(t, members.asks, 2, "a failure is not asked again")
}
