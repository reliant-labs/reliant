// Copyright (c) 2026 Reliant Labs

package linear_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/linearissue"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/netguard/netguardtest"
)

// issueStore stands in for Linear's issues: it keeps what issueCreate makes by
// the id the caller chose, refuses a second create of that id, and answers
// issue(id:). The two failure switches apply to the next call of their kind.
type issueStore struct {
	mu      sync.Mutex
	t       *testing.T
	issues  map[string]map[string]any
	creates []map[string]any
	reads   int
	// loseCreate makes the issue and then drops the connection, so the
	// caller never hears of it.
	loseCreate bool
	createFail *fakeAnswer
	readFail   *fakeAnswer
	// readFailAfterCreate is the readFail a create leaves behind.
	readFailAfterCreate *fakeAnswer
	// readsDown fails every read.
	readsDown bool
	// acceptsTakenIDs overwrites rather than refuses a second create of one
	// id: Linear documents neither.
	acceptsTakenIDs bool
}

type fakeAnswer struct {
	status int
	body   string
}

func (s *issueStore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	var req struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}
	assert.NoError(s.t, json.Unmarshal(raw, &req), "%s", raw)
	answer := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(f *fakeAnswer) {
		w.Header().Set("Content-Type", "application/json")
		if f.status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "30")
		}
		w.WriteHeader(f.status)
		_, _ = w.Write([]byte(f.body))
	}
	gqlError := func(message string) {
		answer(200, map[string]any{"data": nil, "errors": []any{map[string]any{"message": message}}})
	}

	if strings.Contains(req.Query, "issueCreate(") {
		input, _ := req.Variables["i"].(map[string]any)
		s.creates = append(s.creates, input)
		s.readFail = s.readFailAfterCreate
		if f := s.createFail; f != nil {
			s.createFail = nil
			fail(f)
			return
		}
		id, _ := input["id"].(string)
		if _, taken := s.issues[id]; taken && !s.acceptsTakenIDs {
			// Linear documents no wording for this; nothing may depend on it.
			gqlError("whatever Linear says")
			return
		}
		issue := map[string]any{"id": id, "identifier": "ENG-7", "url": "https://linear.app/example/issue/ENG-7"}
		s.issues[id] = issue
		if s.loseCreate {
			s.loseCreate = false
			panic(http.ErrAbortHandler)
		}
		answer(200, map[string]any{"data": map[string]any{"issueCreate": map[string]any{"success": true, "issue": issue}}})
		return
	}

	s.reads++
	if s.readsDown {
		fail(&fakeAnswer{503, `{}`})
		return
	}
	if f := s.readFail; f != nil {
		s.readFail = nil
		fail(f)
		return
	}
	id, _ := req.Variables["id"].(string)
	issue, ok := s.issues[id]
	if !ok {
		gqlError("Entity not found: Issue")
		return
	}
	answer(200, map[string]any{"data": map[string]any{"issue": issue}})
}

// createRunner runs issue.create against store as one execution of a step.
func createRunner(t *testing.T, store *issueStore) func(executionKey string, params map[string]any) (*httpaction.Result, error) {
	t.Helper()
	store.t = t
	store.issues = map[string]map[string]any{}
	srv := netguardtest.NewTLSServer(t, store)
	m := proto.Clone(shipped(t)).(*reliantv1.IntegrationManifest)
	m.Connection.BaseUrl = srv.URL
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	a, ok := manifest.Action(m, "issue.create")
	require.True(t, ok)
	runner := httpaction.NewRunner(netguardtest.Guard()).WithRootCAs(pool)
	return func(executionKey string, params map[string]any) (*httpaction.Result, error) {
		return runner.RunAuthenticated(context.Background(), m, a, params, credSource{},
			httpaction.CallSite{RunID: "run-1", NodeID: "n", ExecutionKey: executionKey})
	}
}

func newIssueParams() map[string]any {
	return map[string]any{"team_id": someID, "title": "Checkout times out"}
}

