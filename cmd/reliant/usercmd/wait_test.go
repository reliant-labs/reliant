// Copyright (c) 2026 Reliant Labs
package usercmd

import (
	"context"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/reliant-labs/reliant/cmd/reliant/cliconn"
	"github.com/reliant-labs/reliant/cmd/reliant/cliconn/cliconntest"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

var updateWaitGolden = flag.Bool("update-wait-golden", false,
	"rewrite testdata/wait/*.golden from the current output")

// checkWaitGolden compares got with testdata/wait/<name>. The --json goldens
// are the commands' documented stable shape: a diff that renames or drops a
// field breaks every script reading it (v1).
// Regenerate with: go test ./cmd/reliant/usercmd -run TestWait -update-wait-golden
func checkWaitGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "wait", name)
	if *updateWaitGolden {
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o644))
		return
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "reading %s (regenerate with -update-wait-golden)", path)
	assert.Equal(t, string(want), got, "%s differs (regenerate with -update-wait-golden)", path)
}

func fixtureWait() *reliantv1.Wait {
	at := func(s string) *timestamppb.Timestamp {
		ts, err := time.Parse(time.RFC3339, s)
		if err != nil {
			panic(err)
		}
		return timestamppb.New(ts)
	}
	return &reliantv1.Wait{
		Id: "w_1", ChatId: "chat-1", ThreadId: "thread-1", ToolCallId: "call-1", UserId: "user-1", OrgId: "acme",
		Title: "PR reliant-labs/reliant#1234 merged", Mode: reliantv1.WaitMode_WAIT_MODE_ANY,
		Conditions: []*reliantv1.WaitCondition{
			{Kind: &reliantv1.WaitCondition_GithubPullRequest{GithubPullRequest: &reliantv1.GitHubPullRequestCondition{
				Repository: "reliant-labs/reliant", RepositoryId: "42", Number: 1234, Until: reliantv1.GitHubPullRequestCondition_UNTIL_MERGED,
			}}},
			{Kind: &reliantv1.WaitCondition_TimeAt{TimeAt: &reliantv1.TimeAtCondition{At: at("2026-12-19T09:00:00Z")}}},
		},
		LeafStatus: []*reliantv1.WaitLeafStatus{
			{Index: 0, Met: false, CheckedAt: at("2026-12-17T10:00:00Z")},
			{Index: 1, Met: false},
		},
		ResumeNote:  "Rebase #1240 onto main.",
		Deadline:    at("2026-12-19T09:00:00Z"),
		State:       reliantv1.WaitState_WAIT_STATE_OPEN,
		NextCheckAt: at("2026-12-17T10:15:00Z"), CheckCount: 3, LastCheckedAt: at("2026-12-17T10:00:00Z"),
		CreatedAt: at("2026-12-16T09:00:00Z"),
	}
}

// fakeWaitService answers the wait commands with fixtureWait.
type fakeWaitService struct {
	reliantv1connect.UnimplementedWaitServiceHandler
	mu        sync.Mutex
	lists     []*reliantv1.ListWaitsRequest
	cancelled []*reliantv1.CancelWaitRequest
}

func (f *fakeWaitService) ListWaits(_ context.Context, r *connect.Request[reliantv1.ListWaitsRequest]) (*connect.Response[reliantv1.ListWaitsResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, proto.Clone(r.Msg).(*reliantv1.ListWaitsRequest))
	// Two pages: the command follows the token to the end.
	if r.Msg.GetPageToken() == "" {
		return connect.NewResponse(&reliantv1.ListWaitsResponse{Waits: []*reliantv1.Wait{fixtureWait()}, NextPageToken: "page-2"}), nil
	}
	second := fixtureWait()
	second.Id, second.Title, second.Conditions, second.LeafStatus = "w_0", "Checks on abc1234", nil, nil
	return connect.NewResponse(&reliantv1.ListWaitsResponse{Waits: []*reliantv1.Wait{second}}), nil
}

func (f *fakeWaitService) GetWait(_ context.Context, r *connect.Request[reliantv1.GetWaitRequest]) (*connect.Response[reliantv1.GetWaitResponse], error) {
	if r.Msg.GetWaitId() != "w_1" {
		return nil, connect.NewError(connect.CodeNotFound, nil)
	}
	return connect.NewResponse(&reliantv1.GetWaitResponse{Wait: fixtureWait()}), nil
}

