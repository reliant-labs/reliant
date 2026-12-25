// Copyright (c) 2025 Reliant Labs
package store_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/orm"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// runLogNow is the fixtures' timestamp: data, not a clock.
var runLogNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// seedRun writes a chat whose current run is root, plus root's workflow row
// and a child workflow of it per child id.
func seedRunLogRun(t *testing.T, env *storetest.Env, chatID, root string, children ...string) string {
	t.Helper()
	ctx := context.Background()
	cw := seedBenchChat(t, env, chatID)
	insert := func(id string, parent any) {
		t.Helper()
		if _, err := env.SQL.ExecContext(ctx, `INSERT INTO workflows (id, parent_id, chat_id, workflow_name, thread, created_at)
			VALUES ($1,$2,$3,'builtin://chat',$1,$4)`, id, parent, chatID, runLogNow); err != nil {
			t.Fatalf("seed workflow %s: %v", id, err)
		}
	}
	insert(root, nil)
	for _, c := range children {
		insert(c, root)
	}
	if _, err := env.SQL.ExecContext(ctx, `UPDATE chats SET workflow_id = $2 WHERE id = $1`, chatID, root); err != nil {
		t.Fatalf("point the chat at its run: %v", err)
	}
	return cw
}

func appendRunLogUpdate(t *testing.T, env *storetest.Env, chatID string, typ reliantv1.ChatUpdateType, entity, data string) {
	t.Helper()
	err := env.ORM.RunTx(context.Background(), orm.ReadCommitted, func(ctx context.Context) error {
		_, err := store.AppendChatUpdate(ctx, env.ORM, chatID, typ, entity, data)
		return err
	})
	if err != nil {
		t.Fatalf("AppendChatUpdate(%s): %v", typ, err)
	}
}

func listRunLog(t *testing.T, env *storetest.Env, runID string) []core.RunLogEvent {
	t.Helper()
	events, err := store.ListRunLogEvents(context.Background(), env.ORM, runID, 0, 1000)
	if err != nil {
		t.Fatalf("ListRunLogEvents: %v", err)
	}
	return events
}

