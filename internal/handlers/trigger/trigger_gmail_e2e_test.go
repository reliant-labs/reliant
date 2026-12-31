// Copyright (c) 2025 Reliant Labs
package trigger

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/daemonplacement"
	"github.com/reliant-labs/reliant/internal/locks"
	"github.com/reliant-labs/reliant/internal/rowreads"
	"github.com/reliant-labs/reliant/internal/workflow/catalogpin/catalogpintest"

	"github.com/reliant-labs/reliant/internal/projectaccess/projectaccesstest"
	"github.com/reliant-labs/reliant/internal/questions"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"

	"connectrpc.com/connect"
	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/crypto"
	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	typedconfig "github.com/reliant-labs/reliant/internal/config"
	"github.com/reliant-labs/reliant/internal/connections"
	"github.com/reliant-labs/reliant/internal/credentials/connectionvault"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/handlers/inbox"
	"github.com/reliant-labs/reliant/internal/integrations/catalog"
	"github.com/reliant-labs/reliant/internal/integrations/connauth"
	"github.com/reliant-labs/reliant/internal/integrations/gmail"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/integrations/webhook"
	"github.com/reliant-labs/reliant/internal/launch"
	"github.com/reliant-labs/reliant/internal/messagewrite"
	"github.com/reliant-labs/reliant/internal/netguard"
	"github.com/reliant-labs/reliant/internal/projectaccess"
	"github.com/reliant-labs/reliant/internal/runs"
	extstore "github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/temporal/temporaltest"
	"github.com/reliant-labs/reliant/internal/threads"
	"github.com/reliant-labs/reliant/internal/triggers"
	"github.com/reliant-labs/reliant/internal/vault"
	v2workflow "github.com/reliant-labs/reliant/internal/workflow"
	"github.com/reliant-labs/reliant/internal/worktreesweep"
)

// gmailE2E is the end-to-end rig, with nothing faked but Google and the
// agent: the real OAuth broker, token source and resolver; the real
// TriggerService over a registry carrying the shipped Gmail poller; and a
// worker running the real poll workflow, PollTrigger activity, event fire and
// launcher on its own task queue.
type gmailE2E struct {
	ctx       context.Context
	repo      *db.TestDB
	temporal  client.Client
	taskQueue string
	google    *fakeGoogle
	conns     *connections.Service
	store     connectionvault.Service
	svc       *Service
}

// gmailTenant is one user with a Gmail connection and a message.received
// trigger on it.
type gmailTenant struct {
	userID  string
	email   string
	conn    *core.Connection
	trigger *reliantv1.Trigger
}