func (f *fakeWaitService) CancelWait(_ context.Context, r *connect.Request[reliantv1.CancelWaitRequest]) (*connect.Response[reliantv1.CancelWaitResponse], error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, proto.Clone(r.Msg).(*reliantv1.CancelWaitRequest))
	w := fixtureWait()
	w.State, w.Outcome, w.CancelledBy, w.OutcomeReason, w.NextCheckAt = reliantv1.WaitState_WAIT_STATE_CANCELLED,
		reliantv1.WaitOutcome_WAIT_OUTCOME_CANCELLED, "user", r.Msg.GetReason(), nil
	return connect.NewResponse(&reliantv1.CancelWaitResponse{Wait: w}), nil
}

func newWaitServer(t *testing.T) *fakeWaitService {
	t.Helper()
	cliconntest.Isolate(t)
	fake := &fakeWaitService{}
	mux := http.NewServeMux()
	p, h := reliantv1connect.NewWaitServiceHandler(fake)
	mux.Handle(p, h)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cliconntest.LoginFor(t, srv.URL, fakeLoginToken)
	t.Setenv(cliconn.EnvServerURL, srv.URL)
	t.Setenv(daemonpolicy.AgentShellEnv, "")
	return fake
}

// `wait list --json` is reliant.v1.ListWaitsResponse with every page in it,
// snake_case and every field present: the documented stable shape.
func TestWaitListJSON(t *testing.T) {
	fake := newWaitServer(t)
	stdout, stderr, err := execute(t, "wait", "list", "--chat", "chat-1", "--json")
	require.NoError(t, err, stderr)
	checkWaitGolden(t, "list.json.golden", stdout)

	require.Len(t, fake.lists, 2, "the command follows next_page_token")
	assert.Equal(t, "chat-1", fake.lists[0].GetChatId())
	assert.Equal(t, []reliantv1.WaitState{reliantv1.WaitState_WAIT_STATE_OPEN}, fake.lists[0].GetStates(), "open waits by default")
	assert.Equal(t, "page-2", fake.lists[1].GetPageToken())
}

func TestWaitListAllAsksEveryState(t *testing.T) {
	fake := newWaitServer(t)
	stdout, stderr, err := execute(t, "wait", "list", "--all")
	require.NoError(t, err, stderr)
	checkWaitGolden(t, "list.golden", stdout)
	assert.Nil(t, fake.lists[0].ChatId, "no --chat: the caller's own waits")
	assert.Empty(t, fake.lists[0].GetStates(), "--all: every state")
}

func TestWaitShow(t *testing.T) {
	newWaitServer(t)
	stdout, stderr, err := execute(t, "wait", "show", "w_1", "--json")
	require.NoError(t, err, stderr)
	checkWaitGolden(t, "show.json.golden", stdout)

	stdout, stderr, err = execute(t, "wait", "show", "w_1")
	require.NoError(t, err, stderr)
	checkWaitGolden(t, "show.golden", stdout)
}

func TestWaitCancel(t *testing.T) {
	fake := newWaitServer(t)
	stdout, stderr, err := execute(t, "wait", "cancel", "w_1", "--reason", "merged by hand")
	require.NoError(t, err, stderr)
	assert.Equal(t, "Cancelled wait w_1 (PR reliant-labs/reliant#1234 merged). Chat chat-1 does not resume for it.\n", stdout)
	require.Len(t, fake.cancelled, 1)
	assert.Equal(t, "merged by hand", fake.cancelled[0].GetReason())
}

// An agent's shell cannot cancel a wait through the user's CLI login: the
// command refuses before it calls the server, naming the agent's own tool.
func TestWaitCancelIsRefusedFromAnAgentShell(t *testing.T) {
	fake := newWaitServer(t)
	t.Setenv(daemonpolicy.AgentShellEnv, "1")
	_, _, err := execute(t, "wait", "cancel", "w_1")
	require.ErrorIs(t, err, errAgentCannotCancelWait)
	assert.Empty(t, fake.cancelled, "nothing reached the server")

	// Reading stays open to an agent.
	_, stderr, err := execute(t, "wait", "show", "w_1")
	require.NoError(t, err, stderr)
}
