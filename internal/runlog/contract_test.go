// Copyright (c) 2025 Reliant Labs
package runlog_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/runlog"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// fixtureNow is the fixtures' timestamp: data, not a clock.
var fixtureNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// seedRunWithEvents writes a chat owned by storetest.SeedUserID, its root run
// and a child, and n node events of the child through the ledger, so the
// root's log holds seqs 1..n.
func seedRunWithEvents(t *testing.T, env *storetest.Env, chat, root, child string, n int) {
	t.Helper()
	ctx := context.Background()
	if _, err := env.SQL.ExecContext(ctx, `INSERT INTO chats (id, title, project_id, user_id, created_at, updated_at, last_active)
		VALUES ($1,$1,$2,$3,$4,$4,$4)`, chat, storetest.SeedProjectID, storetest.SeedUserID, fixtureNow); err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	for _, wf := range []struct {
		id     string
		parent any
	}{{root, nil}, {child, root}} {
		if _, err := env.SQL.ExecContext(ctx, `INSERT INTO workflows (id, parent_id, chat_id, workflow_name, thread, created_at)
			VALUES ($1,$2,$3,'builtin://chat',$1,$4)`, wf.id, wf.parent, chat, fixtureNow); err != nil {
			t.Fatalf("seed workflow %s: %v", wf.id, err)
		}
	}
	for i := 1; i <= n; i++ {
		err := env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
			_, err := store.AppendChatUpdate(ctx, env.ORM, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION,
				fmt.Sprintf("%s:n%d", child, i), fmt.Sprintf(`{"node_id":"n%d","status":2,"workflow_id":%q}`, i, child))
			return err
		})
		if err != nil {
			t.Fatalf("append event %d: %v", i, err)
		}
	}
}

func seqs(events []core.RunLogEvent) []int64 {
	out := make([]int64, len(events))
	for i, e := range events {
		out[i] = e.Seq
	}
	return out
}

// The read over a real database: resume with after_seq, page with limit, and
// a foreign caller or a child run id is NotFound.
func TestEvents_ResumesPagesAndChecksTheOwner(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat, root, child = "chat-runlog-read", "wf-read-root", "wf-read-child"
	seedRunWithEvents(t, env, chat, root, child, 7)

	svc, err := runlog.NewFromORM(env.ORM)
	if err != nil {
		t.Fatal(err)
	}

	all, err := svc.Events(ctx, storetest.SeedUserID, root, 0, 0)
	if err != nil {
		t.Fatalf("Events: %v", err)
	}
	if fmt.Sprint(seqs(all)) != "[1 2 3 4 5 6 7]" {
		t.Fatalf("all events = %v", seqs(all))
	}

	// A reader paging three at a time resumes where it stopped.
	var got []int64
	var after int64
	for {
		page, err := svc.Events(ctx, storetest.SeedUserID, root, after, 3)
		if err != nil {
			t.Fatalf("Events(after %d): %v", after, err)
		}
		if len(page) == 0 {
			break
		}
		if len(page) > 3 {
			t.Fatalf("page of %d, limit 3", len(page))
		}
		got = append(got, seqs(page)...)
		after = page[len(page)-1].Seq
	}
	if fmt.Sprint(got) != "[1 2 3 4 5 6 7]" {
		t.Fatalf("paged seqs = %v", got)
	}

	for _, tc := range []struct{ name, user, run string }{
		{"another user", "someone-else", root},
		{"no caller", "", root},
		{"a child run", storetest.SeedUserID, child},
		{"no such run", storetest.SeedUserID, "wf-missing"},
	} {
		if _, err := svc.Events(ctx, tc.user, tc.run, 0, 10); !svcerr.IsNotFound(err) {
			t.Errorf("%s: err = %v, want NotFound", tc.name, err)
		}
	}
}

func TestEvents_ValidatesAndClamps(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	parent := "wf-root"
	events := &runlog.MockEvents{ListRunLogEventsFunc: func(context.Context, string, int64, int) ([]core.RunLogEvent, error) {
		return nil, nil
	}}
	runs := &runlog.MockRuns{LoadWorkflowFunc: func(_ context.Context, id string) (*core.Workflow, error) {
		if id == "wf-child" {
			return &core.Workflow{ID: id, ChatID: "c", ParentID: &parent}, nil
		}
		return &core.Workflow{ID: id, ChatID: "c"}, nil
	}}
	chats := &runlog.MockChats{GetChatRowFunc: func(_ context.Context, id string) (*core.ChatRow, error) {
		return &core.ChatRow{ID: id, UserID: "u"}, nil
	}}
	svc, err := runlog.New(runlog.Deps{Events: events, Runs: runs, Chats: chats})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Events(ctx, "u", "", 0, 10); !svcerr.IsInvalidArgument(err) {
		t.Errorf("empty run id: err = %v, want InvalidArgument", err)
	}
	if _, err := svc.Events(ctx, "u", "wf-root", -1, 10); !svcerr.IsInvalidArgument(err) {
		t.Errorf("negative after_seq: err = %v, want InvalidArgument", err)
	}
	for _, tc := range []struct{ asked, want int }{{0, runlog.DefaultLimit}, {-5, runlog.DefaultLimit}, {7, 7}, {runlog.MaxLimit + 1, runlog.MaxLimit}} {
		if _, err := svc.Events(ctx, "u", "wf-root", 4, tc.asked); err != nil {
			t.Fatalf("Events(limit %d): %v", tc.asked, err)
		}
		calls := events.ListRunLogEventsCalls()
		last := calls[len(calls)-1]
		if last.Limit != tc.want || last.AfterSeq != 4 || last.RunID != "wf-root" {
			t.Errorf("limit %d read %+v, want limit %d after 4", tc.asked, last, tc.want)
		}
	}

	// A store failure is Internal, never mistaken for an answer.
	events.ListRunLogEventsFunc = func(context.Context, string, int64, int) ([]core.RunLogEvent, error) {
		return nil, errors.New("connection reset")
	}
	if _, err := svc.Events(ctx, "u", "wf-root", 0, 10); err == nil || svcerr.IsNotFound(err) {
		t.Errorf("store failure: err = %v, want an internal error", err)
	}

	if _, err := runlog.New(runlog.Deps{}); err == nil {
		t.Error("New with no deps succeeded")
	}
}