func newGmailE2E(t *testing.T) *gmailE2E {
	t.Helper()
	repo := db.NewTestRepo(t)
	ctx := context.Background()
	temporalClient := startTriggerDevServer(t)
	taskQueue := "trigger-gmail-e2e-" + uuid.NewString()
	google := newFakeGoogle(t)

	// --- connections: the real broker, token source and resolver ----------
	key := make([]byte, 32)
	_, err := rand.Read(key)
	require.NoError(t, err)
	ring, err := crypto.ParseKeyring("v1:" + base64.StdEncoding.EncodeToString(key))
	require.NoError(t, err)
	sealer := vault.New(vault.Deps{DB: repo.ORM(), Keys: vault.NewEnvKeyWrapper(ring)})
	env := func(k string) string {
		return map[string]string{
			"RELIANT_OAUTH_GMAIL_CLIENT_ID":     "1234-gmail.apps.googleusercontent.com",
			"RELIANT_OAUTH_GMAIL_CLIENT_SECRET": "GOCSPX-fake-secret",
		}[k]
	}
	providers, err := connections.ProvidersFromCatalog(catalog.MustBuiltin().Manifests(), connections.OAuthClientsFromEnv(env))
	require.NoError(t, err)
	doer := google.client()
	store := db.TestConnections(t, repo)
	tokens := connections.NewTokenSource(store, sealer, providers, doer)
	broker := connections.NewBroker(store, sealer, providers, doer, "https://reliant.example")
	conns := connections.NewService(store, sealer, providers, tokens, broker, doer)
	source := connauth.New(connauth.Deps{Resolver: connections.NewResolver(connections.ResolverDeps{Owners: connections.NewOwners(repo.ORM()), Runs: extstore.NewWorkflowExtStore(repo.ORM()), Store: store, Tokens: tokens})})

	// --- triggers: the real service, a registry carrying the real poller --
	registry := webhook.NewRegistry()
	gm, err := catalog.MustBuiltin().Manifest("gmail", 1)
	require.NoError(t, err)
	poller, err := gmail.New(gmail.Deps{BaseURL: gm.GetConnection().GetBaseUrl(), Runner: google.runner()})
	require.NoError(t, err)
	require.NoError(t, registry.RegisterPoller(gmail.ID, poller))
	intake := triggers.NewIntake(triggers.NewStores(repo), temporalClient, taskQueue)
	syncer, fires := TemporalBackend(temporalClient, triggers.NewStores(repo), taskQueue, registry, triggers.NewStores(repo))
	svc := NewTestTrigger(t, WithTriggerDeps(Deps{DefaultDecisions: &StubDefaultDecisions{},
		Repo: catalogpintest.Repo(t, repo), Firings: extstore.NewTriggerEventExtStore(repo.ORM()), WebhookSecrets: extstore.NewTriggerExtStore(repo.ORM()), TriggerWrites: extstore.NewTriggerWritesExtStore(repo.ORM()), Triggers: extstore.NewTriggerExtStore(repo.ORM()), FiringReads: extstore.NewTriggerEventExtStore(repo.ORM()), Registrations: extstore.NewTriggerRegistrationExtStore(repo.ORM()), Projects: projectaccesstest.For(repo), Syncer: syncer, Fires: fires,
		Integrations: &configv1.IntegrationsConfig{PublicUrl: "https://reliant.example"}, Catalog: registry, Intake: intake,
	}))

	// --- the worker: poll workflow + activity, event fire, launcher -------
	launcher := launch.New(launch.Deps{Store: catalogpintest.Repo(t, repo), Locks: locks.NewFromORM(repo.ORM()), Messages: messagewrite.Over(repo), Installs: daemonplacement.NewRecords(repo.ORM()), Chats: extstore.NewChatsWithActivityExtStore(repo.ORM()), Workflows: extstore.NewWorkflowExtStore(repo.ORM()), Worktrees: extstore.NewWorktreeExtStore(repo.ORM()), ProjectRows: extstore.NewProjectExtStore(repo.ORM()), TriggerEvents: extstore.NewTriggerEventExtStore(repo.ORM()), Projects: projectaccess.NewFromORM(repo.ORM()), Selections: extstore.NewChatSelectionExtStore(repo.ORM()), Threads: threads.New(threads.Deps{Repo: rowreads.WithRepo(repo)}), Temporal: temporalClient, Runs: runs.New(runs.Deps{Repo: rowreads.WithRepo(repo), Locks: locks.NewFromORM(repo.ORM()), Resolver: questions.NewFromRepo(repo), Chats: extstore.NewChatsWithActivityExtStore(repo.ORM()), Workflows: extstore.NewWorkflowExtStore(repo.ORM()), Questions: extstore.NewQuestionExtStore(repo.ORM()), Temporal: temporalClient, Pause: v2workflow.NewPauseService(v2workflow.PauseServiceDeps{Temporal: temporalClient, Store: rowreads.WithRepo(repo), Workflows: extstore.NewWorkflowExtStore(repo.ORM())})}), TaskQueue: launch.TaskQueue(taskQueue)})
	w := worker.New(temporalClient, taskQueue, temporaltest.WorkerOptions(worker.Options{}))
	w.RegisterWorkflowWithOptions(triggers.TriggerPollWorkflow, workflow.RegisterOptions{Name: triggers.PollWorkflowName})
	w.RegisterActivityWithOptions(
		triggers.NewTriggerPoller(gmailPollRepo{Stores: triggers.NewStores(repo), conns: store}, registry, intake, source).Poll,
		activity.RegisterOptions{Name: triggers.PollActivityName})
	w.RegisterWorkflowWithOptions(triggers.TriggerEventFireWorkflow, workflow.RegisterOptions{Name: triggers.EventFireWorkflowName})
	w.RegisterActivityWithOptions(triggers.NewEventFirer(triggers.NewStores(repo), launcher).Fire, activity.RegisterOptions{Name: triggers.EventFireActivityName})
	w.RegisterWorkflowWithOptions(func(workflow.Context, any) error { return nil }, workflow.RegisterOptions{Name: v2workflow.WorkflowDynamic})
	require.NoError(t, w.Start())
	t.Cleanup(w.Stop)
	return &gmailE2E{ctx: ctx, repo: repo, temporal: temporalClient, taskQueue: taskQueue, google: google, conns: conns, store: store, svc: svc}
}

// as is ctx acting as userID.
func (e *gmailE2E) as(userID string) context.Context {
	return context.WithValue(e.ctx, auth.UserIDContextKey, userID)
}

// connectGmail connects email's mailbox for userID through the real OAuth
// flow against the fake Google.
func (e *gmailE2E) connectGmail(t *testing.T, userID, email string) *core.Connection {
	t.Helper()
	e.google.mu.Lock()
	e.google.nextEmail = email
	e.google.mu.Unlock()
	authURL, err := e.conns.StartOAuth(e.ctx, connections.StartParams{UserID: userID, IntegrationID: "gmail", ClientOrigin: "https://reliant.example"})
	require.NoError(t, err)
	u, err := url.Parse(authURL)
	require.NoError(t, err)
	q := u.Query()
	assert.Equal(t, "accounts.google.com", u.Host)
	assert.Equal(t, "/o/oauth2/v2/auth", u.Path)
	assert.Equal(t, "offline", q.Get("access_type"), "without it Google issues no refresh token")
	assert.Equal(t, "consent", q.Get("prompt"), "without it a reconnect gets no refresh token")
	assert.Equal(t, "S256", q.Get("code_challenge_method"))
	assert.Equal(t, "code", q.Get("response_type"))
	assert.Equal(t, "https://reliant.example/integrations/oauth/gmail/callback", q.Get("redirect_uri"))
	assert.ElementsMatch(t, []string{
		"https://www.googleapis.com/auth/gmail.send", "https://www.googleapis.com/auth/gmail.compose", "https://www.googleapis.com/auth/gmail.readonly",
		"https://www.googleapis.com/auth/gmail.modify",
	}, strings.Fields(q.Get("scope")), "space-joined Google scopes")
	done, err := e.conns.CompleteOAuth(e.ctx, userID, q.Get("state"), "4/code-"+email)
	require.NoError(t, err)
	assert.Equal(t, email, *done.Connection.ExternalAccountID, "the profile probe's emailAddress is the identity")
	assert.Equal(t, email, *done.Connection.AccountLabel)
	form := e.google.lastTokenForm()
	assert.Equal(t, "authorization_code", form.Get("grant_type"))
	assert.NotEmpty(t, form.Get("code_verifier"), "PKCE")
	return done.Connection
}