func countRunLogRows(t *testing.T, env *storetest.Env, query string, args ...any) int {
	t.Helper()
	var n int
	if err := env.SQL.QueryRowContext(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

func runLogStatus(wf, parent, s string, extra ...string) string {
	out := fmt.Sprintf(`{"update_type":"workflow_status","workflow_id":%q,"workflow_name":"builtin://chat","status":%q,"parent_workflow_id":%q`, wf, s, parent)
	for _, e := range extra {
		out += "," + e
	}
	return out + "}"
}

// A run and its child write through both ledger writers; the root's log holds
// the run's events, in order, with seqs 1..n, and nothing for the unmapped
// rows. A retried "started" is dropped and a "started" after a pause is
// run.resumed.
func TestRunEventLog_ProjectsTheLedger(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat, root, child = "chat-runlog-project", "wf-root", "wf-child"
	cw := seedRunLogRun(t, env, chat, root, child)

	ws := reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS
	appendRunLogUpdate(t, env, chat, ws, root, runLogStatus(root, "", "started"))
	appendRunLogUpdate(t, env, chat, ws, root, runLogStatus(root, "", "started")) // a retried activity: dropped
	appendRunLogUpdate(t, env, chat, ws, child, runLogStatus(child, root, "started"))
	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_THREAD, child, `{"workflow_id":"wf-child"}`)
	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION, child+":review",
		`{"node_id":"review","node_type":"agent","status":2,"workflow_id":"wf-child"}`)
	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_TOOL_CALL, "tool-toolu_1",
		`{"tool_call_id":"toolu_1","tool_name":"shell","status":"executing"}`)
	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_TOOL_CALL, "tool-toolu_1",
		`{"tool_call_id":"toolu_1","tool_name":"shell","status":"completed"}`)

	msg := benchWrite(chat, cw, "msg-runlog-1", 1)
	msg.WorkflowID = benchStr(child)
	if _, err := messagewrite.Over(env.Repo).SaveMessageAtomic(ctx, msg); err != nil {
		t.Fatalf("SaveMessageAtomic: %v", err)
	}
	user := benchWrite(chat, cw, "msg-runlog-user", 1)
	user.Role = reliantv1.MessageRole_MESSAGE_ROLE_USER
	user.WorkflowID = benchStr(root)
	if _, err := messagewrite.Over(env.Repo).SaveMessageAtomic(ctx, user); err != nil {
		t.Fatalf("SaveMessageAtomic (user): %v", err)
	}

	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_APPROVAL, "ap-1",
		`{"id":"ap-1","approval_type":"tool_call","status":"pending","title":"run it","workflow_id":"wf-child"}`)
	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_APPROVAL, "ap-1",
		`{"id":"ap-1","approval_type":"tool_call","status":"approved","title":"run it","workflow_id":"wf-child"}`)
	appendRunLogUpdate(t, env, chat, ws, root, runLogStatus(root, "", "paused"))
	appendRunLogUpdate(t, env, chat, ws, root, runLogStatus(root, "", "started")) // after a pause: run.resumed
	appendRunLogUpdate(t, env, chat, ws, child, runLogStatus(child, root, "completed"))
	appendRunLogUpdate(t, env, chat, ws, root, runLogStatus(root, "", "completed", `"outcome":"success"`))

	want := []core.RunLogEventType{
		core.RunLogRunStarted,
		core.RunLogNodeStarted,
		core.RunLogToolCalled,
		core.RunLogMessageCompleted,
		core.RunLogApprovalRequested,
		core.RunLogApprovalDecided,
		core.RunLogRunPaused,
		core.RunLogRunResumed,
		core.RunLogRunCompleted,
	}
	events := listRunLog(t, env, root)
	got := make([]core.RunLogEventType, len(events))
	for i, e := range events {
		got[i] = e.Type
		if e.Seq != int64(i+1) {
			t.Errorf("event %d (%s) has seq %d, want %d", i, e.Type, e.Seq, i+1)
		}
		if e.RunID != root || e.ChatID != chat || e.Version != core.RunLogEventVersion || e.SourceKind != core.RunLogSourceChatUpdate {
			t.Errorf("event %d is %+v", i, e)
		}
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("root's log is %v, want %v", got, want)
	}
	// Who wrote each: the child's node, message and approval name the child.
	for _, i := range []int{1, 3, 4} {
		if events[i].WorkflowID != child {
			t.Errorf("%s names workflow %q, want the child %q", events[i].Type, events[i].WorkflowID, child)
		}
	}
	// The message event carries the id, not the content.
	var payload map[string]any
	if err := json.Unmarshal(events[3].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["message_id"] != "msg-runlog-1" || payload["role"] != "assistant" {
		t.Errorf("message.completed payload = %s", events[3].Payload)
	}
	// The source row is the ledger row it projects.
	if n := countRunLogRows(t, env, `SELECT count(*) FROM chat_updates WHERE id = $1`, events[0].SourceID); n != 1 {
		t.Errorf("source_id %q names no chat_updates row", events[0].SourceID)
	}
	// Nothing was filed under the child.
	if n := countRunLogRows(t, env, `SELECT count(*) FROM run_event_log WHERE run_id = $1`, child); n != 0 {
		t.Errorf("the child has %d events of its own, want 0", n)
	}
	// after_seq resumes, limit bounds.
	page, err := store.ListRunLogEvents(ctx, env.ORM, root, 3, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || page[0].Seq != 4 || page[1].Seq != 5 {
		t.Fatalf("after_seq 3, limit 2 = %+v, want seqs 4 and 5", page)
	}
}

// A rolled-back ledger write leaves no event and takes its seq back; an
// unmapped type writes nothing at all, counter included.
func TestRunEventLog_RollbackAndUnmapped(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx := context.Background()
	const chat, root = "chat-runlog-rollback", "wf-rollback"
	seedRunLogRun(t, env, chat, root)

	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_REFETCH, "refetch-x", `{"type":"x"}`)
	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_THREAD, root, `{"workflow_id":"wf-rollback"}`)
	if n := countRunLogRows(t, env, `SELECT count(*) FROM run_event_log_counters WHERE run_id = $1`, root); n != 0 {
		t.Fatalf("unmapped updates made a counter row")
	}

	errRollback := errors.New("roll back")
	err := env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
		if _, err := store.AppendChatUpdate(ctx, env.ORM, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS, root, runLogStatus(root, "", "started")); err != nil {
			return err
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("RunTx: %v", err)
	}
	if n := countRunLogRows(t, env, `SELECT count(*) FROM run_event_log WHERE run_id = $1`, root); n != 0 {
		t.Fatalf("a rolled-back write left %d events", n)
	}

	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS, root, runLogStatus(root, "", "started"))
	events := listRunLog(t, env, root)
	if len(events) != 1 || events[0].Seq != 1 || events[0].Type != core.RunLogRunStarted {
		t.Fatalf("after the rollback the log is %+v, want run.started at seq 1", events)
	}
}

