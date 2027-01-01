// Copyright (c) 2027 Reliant Labs
package workersetup

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/chataccess"
	"github.com/reliant-labs/reliant/internal/credentials/provideraccounts"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm"
	"github.com/reliant-labs/reliant/internal/llm/drivers"
	"github.com/reliant-labs/reliant/internal/llm/drivers/registry"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/handlers"
	"github.com/reliant-labs/reliant/internal/workflow/runtime/activities/types"
)

// A provider answers 401 while the account store cannot say whether a newer token exists. These
// tests send the request through each provider's real client (its SDK, transports and retry
// ladder), the real CallLLM activity and the real activity wrapper, and read the error as Temporal
// gets it. Only the provider and the one read that fails are stand-ins.

// signInProvider is one provider whose sign-in is refreshed by its driver's transport.
type signInProvider struct {
	id, model string
	// token makes an access token that expires at the given time.
	token func(t *testing.T, name string, expires time.Time) string
	// refusal is the provider's 401, reply a stream that answers "pong".
	refusal, reply string
}

func plainToken(_ *testing.T, name string, _ time.Time) string { return name }

func jwtToken(t *testing.T, name string, expires time.Time) string {
	t.Helper()
	claims, err := json.Marshal(map[string]any{
		"exp": expires.Unix(), "jti": name,
		"https://api.openai.com/auth": map[string]any{"chatgpt_account_id": "acct-1"},
	})
	require.NoError(t, err)
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(`{"alg":"none"}`)) + "." + enc.EncodeToString(claims) + ".sig"
}