// triggerDefinition is the tenants' trigger: invoices only, by CEL over the
// polled payload.
func triggerDefinition(t *testing.T, projectID, daemonID string, enabled bool, connectionID *string) *reliantv1.TriggerDefinition {
	return &reliantv1.TriggerDefinition{
		Name: "triage invoices", ProjectId: projectID, DaemonId: daemonID, Workflow: "builtin://agent",
		Message: "File the invoice.", Params: mockModelTriggerParams(t), Enabled: &enabled, ConnectionId: connectionID,
		// CEL over the polled payload: only invoices launch.
		Filter: "trigger.payload.data.subject.contains('Invoice')",
		Source: &reliantv1.TriggerDefinition_Integration{Integration: &reliantv1.IntegrationSource{
			Integration: "gmail", Events: []string{"message.received"},
		}},
	}
}

// tenantCreatedAt is every tenant project's timestamp: nothing here depends
// on the wall clock.
var tenantCreatedAt = time.Date(2026, time.December, 1, 9, 0, 0, 0, time.UTC)

// newTenant makes a user with a project, a machine, a Gmail connection to
// email and a trigger on it, created enabled or paused.
func (e *gmailE2E) newTenant(t *testing.T, email string, enabled bool) gmailTenant {
	t.Helper()
	return e.newTenantWith(t, email, enabled, nil)
}

// newTenantWith is newTenant, calling beforeCreate (when set) once the
// mailbox is connected and before the trigger is created.
func (e *gmailE2E) newTenantWith(t *testing.T, email string, enabled bool, beforeCreate func()) gmailTenant {
	t.Helper()
	userID := uuid.NewString()
	projectID := uuid.NewString()
	now := tenantCreatedAt
	require.NoError(t, rowreads.Of(e.repo).CreateProject(e.ctx, &db.Project{
		ID: projectID, UserID: userID, Name: "Gmail E2E " + email, Path: t.TempDir(),
		IsGitRepo: true, CreatedAt: now, UpdatedAt: now, LastActive: now,
	}))
	createMainWorktree(t, e.repo, projectID, now)
	daemonID := uuid.NewString()
	require.NoError(t, rowreads.Of(e.repo).UpsertDaemon(e.ctx, &db.Daemon{ID: daemonID, UserID: userID}))
	conn := e.connectGmail(t, userID, email)
	if beforeCreate != nil {
		beforeCreate()
	}
	created, err := e.svc.CreateTrigger(e.as(userID),
		connect.NewRequest(&reliantv1.CreateTriggerRequest{Trigger: triggerDefinition(t, projectID, daemonID, enabled, nil)}))
	require.NoError(t, err)
	require.Equal(t, conn.ID, created.Msg.GetTrigger().GetConnectionId())
	cleanupGmailSchedule(t, e.temporal, created.Msg.GetTrigger().GetId())
	return gmailTenant{userID: userID, email: email, conn: conn, trigger: created.Msg.GetTrigger()}
}

// poll runs the trigger's poll workflow now, as its schedule would.
func (e *gmailE2E) poll(t *testing.T, tn gmailTenant) *triggers.PollOutput {
	t.Helper()
	run, err := e.temporal.ExecuteWorkflow(e.ctx, client.StartWorkflowOptions{
		ID: "gmail-e2e-poll-" + uuid.NewString(), TaskQueue: e.taskQueue,
	}, triggers.PollWorkflowName, triggers.PollInput{TriggerID: tn.trigger.GetId()})
	require.NoError(t, err)
	var out triggers.PollOutput
	require.NoError(t, run.Get(e.ctx, &out))
	return &out
}

// registration is the trigger's stored poll state, nil before its first poll.
func (e *gmailE2E) registration(t *testing.T, triggerID string) *core.TriggerRegistration {
	t.Helper()
	reg, err := extstore.NewTriggerRegistrationExtStore(e.repo.ORM()).GetTriggerRegistration(e.ctx, triggerID)
	if errors.Is(err, core.ErrTriggerRegistrationNotFound) {
		return nil
	}
	require.NoError(t, err)
	return reg
}

// awaitBaseline waits for the trigger's schedule to take, on its own, a
// baseline of the mailbox behind connectionID: no manual poll runs it.
func (e *gmailE2E) awaitBaseline(t *testing.T, tn gmailTenant, connectionID string) {
	t.Helper()
	testkit.Eventually(t, "the schedule's immediate baseline poll of "+connectionID, func() bool {
		reg := e.registration(t, tn.trigger.GetId())
		return reg != nil && reg.Cursor != "" && reg.RegistrationID == connectionID
	})
}