// An update naming a workflow that has no row (or another chat's) projects
// nothing, and the ledger write still succeeds.
func TestRunEventLog_UnresolvedRunIsSkipped(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	const chat = "chat-runlog-unresolved"
	seedBenchChat(t, env, chat) // no workflows, and chats.workflow_id is NULL
	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION, "ghost:n",
		`{"node_id":"n","status":2,"workflow_id":"ghost"}`)
	appendRunLogUpdate(t, env, chat, reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_TOOL_CALL, "tool-t",
		`{"tool_call_id":"t","tool_name":"shell","status":"executing"}`)
	if n := countRunLogRows(t, env, `SELECT count(*) FROM run_event_log WHERE chat_id = $1`, chat); n != 0 {
		t.Fatalf("%d events for runs that do not resolve", n)
	}
	if n := countRunLogRows(t, env, `SELECT count(*) FROM chat_updates WHERE chat_id = $1`, chat); n != 2 {
		t.Fatalf("the ledger holds %d rows, want both writes", n)
	}
}

// Invalid root claims and parent chains must not create a log or mutate an
// existing run's sequence/lifecycle, even though their ledger writes commit.
func TestRunEventLog_ForeignAndMissingRootsAreSkipped(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"missing status", "foreign status", "child status", "foreign parent", "foreign intermediate parent"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			env := storetest.New(t)
			ctx := context.Background()
			const chat, root, child = "chat-local", "root-local", "child-local"
			const foreignChat, foreignRoot, foreignChild = "chat-foreign", "root-foreign", "child-foreign"
			seedRunLogRun(t, env, chat, root, child)
			seedRunLogRun(t, env, foreignChat, foreignRoot, foreignChild)
			ws := reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_WORKFLOW_STATUS
			appendRunLogUpdate(t, env, chat, ws, root, runLogStatus(root, "", "started"))
			appendRunLogUpdate(t, env, foreignChat, ws, foreignRoot, runLogStatus(foreignRoot, "", "started"))

			typ, workflow := ws, "missing"
			switch scenario {
			case "foreign status":
				workflow = foreignRoot
			case "child status":
				workflow = child // payload incorrectly claims it is a root
			case "foreign parent", "foreign intermediate parent":
				typ, workflow = reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION, child
				parent := foreignRoot
				if scenario == "foreign intermediate parent" {
					parent = foreignChild
					if _, err := env.SQL.ExecContext(ctx, `UPDATE workflows SET parent_id = $2 WHERE id = $1`, foreignChild, root); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := env.SQL.ExecContext(ctx, `UPDATE workflows SET parent_id = $2 WHERE id = $1`, child, parent); err != nil {
					t.Fatal(err)
				}
			}
			data := runLogStatus(workflow, "", "paused")
			if typ != ws {
				data = fmt.Sprintf(`{"node_id":"n","status":2,"workflow_id":%q}`, workflow)
			}
			appendRunLogUpdate(t, env, chat, typ, workflow, data)

			if n := countRunLogRows(t, env, `SELECT count(*) FROM chat_updates WHERE chat_id = $1`, chat); n != 2 {
				t.Fatalf("ledger holds %d rows, want both writes", n)
			}
			if n := countRunLogRows(t, env, `SELECT count(*) FROM run_event_log`); n != 2 {
				t.Fatalf("log holds %d rows, want only the two valid events", n)
			}
			if n := countRunLogRows(t, env, `SELECT count(*) FROM run_event_log_counters`); n != 2 {
				t.Fatalf("got %d counters, want only the two valid runs", n)
			}
			if n := countRunLogRows(t, env, `SELECT count(*) FROM run_event_log_counters WHERE last_seq = 1 AND lifecycle = 'run.started'`); n != 2 {
				t.Fatalf("only %d counters unchanged, want both", n)
			}
		})
	}
}