func TestLinearIssueCreateSendsWhatItIsGiven(t *testing.T) {
	store := &issueStore{}
	run := createRunner(t, store)
	params := map[string]any{
		"team_id": someID, "title": "{{ not a template }}", "description": "# Steps\n{{ nor this }}",
		"assignee_id": "u1", "state_id": "s1", "label_ids": []any{"l1", "l2"}, "priority": float64(0),
		"project_id": "p1", "parent_id": "ENG-1", "due_date": "2027-01-31",
	}
	res, err := run("exec-1", params)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	id := linearissue.ID("exec-1")
	assert.Equal(t, map[string]any{"id": id, "identifier": "ENG-7", "url": "https://linear.app/example/issue/ENG-7"}, res.Data)
	require.Len(t, store.creates, 1)
	assert.Equal(t, map[string]any{
		"id": id, "teamId": someID, "title": "{{ not a template }}", "description": "# Steps\n{{ nor this }}",
		"assigneeId": "u1", "stateId": "s1", "labelIds": []any{"l1", "l2"}, "priority": float64(0),
		"projectId": "p1", "parentId": "ENG-1", "dueDate": "2027-01-31",
	}, store.creates[0])
	assert.Equal(t, 1, store.reads, "one look for the issue before creating it")

	parsed, err := uuid.Parse(id)
	require.NoError(t, err)
	assert.Equal(t, uuid.Version(4), parsed.Version(), "Linear takes a chosen id in UUID v4 form")
}

// Optional fields a template left empty are left out, never sent as "" for
// Linear to refuse or to read as "clear it".
func TestLinearIssueCreateLeavesOutEmptyFields(t *testing.T) {
	store := &issueStore{}
	run := createRunner(t, store)
	params := newIssueParams()
	params["assignee_id"], params["description"], params["due_date"], params["label_ids"] = "", "", "", []any{}
	res, err := run("exec-1", params)
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, map[string]any{"id": linearissue.ID("exec-1"), "teamId": someID, "title": "Checkout times out"}, store.creates[0])
}

// Every retry of one execution asks for the same issue, so there is only ever
// one of it; another execution of the step makes its own.
func TestLinearIssueCreateMakesOneIssuePerExecution(t *testing.T) {
	store := &issueStore{}
	run := createRunner(t, store)
	first, err := run("exec-1", newIssueParams())
	require.NoError(t, err)
	require.False(t, first.IsError, first.Content)

	again, err := run("exec-1", newIssueParams())
	require.NoError(t, err)
	require.False(t, again.IsError, again.Content)
	assert.Equal(t, first.Data, again.Data)
	assert.Len(t, store.creates, 1, "the retry finds the issue and sends no create")

	other, err := run("exec-2", newIssueParams())
	require.NoError(t, err)
	require.False(t, other.IsError, other.Content)
	assert.NotEqual(t, first.Data["id"], other.Data["id"])
	assert.Len(t, store.issues, 2)
}

// A retry depends on nothing Linear does with an id it already has.
func TestLinearIssueCreateRetryNeverSendsASecondCreate(t *testing.T) {
	store := &issueStore{acceptsTakenIDs: true}
	run := createRunner(t, store)
	for range 3 {
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.False(t, res.IsError, res.Content)
	}
	assert.Len(t, store.creates, 1)
}

// Two attempts of one execution can overlap: the second sends its create
// after looking, Linear refuses the taken id, and the issue is read back.
func TestLinearIssueCreateRefusedTakenIDIsReadBack(t *testing.T) {
	store := &issueStore{}
	run := createRunner(t, store)
	first, err := run("exec-1", newIssueParams())
	require.NoError(t, err)
	store.readFail = &fakeAnswer{200, `{"data":null,"errors":[{"message":"Entity not found: Issue"}]}`}
	again, err := run("exec-1", newIssueParams())
	require.NoError(t, err)
	require.False(t, again.IsError, again.Content)
	assert.Equal(t, first.Data, again.Data)
	assert.Len(t, store.creates, 2)
	assert.Len(t, store.issues, 1)
}

// A create whose answer never arrives, and one answered with a server error,
// are settled by reading the chosen id.
func TestLinearIssueCreateRecoversALostAnswer(t *testing.T) {
	store := &issueStore{}
	run := createRunner(t, store)
	store.loseCreate = true
	res, err := run("exec-1", newIssueParams())
	require.NoError(t, err)
	require.False(t, res.IsError, res.Content)
	assert.Equal(t, "ENG-7", res.Data["identifier"])
	assert.Len(t, store.issues, 1)
	assert.Equal(t, 2, store.reads)
}