// Gmail end to end, with nothing faked but Google and the agent.
//
// Two users connect Gmail through the real OAuth broker against a fake Google
// that serves accounts.google.com, oauth2.googleapis.com and
// gmail.googleapis.com UNDER THOSE NAMES (a certificate for them, a dialer
// that reaches the fake): the shipped manifest is used as is, so the
// credential's own host pin is exercised against the real hostnames. Each user
// creates a gmail/message.received trigger through the real TriggerService
// (which converges a real poll schedule). The real poll workflow then runs the
// real PollTrigger activity: the trigger's credential is resolved from the
// trigger row by the real resolver, the shipped Gmail poller reads history,
// and the real intake records each new message, whose fire launches a run.
//
// Proven: the authorize URL carries access_type=offline and prompt=consent;
// the code exchange and the profile probe make emailAddress the connection's
// identity; the baseline fires nothing; each user's new mail launches a run
// for that user only, carrying trigger.payload.data.subject to CEL (the
// filter reads it); a dead refresh grant lands as needs_reauth and FAILING
// health, with no retry.
func TestGmailPollsIntoLaunchedRunsEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("boots a Temporal dev server and a worker; skipped under -short")
	}
	e := newGmailE2E(t)
	ctx, repo, google, store, svc, temporalClient := e.ctx, e.repo, e.google, e.store, e.svc, e.temporal
	type tenant = gmailTenant
	// Mail that was already there never fires.
	google.deliver("ann@example.com", "a00001", "Old Invoice 0001", "vendor@acme.example")
	ann := e.newTenant(t, "ann@example.com", true)
	bob := e.newTenant(t, "bob@example.org", true)
	// Enabling took each mailbox's baseline at once, before the pause below.
	e.awaitBaseline(t, ann, ann.conn.ID)
	e.awaitBaseline(t, bob, bob.conn.ID)

	// Creating a polled trigger converged a real poll schedule.
	desc, err := temporalClient.ScheduleClient().GetHandle(ctx, triggers.ScheduleID(ann.trigger.GetId())).Describe(ctx)
	require.NoError(t, err)
	assert.Equal(t, triggers.PollWorkflowName, desc.Schedule.Action.(*client.ScheduleWorkflowAction).Workflow)
	// Pause both real schedules now that they are proven to exist: a scheduled
	// poll firing on a minute boundary mid-test would hit the fake Google too
	// and skew its refresh count. Only the manual polls below run.
	for _, tn := range []tenant{ann, bob} {
		require.NoError(t, temporalClient.ScheduleClient().GetHandle(ctx, triggers.ScheduleID(tn.trigger.GetId())).
			Pause(ctx, client.SchedulePauseOptions{Note: "gmail e2e: manual polls only"}))
	}

	// The schedule's interval is minutes; run its workflow now, as it would.
	poll := func(tn tenant) *triggers.PollOutput {
		t.Helper()
		return e.poll(t, tn)
	}

	// The schedule took the baselines (above), so this poll is not one, and
	// it finds nothing: the mail already there never fires.
	base := poll(ann)
	assert.False(t, base.Baseline)
	assert.Zero(t, base.Items)

	// New mail: an invoice and a newsletter for ann, an invoice for bob.
	google.deliver("ann@example.com", "a00002", "Invoice 1234 from Acme", "Billing <billing@acme.example>")
	google.deliver("ann@example.com", "a00003", "Weekly newsletter", "news@example.net")
	google.deliver("bob@example.org", "b00001", "Invoice 9 for Bob", "billing@other.example")

	out := poll(ann)
	assert.Equal(t, 2, out.Items)
	assert.Equal(t, 2, out.Accepted)
	launched := waitForLaunched(t, repo, ann.userID, ann.trigger.GetId())
	assert.Equal(t, ann.trigger.GetId()+":a00002", launched.DedupeKey, "the message id is the dedupe key")
	assert.Equal(t, "gmail", launched.Payload["integration"])
	assert.Equal(t, "message.received", launched.Payload["event"])
	assert.Equal(t, "ann@example.com", launched.Payload["account"])
	data, _ := launched.Payload["data"].(map[string]any)
	assert.Equal(t, "Invoice 1234 from Acme", data["subject"], "trigger.payload.data.subject reached the run")
	assert.Equal(t, "Billing <billing@acme.example>", data["from"])
	assert.NotContains(t, data, "text", "no body in the payload")
	chat, err := extstore.GetChat(ctx, repo.ORM(), *launched.ChatID)
	require.NoError(t, err)
	assert.Equal(t, ann.userID, chat.UserID)
	// The newsletter was recorded and skipped by the CEL filter.
	assertFirings(t, repo, ann.userID, ann.trigger.GetId(), map[core.TriggerEventOutcome]int{
		core.TriggerEventLaunched: 1, core.TriggerEventSkipped: 1,
	})
	// Polling again re-reads nothing new and launches nothing twice.
	again := poll(ann)
	assert.Zero(t, again.Items)

	// Bob's poll reads Bob's mailbox with Bob's token, and only Bob's.
	poll(bob)
	launchedBob := waitForLaunched(t, repo, bob.userID, bob.trigger.GetId())
	assert.Equal(t, bob.trigger.GetId()+":b00001", launchedBob.DedupeKey)
	assert.Equal(t, "bob@example.org", launchedBob.Payload["account"])

	// Google revokes ann's access token before it expires (the grant still
	// works): the poll's 401 refreshes the token once and carries on.
	google.expireAccessTokens()
	google.deliver("ann@example.com", "a00004", "Invoice 77 after a revoke", "billing@acme.example")
	refreshes := google.refreshCount()
	recovered := poll(ann)
	assert.False(t, recovered.Skipped, recovered.Reason)
	assert.Equal(t, 1, recovered.Accepted)
	assert.Equal(t, refreshes+1, google.refreshCount(), "one rejection, one refresh")

	// Testing-mode Google: seven days later the refresh token is dead too.
	// Google refuses the access token, the refresh it prompts is answered
	// invalid_grant, and the connection needs reconnecting.
	google.refreshDead = true
	google.expireAccessTokens()
	dead := poll(ann)
	assert.True(t, dead.Skipped)
	connRow, err := store.GetConnection(ctx, ann.userID, ann.conn.ID)
	require.NoError(t, err)
	assert.Equal(t, core.ConnectionStatusNeedsReauth, connRow.Status)
	list, err := svc.ListTriggers(context.WithValue(ctx, auth.UserIDContextKey, ann.userID), connect.NewRequest(&reliantv1.ListTriggersRequest{}))
	require.NoError(t, err)
	require.Len(t, list.Msg.GetTriggers(), 1)
	health := list.Msg.GetTriggers()[0].GetHealth()
	assert.Equal(t, reliantv1.TriggerHealthStatus_TRIGGER_HEALTH_STATUS_FAILING, health.GetStatus(), "a dead source is FAILING, not HEALTHY")
	assert.Contains(t, health.GetLastFailureDetail(), "reconnect")
	refreshes = google.refreshCount()
	poll(ann)
	assert.Equal(t, refreshes, google.refreshCount(), "a dead grant is not retried")

	// The Inbox says so too, as one item that stays the same item across
	// polls (so a dismissal holds).
	inboxService, err := inbox.New(inbox.Deps{
		Logger: slog.Default(), Config: &typedconfig.Config{}, Repo: catalogpintest.Repo(t, repo),
		Chats:         extstore.NewChatsWithActivityExtStore(repo.ORM()),
		ProjectRows:   extstore.NewProjectExtStore(repo.ORM()),
		Machines:      extstore.NewDaemonExtStore(repo.ORM()),
		OrgKeys:       db.TestOrgAccounts(t, repo),
		Items:         extstore.NewInboxDismissalExtStore(repo.ORM()),
		Firings:       extstore.NewTriggerEventExtStore(repo.ORM()),
		Notices:       extstore.NewTriggerExtStore(repo.ORM()),
		Registrations: extstore.NewTriggerRegistrationExtStore(repo.ORM()),
		Storage:       worktreesweep.NewStores(rowreads.WithRepo(repo), extstore.NewWorktreeExtStore(repo.ORM())),
		Recoveries:    extstore.NewWorktreeRecoveryExtStore(repo.ORM()),
		Marks:         extstore.NewWorktreeExtStore(repo.ORM()),
	})
	require.NoError(t, err)
	failing := func(userID string) []*reliantv1.InboxItem {
		resp, err := inboxService.ListInbox(context.WithValue(ctx, auth.UserIDContextKey, userID), connect.NewRequest(&reliantv1.ListInboxRequest{}))
		require.NoError(t, err)
		var items []*reliantv1.InboxItem
		for _, it := range resp.Msg.GetItems() {
			if it.GetKind() == reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_FAILING {
				items = append(items, it)
			}
		}
		return items
	}
	items := failing(ann.userID)
	require.Len(t, items, 1)
	assert.Equal(t, ann.trigger.GetId(), items[0].GetTriggerId())
	assert.Contains(t, items[0].GetAutomationFailing().GetHealth().GetLastFailureDetail(), "reconnect")
	poll(ann)
	again2 := failing(ann.userID)
	require.Len(t, again2, 1)
	assert.Equal(t, items[0].GetItemId(), again2[0].GetItemId(), "the same episode, however often it is polled")
}