var signInProviders = []signInProvider{
	{
		id: "claude", model: "claude-5.5-opus@claude", token: plainToken,
		refusal: `{"type":"error","error":{"type":"authentication_error","message":"OAuth token has expired"}}`,
		reply: "event: message_start\n" +
			`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":0}}}` + "\n\n" +
			"event: content_block_start\n" + `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
			"event: content_block_delta\n" + `data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"pong"}}` + "\n\n" +
			"event: content_block_stop\n" + `data: {"type":"content_block_stop","index":0}` + "\n\n" +
			"event: message_delta\n" + `data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}` + "\n\n" +
			"event: message_stop\n" + `data: {"type":"message_stop"}` + "\n\n",
	},
	{
		id: "codex", model: "gpt-5.6-sol@codex", token: jwtToken,
		refusal: `{"error":{"code":"token_expired","message":"Provided authentication token is expired."}}`,
		reply: "event: response.output_text.delta\n" +
			`data: {"type":"response.output_text.delta","sequence_number":0,"item_id":"msg_1","output_index":0,"content_index":0,"delta":"pong"}` + "\n\n" +
			"event: response.completed\n" +
			`data: {"type":"response.completed","sequence_number":1,"response":{"id":"resp_1","status":"completed","output":[{"type":"message","id":"msg_1","role":"assistant","status":"completed","phase":"final_answer","content":[{"type":"output_text","text":"pong","annotations":[]}]}]}}` + "\n\n",
	},
	{
		id: "antigravity", model: "gemini-3.8-flash@antigravity", token: plainToken,
		refusal: `{"error":{"code":401,"status":"UNAUTHENTICATED","message":"Request had invalid authentication credentials."}}`,
		reply:   `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"pong"}]},"finishReason":"STOP"}]}}` + "\n\n",
	},
}

// outageStore is the real account store with a stand-in for the read of one account, which is the
// read the token refresh and the reload after a 401 make.
type outageStore struct {
	provideraccounts.Service
	mu    sync.Mutex
	reads int
	// read answers the n-th (1-based) read instead of the store when it returns an error.
	read func(ctx context.Context, n int) error
}

func (s *outageStore) GetProviderAccountWithSecrets(ctx context.Context, userID, accountID string) (*core.AccountWithSecrets, error) {
	s.mu.Lock()
	s.reads++
	n := s.reads
	s.mu.Unlock()
	if s.read != nil {
		if err := s.read(ctx, n); err != nil {
			return nil, err
		}
	}
	return s.Service.GetProviderAccountWithSecrets(ctx, userID, accountID)
}

// refusedConnection is what pgx returns when nothing listens at the database's address.
func refusedConnection(t *testing.T) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err := pgconn.Connect(ctx, "postgres://u:p@127.0.0.1:1/db?sslmode=disable")
	require.Error(t, err)
	return err
}

func hangingRead(ctx context.Context, _ int) error {
	<-ctx.Done()
	return ctx.Err()
}

// oneHostListener lets net/http serve the Claude driver, which writes an exact-cased "host" header
// beside Go's own Host line. net/http refuses the two, so the driver's is dropped.
type oneHostListener struct{ net.Listener }

func (l oneHostListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &oneHostConn{Conn: conn}, nil
}

// listenOnPlainPort listens on a port without the digits of an HTTP error. The error of a failed
// request holds the server's address, and the runtime looks for a status anywhere in that text: on
// port 42979 a 401 was classified as a 429.
func listenOnPlainPort(t *testing.T) net.Listener {
	t.Helper()
	for range 1000 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		if _, port, _ := net.SplitHostPort(ln.Addr().String()); !statusDigits.MatchString(port) {
			return ln
		}
		_ = ln.Close()
	}
	t.Fatal("no port without the digits of an HTTP status")
	return nil
}

var statusDigits = regexp.MustCompile(`[45]\d\d`)

type oneHostConn struct {
	net.Conn
	r io.Reader // nil until the request's headers are read
}

func (c *oneHostConn) Read(p []byte) (int, error) {
	if c.r == nil {
		in := bufio.NewReader(c.Conn)
		var head bytes.Buffer
		for {
			line, err := in.ReadBytes('\n')
			if err != nil {
				return 0, err
			}
			if !bytes.HasPrefix(line, []byte("host:")) {
				head.Write(line)
			}
			if len(bytes.TrimSpace(line)) == 0 {
				break
			}
		}
		c.r = io.MultiReader(&head, in)
	}
	return c.r.Read(p)
}

type outageTurn struct {
	provider signInProvider
	// expired is whether the stored access token has expired by our clock.
	expired bool
	// accepts is whether the provider accepts the stored access token all the same.
	accepts bool
	read    func(ctx context.Context, n int) error
	// afterBuild runs once the driver is built, with the account's id.
	afterBuild func(accountID string)
	// afterCall runs once the call has returned, before the account is read for the result.
	afterCall func()
	// beforeRetry gets the result of the first attempt. The step is then tried again, and the
	// second attempt's result is returned.
	beforeRetry func(first outageResult)
	exchange    drivers.ProviderRefresh
}

type outageResult struct {
	text     string
	err      error
	requests []string // the access token of each request the provider got
	stored   core.ProviderAccount
	// summaries are the error summaries the chat was shown while the step could still retry.
	summaries []string
	newToken  string
}

// runOutageTurn sends one chat turn to the provider.
func runOutageTurn(t *testing.T, repo *db.TestDB, turn outageTurn) outageResult {
	t.Helper()
	ctx := context.Background()
	p := turn.provider
	var res outageResult

	expires := time.Now().Add(time.Hour)
	if turn.expired {
		expires = time.Now().Add(-time.Hour)
	}
	oldToken := p.token(t, "old", expires)
	res.newToken = p.token(t, "new", time.Now().Add(2*time.Hour))

	var mu sync.Mutex
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		res.requests = append(res.requests, r.Header.Get("Authorization"))
		n := len(res.requests)
		mu.Unlock()
		old := r.Header.Get("Authorization") == "Bearer "+oldToken
		switch {
		case !old || turn.accepts:
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, p.reply)
		case n == 1:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, p.refusal)
		default:
			// The refused token again: an answer no retry ladder repeats.
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	_ = srv.Listener.Close()
	srv.Listener = oneHostListener{listenOnPlainPort(t)}
	srv.Config.SetKeepAlivesEnabled(false) // one request per connection, as oneHostConn needs
	srv.Start()
	defer srv.Close()

	accounts := &outageStore{Service: db.TestAccounts(t, repo), read: turn.read}
	drivers.InitializeAPIKeyProvider(accounts, rowreads.WithRepo(repo))
	t.Cleanup(func() { drivers.InitializeAPIKeyProvider(accounts.Service, rowreads.WithRepo(repo)) })
	if turn.exchange == nil {
		turn.exchange = func(string) (core.AccountTokens, error) {
			return core.AccountTokens{}, fmt.Errorf("no exchange expected")
		}
	}
	drivers.SetProviderRefreshForTest(t, models.DriverID(p.id), turn.exchange)
	prevClient := drivers.AccountAvailabilityClient
	drivers.AccountAvailabilityClient = func(_ context.Context, id models.DriverID, _ models.DriverConfig) (registry.Client, error) {
		return noCatalog{name: string(id)}, nil
	}
	t.Cleanup(func() { drivers.AccountAvailabilityClient = prevClient })
	prevFor := accountDriverFor
	accountDriverFor = func(ctx context.Context, userID string, cfg models.DriverConfig, m models.Model, opts ...llm.DriverOption) (llm.Driver, error) {
		d, err := drivers.GetDriverForAccount(ctx, userID, cfg, m, append(opts, llm.WithBaseURL(srv.URL))...)
		if err == nil && turn.afterBuild != nil {
			turn.afterBuild(cfg.AccountID)
		}
		return d, err
	}
	t.Cleanup(func() { accountDriverFor = prevFor })

	user, projectID, chatID := "user-"+uuid.NewString(), "project-"+uuid.NewString(), "chat-"+uuid.NewString()
	account, _, err := accounts.UpsertProviderAccount(ctx, core.AccountUpsert{
		UserID: user, Provider: p.id, AuthKind: core.AuthKindOAuth, IdentityKey: p.id + ":" + user,
		Secrets: core.AccountSecrets{Secret: oldToken, Refresh: "rt-1"}, ExpiresAt: expires,
	})
	require.NoError(t, err)
	require.NoError(t, rowreads.Of(repo).CreateProject(ctx, &db.Project{ID: projectID, UserID: user, Name: "p", Path: t.TempDir()}))
	require.NoError(t, rowreads.Of(repo).CreateChat(ctx, &db.Chat{ID: chatID, ProjectID: projectID, UserID: user}))
	_, err = rowreads.Of(repo).CreateThread(ctx, &db.Thread{ID: chatID, ChatID: chatID})
	require.NoError(t, err)
	_, err = store.InsertContextWindow(ctx, repo.ORM(), &db.ContextWindow{ID: chatID + ":" + chatID + ":0", ThreadID: chatID})
	require.NoError(t, err)
	_, err = messagewrite.Over(repo).SaveMessageToThread(ctx, chatID, chatID, int32(reliantv1.MessageRole_MESSAGE_ROLE_USER), "ping", nil, nil, nil)
	require.NoError(t, err)

	callLLM := handlers.NewCallLLMActivity(handlers.CallLLMDeps{
		Store: catalogpintest.Repo(t, repo), Mailbox: store.NewAgentMessageExtStore(repo.ORM()),
		Threads: threads.New(threads.Deps{
			Repo: rowreads.WithRepo(repo), Chats: chataccess.NewFromORM(repo.ORM()),
			Messages: store.NewMessageExtStore(repo.ORM()), Senders: store.NewThreadExtStore(repo.ORM()),
			Signaler: nil, ToolCanceler: nil,
		}),
		Spawns: store.NewToolCallExtStore(repo.ORM()), ConfigProvider: emptyConfig{},
	}).WithAccountRouting(accountRouting(accounts, db.TestOrgAccounts(t, repo), rowreads.WithRepo(repo), repo, nil))
	chatStore := &v2.MockActivityStore{
		CreateStepExecutionFunc:    func(context.Context, *db.StepExecution) error { return nil },
		EmitNodeExecutionEventFunc: func(context.Context, string, *db.NodeExecutionState) error { return nil },
		CreateChatUpdateFunc:       func(context.Context, string, reliantv1.ChatUpdateType, string, string) error { return nil },
	}
	activities := v2.NewActivityRegistry(v2.ActivityRegistryDeps{
		Store: chatStore,
		// The probe the wrapper waits with: the database is back at the first look.
		Workflows: &v2.MockWorkflowRows{LoadWorkflowFunc: func(context.Context, string) (*db.Workflow, error) { return nil, nil }},
	})
	v2.SetDatabaseProbeBackoffForTest(t, activities, time.Millisecond)
	v2.RegisterActivity(activities, callLLM)
	wrapped, err := activities.Get(callLLM.Name())
	require.NoError(t, err)

	var suite temporaltest.WorkflowTestSuite
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivityWithOptions(wrapped, activity.RegisterOptions{Name: callLLM.Name()})
	shown := 0
	attempt := func() {
		val, err := env.ExecuteActivity(callLLM.Name(), types.ActivityInput{
			Runtime: types.RuntimeContext{ChatID: chatID, Thread: chatID},
			Node: &reliantv1.Node{Type: "call_llm", Args: &reliantv1.Node_CallLlm{CallLlm: &reliantv1.CallLLMArgs{
				Model: &reliantv1.CelModelSelector{Value: &reliantv1.CelModelSelector_Literal{Literal: &reliantv1.ModelSelector{Id: p.model}}},
			}}},
		})
		if turn.afterCall != nil {
			turn.afterCall()
		}
		res.err = err
		if err == nil {
			var out reliantv1.CallLLMOutput
			require.NoError(t, val.Get(&out))
			res.text = out.GetResponseText()
		}
		updates := chatStore.CreateChatUpdateCalls()
		res.summaries = errorSummaries(updates[shown:])
		shown = len(updates)
		all, err := accounts.ListProviderAccounts(ctx, user)
		require.NoError(t, err)
		require.Len(t, all, 1)
		require.Equal(t, account.ID, all[0].ID)
		res.stored = all[0]
	}
	attempt()
	if turn.beforeRetry != nil {
		turn.beforeRetry(res)
		mu.Lock()
		res.requests = nil
		mu.Unlock()
		attempt()
	}
	return res
}

func errorSummaries(updates []v2.MockActivityStoreCreateChatUpdateCall) []string {
	var out []string
	for _, update := range updates {
		var data struct {
			ErrorSummary string `json:"error_summary"`
		}
		if update.UpdateType == db.UpdateTypeError && json.Unmarshal([]byte(update.Data), &data) == nil {
			out = append(out, data.ErrorSummary)
		}
	}
	return out
}

func eachSignInProvider(t *testing.T, f func(t *testing.T, p signInProvider)) {
	for _, p := range signInProviders {
		t.Run(p.id, func(t *testing.T) { f(t, p) })
	}
}

// requireWaitsForTheDatabase asserts the verdict on a turn whose 401 nobody could judge.
func requireWaitsForTheDatabase(t *testing.T, res outageResult) {
	t.Helper()
	require.Error(t, res.err)
	assert.Len(t, res.requests, 1, "the refused token is not sent again")
	var app *temporal.ApplicationError
	require.ErrorAs(t, res.err, &app)
	assert.Equal(t, v2.DatabaseUnavailableErrType, app.Type(), "%v", res.err)
	assert.False(t, app.NonRetryable(), "the step is tried again")
	assert.Equal(t, []string{"The database is briefly unavailable — retrying automatically"}, res.summaries)
	assert.Contains(t, app.Message(), "the account's current token could not be read", "the driver's own words arrive")
	assert.NotRegexp(t, `\b401\b`, app.Message())
	assert.Nil(t, res.stored.NeedsReauthAt)
}

// requireRefused asserts that the provider's 401 is the turn's verdict, as it is without an outage.
func requireRefused(t *testing.T, res outageResult) {
	t.Helper()
	require.Error(t, res.err)
	assert.Len(t, res.requests, 1)
	var app *temporal.ApplicationError
	require.ErrorAs(t, res.err, &app)
	assert.Equal(t, "TerminalError", app.Type(), "%v", res.err)
	assert.True(t, app.NonRetryable())
	assert.Regexp(t, `\b401\b`, app.Message())
}

func TestUnauthorized_StoreRefusesTheConnection(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	refused := refusedConnection(t)
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		requireWaitsForTheDatabase(t, runOutageTurn(t, repo, outageTurn{
			provider: p, expired: true, read: func(context.Context, int) error { return refused },
		}))
	})
}

func TestUnauthorized_StoreHangs(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	drivers.SetAccountStoreTimeoutForTest(t, 20*time.Millisecond)
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		requireWaitsForTheDatabase(t, runOutageTurn(t, repo, outageTurn{provider: p, expired: true, read: hangingRead}))
	})
}

// The same hang from a real lock on the table, while the database answers everything else.
func TestUnauthorized_AccountTableLocked(t *testing.T) {
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	drivers.SetAccountStoreTimeoutForTest(t, 50*time.Millisecond)
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second) // ends the lock if the call waits for it
		defer cancel()
		var lock *sql.Tx
		requireWaitsForTheDatabase(t, runOutageTurn(t, repo, outageTurn{
			provider: p, expired: true,
			afterBuild: func(string) {
				if lock != nil {
					return
				}
				var err error
				lock, err = raw.BeginTx(ctx, nil)
				require.NoError(t, err)
				_, err = lock.ExecContext(ctx, `LOCK TABLE provider_accounts IN ACCESS EXCLUSIVE MODE`)
				require.NoError(t, err)
			},
			afterCall: func() {
				require.NotNil(t, lock)
				require.NoError(t, lock.Rollback(), "the call returned while the table was still locked")
			},
		}))
	})
}

// The reload after the 401 still works and the refresh that follows it does not.
func TestUnauthorized_StoreGoesAwayBeforeTheRefresh(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	refused := refusedConnection(t)
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		requireWaitsForTheDatabase(t, runOutageTurn(t, repo, outageTurn{provider: p, read: func(_ context.Context, n int) error {
			if n == 1 {
				return nil
			}
			return refused
		}}))
	})
}

// pgx's closed connection says no more than "conn closed". The chat must still name the database:
// the error holds the provider's address, and the web page would ask for a new sign-in.
func TestUnauthorized_ConnectionClosed(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		requireWaitsForTheDatabase(t, runOutageTurn(t, repo, outageTurn{
			provider: p, expired: true, read: func(context.Context, int) error { return fmt.Errorf("get account: %w", pgconn.ErrConnClosed) },
		}))
	})
}

// The connection is cut while the account is read: the step waits, and its next attempt goes on.
func TestUnauthorized_ConnectionCutThenBack(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		var away atomic.Bool
		away.Store(true)
		res := runOutageTurn(t, repo, outageTurn{
			provider: p, expired: true,
			read: func(context.Context, int) error {
				if away.Load() {
					return fmt.Errorf("get account: %w", io.ErrUnexpectedEOF)
				}
				return nil
			},
			beforeRetry: func(first outageResult) {
				requireWaitsForTheDatabase(t, first)
				away.Store(false)
			},
			exchange: func(string) (core.AccountTokens, error) {
				expires := time.Now().Add(2 * time.Hour)
				return core.AccountTokens{Secret: p.token(t, "new", expires), Refresh: "rt-2", ExpiresAt: expires}, nil
			},
		})
		require.NoError(t, res.err)
		assert.Equal(t, "pong", res.text)
		assert.Len(t, res.requests, 1, "the new token is fetched before the request")
	})
}

// The provider rejects the refresh token, and the store that could show a newer one is away by
// then. The account is not marked; the next attempt, which can read the store, decides.
func TestUnauthorized_RejectedRefreshIsDecidedByTheNextAttempt(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	refused := refusedConnection(t)
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		var away atomic.Bool
		var exchanges atomic.Int32
		res := runOutageTurn(t, repo, outageTurn{
			provider: p,
			read: func(context.Context, int) error {
				if away.Load() {
					return refused
				}
				return nil
			},
			beforeRetry: func(first outageResult) {
				requireWaitsForTheDatabase(t, first)
				away.Store(false)
			},
			exchange: func(string) (core.AccountTokens, error) {
				away.Store(exchanges.Add(1) == 1)
				return core.AccountTokens{}, &llm.RefreshRejectedError{Message: p.id + " session expired"}
			},
		})
		requireRefused(t, res)
		assert.NotNil(t, res.stored.NeedsReauthAt, "the account needs a new sign-in")
		assert.Equal(t, int32(2), exchanges.Load())
	})
}

// A store that is away matters only once the provider refuses the token.
func TestStoreAway_AcceptedTokenIsServed(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	refused := refusedConnection(t)
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		res := runOutageTurn(t, repo, outageTurn{
			provider: p, expired: true, accepts: true, read: func(context.Context, int) error { return refused },
		})
		require.NoError(t, res.err)
		assert.Equal(t, "pong", res.text)
		assert.Len(t, res.requests, 1)
	})
}

// The store is back by the time the 401 arrives: reload, refresh and one retry, as without an outage.
func TestUnauthorized_StoreIsBack(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	refused := refusedConnection(t)
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		res := runOutageTurn(t, repo, outageTurn{
			provider: p, expired: true,
			read: func(_ context.Context, n int) error {
				if n == 1 { // the refresh before the request
					return refused
				}
				return nil
			},
			exchange: func(string) (core.AccountTokens, error) {
				expires := time.Now().Add(2 * time.Hour)
				return core.AccountTokens{Secret: p.token(t, "new", expires), Refresh: "rt-2", ExpiresAt: expires}, nil
			},
		})
		require.NoError(t, res.err)
		assert.Equal(t, "pong", res.text)
		require.Len(t, res.requests, 2)
		assert.NotEqual(t, res.requests[0], res.requests[1], "the retry carries the new token")
	})
}

// A store that answers and a provider that refuses the refresh token too: the sign-in is over.
func TestUnauthorized_ReadableStoreStaysTerminal(t *testing.T) {
	repo, cleanup := db.SetupTestDB(t)
	defer cleanup()
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		res := runOutageTurn(t, repo, outageTurn{provider: p, exchange: func(string) (core.AccountTokens, error) {
			return core.AccountTokens{}, &llm.RefreshRejectedError{Message: p.id + " session expired"}
		}})
		requireRefused(t, res)
		assert.NotNil(t, res.stored.NeedsReauthAt, "the account needs a new sign-in")
	})
}

// A stored token that does not open is no outage: waiting for the database would not help.
func TestUnauthorized_UnreadableSecretStaysTerminal(t *testing.T) {
	repo, raw, cleanup := db.SetupTestDBWithRawDB(t)
	defer cleanup()
	eachSignInProvider(t, func(t *testing.T, p signInProvider) {
		requireRefused(t, runOutageTurn(t, repo, outageTurn{provider: p, expired: true, afterBuild: func(accountID string) {
			damageSecret(t, raw, accountID)
		}}))
	})
}

func damageSecret(t *testing.T, raw *sql.DB, accountID string) {
	t.Helper()
	_, err := raw.ExecContext(context.Background(),
		`UPDATE provider_accounts SET secret_sealed = set_byte(secret_sealed, length(secret_sealed) - 1, get_byte(secret_sealed, length(secret_sealed) - 1) # 1) WHERE id = $1`, accountID)
	require.NoError(t, err)
}