func TestLinearIssueCreateFailures(t *testing.T) {
	t.Run("refused input is the refusal, and nothing is made", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		store.createFail = &fakeAnswer{200, `{"data":null,"errors":[{"message":"Argument Validation Error ` + linearToken + `"}]}`}
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.False(t, res.Retryable)
		assert.Contains(t, res.Content, "Argument Validation Error")
		assert.NotContains(t, res.Content, linearToken)
		assert.Empty(t, store.issues)
	})
	t.Run("server error stays retryable", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		store.createFail = &fakeAnswer{503, `{}`}
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.True(t, res.Retryable)
		assert.Equal(t, 503, res.StatusCode)
	})
	// A rate limit means "nothing was written", which a server error on
	// the create does not: the create's own answer stands.
	t.Run("server error then a rate limited read stays a server error", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		store.createFail = &fakeAnswer{503, `{}`}
		store.readFailAfterCreate = &fakeAnswer{429, `{"errors":[{"message":"Rate limit exceeded"}]}`}
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.Equal(t, 503, res.StatusCode)
		assert.Empty(t, res.RateLimited)
	})
	t.Run("rate limit is reported to be waited out", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		store.createFail = &fakeAnswer{429, `{"errors":[{"message":"Rate limit exceeded","extensions":{"code":"RATELIMITED"}}]}`}
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.True(t, res.Retryable)
		assert.NotEmpty(t, res.RateLimited)
		assert.Equal(t, 1, store.reads, "no further request against a rate limit")
	})
	t.Run("rate limited look is waited out before anything is created", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		store.readFail = &fakeAnswer{429, `{"errors":[{"message":"Rate limit exceeded"}]}`}
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.NotEmpty(t, res.RateLimited)
		assert.Empty(t, store.creates)
	})
	t.Run("nothing is created while Linear cannot say whether it exists", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		store.readsDown = true
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.True(t, res.Retryable)
		assert.Empty(t, store.creates)
	})
	t.Run("a read that cannot tell leaves the step retryable", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		_, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		store.readsDown = true
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.True(t, res.Retryable)
		assert.Len(t, store.issues, 1)
		assert.Len(t, store.creates, 1)
	})
	t.Run("refused credential says to reconnect", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		store.createFail = &fakeAnswer{400, `{"errors":[{"message":"nope","extensions":{"code":"AUTHENTICATION_ERROR"}}]}`}
		res, err := run("exec-1", newIssueParams())
		require.NoError(t, err)
		require.True(t, res.IsError)
		assert.False(t, res.Retryable)
		assert.Contains(t, res.Content, "reconnect Linear in Settings")
	})
	t.Run("title and team are required", func(t *testing.T) {
		store := &issueStore{}
		run := createRunner(t, store)
		for _, params := range []map[string]any{{"team_id": someID}, {"title": "t"}, {"team_id": someID, "title": ""}} {
			_, err := run("exec-1", params)
			assert.Error(t, err, "%v", params)
		}
		assert.Empty(t, store.creates)
	})
}

// The ids issue.create takes come from team.list and user.list.
func TestLinearLookups(t *testing.T) {
	f := newFake(t, 200, nil, `{"data":{"teams":{"nodes":[{"id":"t1","key":"ENG","name":"Engineering"}]}}}`)
	res := f.run("team.list", map[string]any{"key": "eng"})
	require.False(t, res.IsError, res.Content)
	_, vars := f.sent()
	assert.Equal(t, map[string]any{"f": map[string]any{"key": map[string]any{"eqIgnoreCase": "eng"}}}, vars)
	assert.Equal(t, []any{map[string]any{"id": "t1", "key": "ENG", "name": "Engineering"}}, res.Data["teams"])

	f = newFake(t, 200, nil, `{"data":{"users":{"nodes":[{"id":"u1","name":"Sam Doe","displayName":"sam"}]}}}`)
	res = f.run("user.list", map[string]any{"email": "sam@example.com"})
	require.False(t, res.IsError, res.Content)
	_, vars = f.sent()
	assert.Equal(t, map[string]any{"f": map[string]any{"email": map[string]any{"eqIgnoreCase": "sam@example.com"}}}, vars)
	assert.Equal(t, []any{map[string]any{"id": "u1", "name": "Sam Doe", "displayName": "sam"}}, res.Data["users"])

	f = newFake(t, 200, nil, `{"data":{"users":{"nodes":[]}}}`)
	res = f.run("user.list", map[string]any{"name": "sam"})
	require.False(t, res.IsError, res.Content)
	_, vars = f.sent()
	assert.Equal(t, map[string]any{"f": map[string]any{"name": map[string]any{"containsIgnoreCase": "sam"}}}, vars)
}