// A trigger paused while its first poll (the baseline) is still running
// must still start from the present when resumed. That baseline saves its
// cursor after the pause, so the pause asks for a poll queued behind it,
// which forgets the cursor; the resume then takes a fresh baseline and mail
// from the pause never fires.
func TestGmailTriggerPausedDuringItsBaselineStartsFromThePresentEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("boots a Temporal dev server and a worker; skipped under -short")
	}
	e := newGmailE2E(t)
	var hold *profileHold
	erin := e.newTenantWith(t, "erin@example.org", true, func() { hold = e.google.holdNextProfile(t, "erin@example.org") })
	testkit.Receive(t, "the baseline poll reads the mailbox's position", hold.arrived)
	setEnabled := func(enabled bool) {
		t.Helper()
		_, err := e.svc.SetTriggerEnabled(e.as(erin.userID), connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: erin.trigger.GetId(), Enabled: enabled}))
		require.NoError(t, err)
	}

	setEnabled(false)
	hold.release()
	testkit.Eventually(t, "the poll queued behind the baseline forgets the cursor the baseline saved", func() bool {
		reg := e.registration(t, erin.trigger.GetId())
		return reg != nil && reg.RegistrationID == erin.conn.ID && reg.Cursor == ""
	})
	e.google.deliver("erin@example.org", "f00001", "Invoice while paused", "billing@acme.example")
	setEnabled(true)
	e.awaitBaseline(t, erin, erin.conn.ID)
	e.google.deliver("erin@example.org", "f00002", "Invoice after the resume", "billing@acme.example")
	e.poll(t, erin)
	assert.Equal(t, []string{erin.trigger.GetId() + ":f00002"}, e.recorded(t, erin), "the mail of the pause never fires")
}