// Concurrent appends to one run, each in its own READ COMMITTED transaction
// and straight through ProjectRunEvent (no chat counter to serialize them),
// take seqs 1..N exactly once each; a reader resuming with after_seq the whole
// time sees every seq as exactly last+1, never a gap, never out of order.
func TestRunEventLog_ConcurrentAppendsAreDenseAndResumable(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const chat, root, writers = "chat-runlog-concurrent", "wf-concurrent", 24
	seedRunLogRun(t, env, chat, root)

	start := make(chan struct{})
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			row := &store.ChatUpdate{
				ID:         fmt.Sprintf("%s-c%d", chat, i),
				ChatID:     chat,
				UpdateType: reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_NODE_EXECUTION,
				EntityID:   fmt.Sprintf("%s:n%d", root, i),
				Data:       fmt.Sprintf(`{"node_id":"n%d","status":2,"workflow_id":%q}`, i, root),
				CreatedAt:  runLogNow,
			}
			errs <- env.ORM.RunTx(ctx, orm.ReadCommitted, func(ctx context.Context) error {
				return store.ProjectRunEvent(ctx, env.ORM, row)
			})
		}()
	}

	type readResult struct {
		seen []int64
		err  error
	}
	read := make(chan readResult, 1)
	go func() {
		var last int64
		var seen []int64
		for last < writers {
			if ctx.Err() != nil {
				read <- readResult{seen, fmt.Errorf("reader stopped at seq %d: %w", last, ctx.Err())}
				return
			}
			page, err := store.ListRunLogEvents(ctx, env.ORM, root, last, 5)
			if err != nil {
				read <- readResult{seen, err}
				return
			}
			for _, e := range page {
				if e.Seq != last+1 {
					read <- readResult{seen, fmt.Errorf("after seq %d the reader saw %d", last, e.Seq)}
					return
				}
				last = e.Seq
				seen = append(seen, e.Seq)
			}
		}
		read <- readResult{seen, nil}
	}()

	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	res := <-read
	if res.err != nil {
		t.Fatal(res.err)
	}
	if len(res.seen) != writers {
		t.Fatalf("the reader saw %d events, want %d", len(res.seen), writers)
	}

	events := listRunLog(t, env, root)
	seqs := make([]int64, len(events))
	sources := map[string]bool{}
	for i, e := range events {
		seqs[i] = e.Seq
		sources[e.SourceID] = true
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Fatalf("seqs are %v, want 1..%d", seqs, writers)
		}
	}
	if len(sources) != writers {
		t.Fatalf("%d distinct sources, want %d", len(sources), writers)
	}
	if n := countRunLogRows(t, env, `SELECT last_seq FROM run_event_log_counters WHERE run_id = $1`, root); n != writers {
		t.Fatalf("counter last_seq = %d, want %d", n, writers)
	}
}

// run_event_log's CHECK lists exactly core.RunLogEventTypes.
func TestRunLogEventTypesMatchTheCheck(t *testing.T) {
	t.Parallel()
	env := storetest.New(t)
	var def string
	if err := env.SQL.QueryRowContext(context.Background(), `
		SELECT pg_get_constraintdef(oid) FROM pg_constraint
		 WHERE conname = 'run_event_log_event_type_check'`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	var inCheck []string
	for _, m := range regexp.MustCompile(`'([a-z]+\.[a-z]+)'`).FindAllStringSubmatch(def, -1) {
		inCheck = append(inCheck, m[1])
	}
	var inGo []string
	for _, typ := range core.RunLogEventTypes {
		inGo = append(inGo, string(typ))
	}
	sort.Strings(inCheck)
	sort.Strings(inGo)
	if fmt.Sprint(inCheck) != fmt.Sprint(inGo) {
		t.Fatalf("the CHECK allows %v, core.RunLogEventTypes is %v", inCheck, inGo)
	}
}