// recorded is the messages the trigger recorded an event for, as sorted
// dedupe keys. A poll records before it returns, and a message seen by two
// polls is one event.
func (e *gmailE2E) recorded(t *testing.T, tn gmailTenant) []string {
	t.Helper()
	events, _, err := extstore.ListTriggerEventsPage(e.ctx, e.repo.ORM(), core.TriggerEventFilters{UserID: tn.userID, TriggerID: tn.trigger.GetId(), Limit: 50})
	require.NoError(t, err)
	keys := make([]string, 0, len(events))
	for _, ev := range events {
		keys = append(keys, ev.Event.DedupeKey)
	}
	sort.Strings(keys)
	return keys
}

// A polled trigger's first poll is its baseline. These are the moments it is
// taken, each at once by the trigger's own schedule (no manual poll), so mail
// arriving right after fires: creating an enabled trigger, enabling a paused
// one, and moving one to another mailbox, where the old mailbox's position
// means nothing. Reconnecting the same mailbox keeps the connection, and so
// the trigger's place.
func TestGmailTriggerBaselineEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("boots a Temporal dev server and a worker; skipped under -short")
	}
	e := newGmailE2E(t)
	key := func(tn gmailTenant, message string) string { return tn.trigger.GetId() + ":" + message }

	e.google.deliver("bob@example.org", "b00000", "Old Invoice", "vendor@acme.example")
	bob := e.newTenant(t, "bob@example.org", true)
	t.Run("creating an enabled trigger takes its baseline at once", func(t *testing.T) {
		e.awaitBaseline(t, bob, bob.conn.ID)
	})
	t.Run("mail right after enabling fires", func(t *testing.T) {
		e.google.deliver("bob@example.org", "b00001", "Invoice sent to test the trigger", "bob@example.org")
		e.poll(t, bob)
		assert.Equal(t, []string{key(bob, "b00001")}, e.recorded(t, bob), "the old invoice never fires; the new one does")
	})

	carol := e.newTenant(t, "carol@example.org", false)
	t.Run("enabling a paused trigger takes its baseline at once", func(t *testing.T) {
		assert.Nil(t, e.registration(t, carol.trigger.GetId()), "a trigger created paused is not polled")
		e.google.deliver("carol@example.org", "c00000", "Invoice before enabling", "vendor@acme.example")
		_, err := e.svc.SetTriggerEnabled(e.as(carol.userID), connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: carol.trigger.GetId(), Enabled: true}))
		require.NoError(t, err)
		e.awaitBaseline(t, carol, carol.conn.ID)
		e.google.deliver("carol@example.org", "c00001", "Invoice right after enabling", "billing@acme.example")
		e.poll(t, carol)
		assert.Equal(t, []string{key(carol, "c00001")}, e.recorded(t, carol))
	})

	var other *core.Connection
	t.Run("moving to another mailbox starts from its present, at once", func(t *testing.T) {
		for i := range 5 {
			e.google.deliver("bob.other@example.com", "d0000"+strconv.Itoa(i), "Old Invoice "+strconv.Itoa(i), "vendor@acme.example")
		}
		other = e.connectGmail(t, bob.userID, "bob.other@example.com")
		require.NotEqual(t, bob.conn.ID, other.ID)
		updated, err := e.svc.UpdateTrigger(e.as(bob.userID), connect.NewRequest(&reliantv1.UpdateTriggerRequest{
			Id: bob.trigger.GetId(), Trigger: triggerDefinition(t, bob.trigger.GetProjectId(), bob.trigger.GetDaemonId(), true, &other.ID),
		}))
		require.NoError(t, err)
		require.Equal(t, other.ID, updated.Msg.GetTrigger().GetConnectionId())
		e.awaitBaseline(t, bob, other.ID)
		e.google.deliver("bob.other@example.com", "d00009", "Invoice to the new mailbox", "billing@acme.example")
		e.poll(t, bob)
		assert.Equal(t, []string{key(bob, "b00001"), key(bob, "d00009")}, e.recorded(t, bob),
			"the mail already in the other mailbox never fires; what arrives after does")
	})

	t.Run("reconnecting the same mailbox keeps its place", func(t *testing.T) {
		require.NotNil(t, other)
		e.google.deliver("bob.other@example.com", "d00010", "Invoice before the reconnect", "billing@acme.example")
		again := e.connectGmail(t, bob.userID, "bob.other@example.com")
		require.Equal(t, other.ID, again.ID, "reconnecting a mailbox keeps its connection")
		e.poll(t, bob)
		assert.Contains(t, e.recorded(t, bob), key(bob, "d00010"), "nothing is lost to a reconnect")
		assert.Equal(t, other.ID, e.registration(t, bob.trigger.GetId()).RegistrationID)
	})
}

// A resumed Gmail trigger starts from the mailbox's present: mail that
// arrived while it was paused is never processed (the owner's decision).
// Pausing runs one poll although the schedule is paused, which forgets the
// cursor; resuming takes a fresh baseline at once.
func TestGmailTriggerResumedAfterAPauseStartsFromThePresentEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("boots a Temporal dev server and a worker; skipped under -short")
	}
	e := newGmailE2E(t)
	dave := e.newTenant(t, "dave@example.org", true)
	e.awaitBaseline(t, dave, dave.conn.ID)
	setEnabled := func(enabled bool) {
		t.Helper()
		_, err := e.svc.SetTriggerEnabled(e.as(dave.userID), connect.NewRequest(&reliantv1.SetTriggerEnabledRequest{Id: dave.trigger.GetId(), Enabled: enabled}))
		require.NoError(t, err)
	}

	setEnabled(false)
	testkit.Eventually(t, "the paused trigger's poll forgets its cursor", func() bool {
		reg := e.registration(t, dave.trigger.GetId())
		return reg != nil && reg.Cursor == ""
	})
	e.google.deliver("dave@example.org", "e00001", "Invoice while paused", "billing@acme.example")
	setEnabled(true)
	e.awaitBaseline(t, dave, dave.conn.ID)
	e.google.deliver("dave@example.org", "e00002", "Invoice after the resume", "billing@acme.example")
	e.poll(t, dave)
	assert.Equal(t, []string{dave.trigger.GetId() + ":e00002"}, e.recorded(t, dave), "the mail of the pause never fires")
}

// gmailPollRepo adds the owner-scoped connection read, as the worker does.
type gmailPollRepo struct {
	triggers.Stores
	conns connectionvault.Service
}

func (r gmailPollRepo) GetConnection(ctx context.Context, userID, id string) (*core.Connection, error) {
	return r.conns.GetConnection(ctx, userID, id)
}

func cleanupGmailSchedule(t *testing.T, c client.Client, triggerID string) {
	t.Cleanup(func() {
		_ = c.ScheduleClient().GetHandle(context.Background(), triggers.ScheduleID(triggerID)).Delete(context.Background())
	})
}

// fakeGoogle serves accounts.google.com, oauth2.googleapis.com and
// gmail.googleapis.com from one TLS server whose certificate names them, so
// calls go to the real hostnames.
type fakeGoogle struct {
	t    *testing.T
	srv  *httptest.Server
	pool *x509.CertPool

	mu          sync.Mutex
	nextEmail   string
	tokens      map[string]string // access token -> mailbox
	refreshes   map[string]string // refresh token -> mailbox
	tokenForm   url.Values
	refreshDead bool
	nRefresh    int
	history     map[string]uint64
	records     map[string][]gmailRecord
	messages    map[string]map[string]any // id -> message
	reads       map[string]int
	// holds stop the next profile read of a mailbox (a poll's baseline).
	holds map[string]*profileHold
}

// profileHold is a profile read held until released: arrived is closed when
// the read reaches the fake, which answers it once release is called.
type profileHold struct {
	arrived  chan struct{}
	released chan struct{}
	once     sync.Once
}

func (h *profileHold) release() { h.once.Do(func() { close(h.released) }) }

// holdNextProfile holds the next profile read of email's mailbox, until the
// hold is released (at the latest when the test ends).
func (g *fakeGoogle) holdNextProfile(t *testing.T, email string) *profileHold {
	h := &profileHold{arrived: make(chan struct{}), released: make(chan struct{})}
	t.Cleanup(h.release)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.holds == nil {
		g.holds = map[string]*profileHold{}
	}
	g.holds[email] = h
	return h
}

// takeHold is the hold on r, when r is a held profile read; it is taken
// once.
func (g *fakeGoogle) takeHold(r *http.Request) *profileHold {
	if r.Host != "gmail.googleapis.com" || r.URL.Path != "/gmail/v1/users/me/profile" {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	email := g.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	h := g.holds[email]
	delete(g.holds, email)
	return h
}

type gmailRecord struct {
	id  uint64
	msg map[string]any
}

var googleHosts = []string{"accounts.google.com", "oauth2.googleapis.com", "gmail.googleapis.com"}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	g := &fakeGoogle{t: t, tokens: map[string]string{}, refreshes: map[string]string{}, history: map[string]uint64{},
		records: map[string][]gmailRecord{}, messages: map[string]map[string]any{}, reads: map[string]int{}}
	cert, pool := selfSigned(t, googleHosts)
	g.pool = pool
	g.srv = httptest.NewUnstartedServer(http.HandlerFunc(g.serve))
	g.srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	g.srv.StartTLS()
	t.Cleanup(g.srv.Close)
	return g
}

// dial reaches the fake for any of Google's hosts on 443.
func (g *fakeGoogle) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	for _, h := range googleHosts {
		if host == h && port == "443" {
			return (&net.Dialer{}).DialContext(ctx, network, g.srv.Listener.Addr().String())
		}
	}
	return nil, &net.OpError{Op: "dial", Net: network, Err: errNotGoogle}
}

var errNotGoogle = &net.AddrError{Err: "not a Google host in this test", Addr: ""}

// client is the connections layer's HTTP client: no redirects, Google's hosts.
func (g *fakeGoogle) client() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{DialContext: g.dial, TLSClientConfig: &tls.Config{RootCAs: g.pool, MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// runner is the guarded integration runner, dialing the fake through the
// SSRF guard (which sees a loopback address, allowed for the test).
func (g *fakeGoogle) runner() *httpaction.Runner {
	guard := netguard.New()
	guard.AllowLoopback = true
	guard.Resolve = func(_ context.Context, host string) ([]net.IP, error) {
		for _, h := range googleHosts {
			if host == h {
				return []net.IP{net.ParseIP("127.0.0.1")}, nil
			}
		}
		return nil, errNotGoogle
	}
	r := httpaction.NewRunner(guard).WithRootCAs(g.pool)
	tr := r.Client().Transport.(*http.Transport)
	guarded := tr.DialContext
	_, fakePort, _ := net.SplitHostPort(g.srv.Listener.Addr().String())
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err == nil && port == "443" {
			addr = net.JoinHostPort(host, fakePort)
		}
		return guarded(ctx, network, addr)
	}
	return r
}

func (g *fakeGoogle) serve(w http.ResponseWriter, r *http.Request) {
	if h := g.takeHold(r); h != nil {
		close(h.arrived)
		<-h.released
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	w.Header().Set("Content-Type", "application/json; charset=UTF-8")
	switch {
	case r.Host == "oauth2.googleapis.com" && r.URL.Path == "/token":
		_ = r.ParseForm()
		g.tokenForm = r.PostForm
		switch r.PostForm.Get("grant_type") {
		case "authorization_code":
			email := g.nextEmail
			access, refresh := "ya29."+uuid.NewString(), "1//"+uuid.NewString()
			g.tokens[access], g.refreshes[refresh] = email, email
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "refresh_token": refresh, "expires_in": 3599,
				"token_type": "Bearer", "scope": "https://www.googleapis.com/auth/gmail.send https://www.googleapis.com/auth/gmail.compose https://www.googleapis.com/auth/gmail.readonly"})
		case "refresh_token":
			g.nRefresh++
			email, ok := g.refreshes[r.PostForm.Get("refresh_token")]
			if !ok || g.refreshDead {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Token has been expired or revoked."}`))
				return
			}
			access := "ya29." + uuid.NewString()
			g.tokens[access] = email
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": access, "expires_in": 3599, "token_type": "Bearer"})
		}
	case r.Host == "gmail.googleapis.com" && strings.HasPrefix(r.URL.Path, "/gmail/v1/users/me/"):
		email, ok := g.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"Request had invalid authentication credentials.","status":"UNAUTHENTICATED"}}`))
			return
		}
		g.gmail(w, r, email, strings.TrimPrefix(r.URL.Path, "/gmail/v1/users/me"))
	default:
		http.Error(w, "unexpected "+r.Host+r.URL.Path, http.StatusNotFound)
	}
}

func (g *fakeGoogle) gmail(w http.ResponseWriter, r *http.Request, email, path string) {
	pos := strconv.FormatUint(g.history[email]+100, 10)
	switch {
	case path == "/profile":
		_ = json.NewEncoder(w).Encode(map[string]any{"emailAddress": email, "historyId": pos})
	case path == "/history":
		start, _ := strconv.ParseUint(r.URL.Query().Get("startHistoryId"), 10, 64)
		var hist []any
		for _, rec := range g.records[email] {
			if rec.id > start {
				hist = append(hist, map[string]any{"id": strconv.FormatUint(rec.id, 10), "messagesAdded": []any{map[string]any{"message": rec.msg}}})
			}
		}
		resp := map[string]any{"historyId": pos}
		if len(hist) > 0 {
			resp["history"] = hist
		}
		_ = json.NewEncoder(w).Encode(resp)
	case strings.HasPrefix(path, "/messages/"):
		m, ok := g.messages[strings.TrimPrefix(path, "/messages/")]
		if !ok || m["_mailbox"] != email {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND"}}`))
			return
		}
		g.reads[email]++
		out := map[string]any{}
		for k, v := range m {
			if k != "_mailbox" {
				out[k] = v
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	default:
		http.Error(w, "no route", http.StatusNotFound)
	}
}

// deliver puts a new INBOX message in a mailbox and logs its history record.
func (g *fakeGoogle) deliver(email, id, subject, from string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.history[email] += 101
	labels := []string{"INBOX", "UNREAD"}
	g.messages[id] = map[string]any{
		"_mailbox": email, "id": id, "threadId": "t" + id, "labelIds": labels, "snippet": "preview of " + subject,
		"internalDate": strconv.FormatInt(time.Now().UnixMilli(), 10),
		"payload": map[string]any{"mimeType": "text/plain", "headers": []any{
			map[string]any{"name": "From", "value": from}, map[string]any{"name": "To", "value": email},
			map[string]any{"name": "Subject", "value": subject}, map[string]any{"name": "Message-ID", "value": "<" + id + "@mail>"},
		}},
	}
	g.records[email] = append(g.records[email], gmailRecord{id: g.history[email] + 99, msg: map[string]any{"id": id, "threadId": "t" + id, "labelIds": labels}})
}

func (g *fakeGoogle) lastTokenForm() url.Values {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.tokenForm
}

// expireAccessTokens revokes every access token Google has issued, so the
// next use must refresh.
func (g *fakeGoogle) expireAccessTokens() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tokens = map[string]string{}
}

func (g *fakeGoogle) refreshCount() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.nRefresh
}

// selfSigned makes a certificate for hosts and a pool that trusts it.
func selfSigned(t *testing.T, hosts []string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: hosts[0]},
		DNSNames: hosts, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: k, Leaf: leaf}, pool
}
