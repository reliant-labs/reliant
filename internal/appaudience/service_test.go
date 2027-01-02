// Copyright (c) 2026 Reliant Labs
package appaudience_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/appaudience"
	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

const (
	org   = "org-a"
	owner = "u-owner"
)

// copyOfApp is what the control plane holds for one app.
type copyOfApp struct {
	project, owner string
	audience       controlplane.AppAudience
	readers        []string
	version        int64
}

// fakeCP is control-plane's AppAccessInternalService for apps that follow their
// project, with its rule (internal/appaccess SetAudience): an older version
// changes nothing, and another project that no person chose leaves the app with
// its previous one, private.
type fakeCP struct {
	mu     sync.Mutex
	apps   map[string]*copyOfApp
	sent   []controlplane.AppAudienceStatement
	fail   error
	onSend func()
}

func newFakeCP(appIDs ...string) *fakeCP {
	f := &fakeCP{apps: map[string]*copyOfApp{}}
	for _, id := range appIDs {
		f.apps[id] = &copyOfApp{}
	}
	return f
}

func (f *fakeCP) SetAppAudience(_ context.Context, s controlplane.AppAudienceStatement) (controlplane.AppAudienceOutcome, error) {
	f.mu.Lock()
	hook := f.onSend
	f.onSend = nil
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, s)
	if f.fail != nil {
		return "", f.fail
	}
	return f.apply(s)
}

func (f *fakeCP) apply(s controlplane.AppAudienceStatement) (controlplane.AppAudienceOutcome, error) {
	a := f.apps[s.AppID]
	switch {
	case a == nil:
		return "", controlplane.ErrAppAudienceAppNotFound
	case s.Version <= a.version:
		return controlplane.AppAudienceStale, nil
	case a.project != "" && a.project != s.ProjectID && !s.ChosenByPerson:
		a.audience, a.readers, a.version = controlplane.AppAudiencePrivate, nil, s.Version
		return controlplane.AppAudienceHeldPrivate, nil
	}
	*a = copyOfApp{project: s.ProjectID, owner: s.OwnerUserID, audience: s.Audience, readers: s.ReaderUserIDs, version: s.Version}
	return controlplane.AppAudienceApplied, nil
}

func (f *fakeCP) app(id string) copyOfApp {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.apps[id]
}

// last is the newest statement sent.
func (f *fakeCP) last() controlplane.AppAudienceStatement {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sent[len(f.sent)-1]
}

func (f *fakeCP) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.sent)
}

// world is a database with the sender over fakeCP.
type world struct {
	t   *testing.T
	env *storetest.Env
	cp  *fakeCP
	svc appaudience.Service
	n   int
}

func newWorld(t *testing.T, appIDs ...string) *world {
	t.Helper()
	env := storetest.New(t)
	cp := newFakeCP(appIDs...)
	return &world{t: t, env: env, cp: cp, svc: appaudience.New(appaudience.Deps{DB: env.ORM, ControlPlane: cp})}
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	_, err := w.env.SQL.ExecContext(context.Background(), q, args...)
	require.NoError(w.t, err, q)
}

func (w *world) count(q string, args ...any) int {
	w.t.Helper()
	var n int
	require.NoError(w.t, w.env.SQL.QueryRowContext(context.Background(), q, args...).Scan(&n), q)
	return n
}

func (w *world) project(id string) {
	w.t.Helper()
	w.n++
	at := time.Date(2026, 12, 1, w.n, 0, 0, 0, time.UTC)
	w.exec(`INSERT INTO projects (id, user_id, name, path, org_id, created_at, updated_at, last_active) VALUES ($1, $2, $1, '/p/' || $1, $3, $4, $4, $4)`,
		id, owner, org, at)
}

func (w *world) link(app, appID, project string) {
	w.t.Helper()
	w.exec(`INSERT INTO project_hosted_apps (org_id, app_name, hosted_app_id, project_id, linked_by) VALUES ($1, $2, NULLIF($3, ''), $4, 'created')`,
		org, app, appID, project)
}

func (w *world) share(project string, on bool) {
	w.t.Helper()
	c := core.ShareChange{Kind: core.ShareKindProject, ResourceID: project, OrgID: org, OwnerUserID: owner, ActorUserID: owner, Action: core.ShareActionUnshare}
	if on {
		c.Action = core.ShareActionShare
	}
	changed, err := store.ApplyShareChange(context.Background(), w.env.ORM, c)
	require.NoError(w.t, err)
	require.True(w.t, changed)
}

func (w *world) name(project, user string) {
	w.t.Helper()
	w.exec(`INSERT INTO project_members (project_id, user_id, granted_by) VALUES ($1, $2, $3)`, project, user, owner)
}

func (w *world) converge() appaudience.Pass {
	w.t.Helper()
	pass, err := w.svc.Converge(context.Background(), 100)
	require.NoError(w.t, err)
	return pass
}

func (w *world) unsent() int {
	w.t.Helper()
	return w.count(`SELECT count(*) FROM app_audience_outbox WHERE version > sent_version`)
}

// elapse makes every waiting retry due.
func (w *world) elapse() {
	w.t.Helper()
	w.exec(`UPDATE app_audience_outbox SET next_attempt_at = now()`)
}

// inTx runs fn in a transaction, as the project handlers do.
func (w *world) inTx(fn func(ctx context.Context) error) {
	w.t.Helper()
	require.NoError(w.t, w.env.ORM.RunTx(context.Background(), orm.ReadCommitted, fn))
}

func decision() core.ProjectDecision {
	o := org
	return core.ProjectDecision{OwnerUserID: owner, OrgID: &o}
}

// Sharing a project sends its apps' new state, and unsharing it sends private.
func TestSharingAProjectSendsItsApps(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1", "app-2")
	w.project("p")
	w.link("shop", "app-1", "p")
	w.link("cart", "app-2", "p")

	assert.Equal(t, 2, w.converge().Sent)
	first := w.cp.app("app-1")
	assert.Equal(t, copyOfApp{project: "p", owner: owner, audience: controlplane.AppAudiencePrivate, version: first.version}, first)
	assert.False(t, w.cp.last().ChosenByPerson)
	assert.Equal(t, org, w.cp.last().OrgID)

	w.share("p", true)
	assert.Equal(t, 2, w.converge().Sent)
	assert.Equal(t, controlplane.AppAudienceOrg, w.cp.app("app-1").audience)
	assert.Equal(t, controlplane.AppAudienceOrg, w.cp.app("app-2").audience)
	assert.Greater(t, w.cp.app("app-1").version, first.version)

	w.share("p", false)
	w.converge()
	assert.Equal(t, controlplane.AppAudiencePrivate, w.cp.app("app-1").audience)
	assert.Zero(t, w.unsent())
	assert.Zero(t, w.converge().Attempted, "nothing is due once sent")
}

// Everyone named on a project is a reader, whatever their role, so a private
// project with a second owner goes as people.
func TestNamedPeopleAreSentAsReaders(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.link("shop", "app-1", "p")

	w.name("p", "u-ada")
	w.converge()
	assert.Equal(t, controlplane.AppAudiencePeople, w.cp.app("app-1").audience)
	assert.Equal(t, []string{"u-ada"}, w.cp.app("app-1").readers)
	assert.Equal(t, owner, w.cp.app("app-1").owner)

	w.name("p", "u-second-owner")
	w.converge()
	assert.Equal(t, []string{"u-ada", "u-second-owner"}, w.cp.app("app-1").readers)

	w.share("p", true)
	w.converge()
	assert.Equal(t, controlplane.AppAudienceOrg, w.cp.app("app-1").audience)
	assert.Empty(t, w.cp.app("app-1").readers)
	w.share("p", false)

	w.exec(`DELETE FROM project_members WHERE user_id = 'u-ada'`)
	w.converge()
	assert.Equal(t, []string{"u-second-owner"}, w.cp.app("app-1").readers)

	w.exec(`DELETE FROM project_members`)
	w.converge()
	assert.Equal(t, controlplane.AppAudiencePrivate, w.cp.app("app-1").audience)
	assert.Empty(t, w.cp.app("app-1").readers)
}

// An app given to another project has no app id on its link until the control
// plane next asks: it is sent at once, by its last known id, as a person's
// choice, which opens it as the new project is shared.
func TestAnAppGivenToAnotherProjectIsSentAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.project("q")
	w.share("q", true)
	w.link("shop", "app-1", "p")
	w.converge()

	require.NoError(t, store.SetAppProject(context.Background(), w.env.ORM, store.SetAppProjectInput{
		OrgID: org, AppName: "shop", ProjectID: "q", ExpectedProjectID: "p",
	}))
	require.Equal(t, 1, w.count(`SELECT count(*) FROM project_hosted_apps WHERE hosted_app_id IS NULL`))

	assert.Equal(t, 1, w.converge().Sent)
	last := w.cp.last()
	assert.Equal(t, "app-1", last.AppID)
	assert.Equal(t, "q", last.ProjectID)
	assert.True(t, last.ChosenByPerson)
	assert.Equal(t, controlplane.AppAudienceOrg, w.cp.app("app-1").audience)
}

// A closed app an automatic link moves to a shared project stays closed; one a
// person gives to it opens.
func TestAnAutomaticLinkNeverOpensAClosedApp(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.link("shop", "app-1", "p")
	w.converge()

	w.project("q")
	w.share("q", true)
	w.exec(`INSERT INTO repos (id, project_id, name, relative_path, remote_url) VALUES ('r-q', 'q', 'r', '', 'https://github.com/acme/shop')`)
	w.exec(`DELETE FROM projects WHERE id = 'p'`)
	w.converge()
	gone := w.cp.last()
	assert.Empty(t, gone.ProjectID)
	assert.Empty(t, gone.OwnerUserID)
	assert.False(t, gone.ChosenByPerson)
	assert.Equal(t, controlplane.AppAudiencePrivate, gone.Audience)
	assert.Equal(t, owner, w.cp.app("app-1").owner, "the control plane keeps the previous owner")

	res, err := store.LinkAppToProject(context.Background(), w.env.ORM, store.LinkAppToProjectInput{
		OrgID: org, AppID: "app-1", AppName: "shop", OwnerUserID: owner, Remote: "github.com/acme/shop",
	})
	require.NoError(t, err)
	require.Equal(t, "q", res.ProjectID)
	w.converge()
	assert.Equal(t, controlplane.AppAudienceOrg, w.cp.last().Audience)
	assert.False(t, w.cp.last().ChosenByPerson)
	assert.Equal(t, controlplane.AppAudiencePrivate, w.cp.app("app-1").audience, "held private")
	assert.Equal(t, "p", w.cp.app("app-1").project)
	assert.Zero(t, w.unsent(), "held is an answer")

	w.exec(`UPDATE project_hosted_apps SET linked_by = 'person' WHERE app_name = 'shop'`)
	w.converge()
	assert.Equal(t, controlplane.AppAudienceOrg, w.cp.app("app-1").audience)
}

// A change made while an app is being sent is sent after it, and the older
// statement arriving last changes nothing.
func TestTheLastChangeWins(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.link("shop", "app-1", "p")
	w.cp.onSend = func() { w.share("p", true) }

	w.converge()
	require.Equal(t, 2, w.cp.calls())
	older, newer := w.cp.sent[0], w.cp.sent[1]
	assert.Equal(t, controlplane.AppAudiencePrivate, older.Audience)
	assert.Equal(t, controlplane.AppAudienceOrg, newer.Audience)
	assert.Greater(t, newer.Version, older.Version)
	assert.Zero(t, w.unsent())

	outcome, err := w.cp.SetAppAudience(context.Background(), older)
	require.NoError(t, err)
	assert.Equal(t, controlplane.AppAudienceStale, outcome)
	assert.Equal(t, controlplane.AppAudienceOrg, w.cp.app("app-1").audience)
}

// A control plane that is down, predates the service or refuses for any other
// reason drops nothing: the app is retried until it is taken.
func TestNothingIsDroppedWhileTheControlPlaneDoesNotTakeIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		fail error
		// attempted of two due apps in one pass: a control plane that does not
		// answer at all ends the pass.
		attempted int
	}{
		"down":                        {controlplane.ErrAppAudienceUnreachable, 1},
		"without the service":         {controlplane.ErrAppAudienceUnsupported, 1},
		"a 404 without app_not_found": {errors.New("refused (not_found)"), 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t, "app-1", "app-2")
			w.project("p")
			w.link("shop", "app-1", "p")
			w.link("cart", "app-2", "p")
			w.cp.fail = tc.fail

			pass := w.converge()
			assert.Equal(t, tc.attempted, pass.Attempted)
			assert.Zero(t, pass.Sent)
			for range 10 {
				w.elapse()
				w.converge()
			}
			assert.Equal(t, 2, w.unsent())
			assert.Equal(t, 2, w.count(`SELECT count(*) FROM app_audience_outbox`))
			assert.Zero(t, w.count(`SELECT count(*) FROM app_audience_outbox WHERE next_attempt_at > now() + interval '5 minutes'`),
				"never more than five minutes between attempts")

			w.cp.fail = nil
			w.elapse()
			w.converge()
			assert.Zero(t, w.unsent())
			assert.Equal(t, owner, w.cp.app("app-2").owner)
		})
	}
}

// A change during an outage does not wait out the backoff.
func TestAChangeIsDueAtOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.link("shop", "app-1", "p")
	w.cp.fail = controlplane.ErrAppAudienceUnreachable
	w.converge()
	w.cp.fail = nil
	w.exec(`UPDATE app_audience_outbox SET next_attempt_at = now() + interval '1 hour'`)
	assert.Zero(t, w.converge().Attempted, "waiting for its retry")

	w.share("p", true)
	assert.Equal(t, 1, w.converge().Sent)
}

// app_not_found counts as sent; the row goes only once the link is gone too.
func TestAnAppTheControlPlaneDoesNotHave(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.project("p")
	w.link("shop", "app-gone", "p")

	assert.Equal(t, 1, w.converge().Sent)
	assert.Zero(t, w.unsent())
	assert.Equal(t, 1, w.count(`SELECT count(*) FROM app_audience_outbox`), "its link stands")

	w.exec(`DELETE FROM project_hosted_apps`)
	assert.Equal(t, 1, w.converge().Sent)
	assert.Zero(t, w.count(`SELECT count(*) FROM app_audience_outbox`))
}

// The link's app id is the one sent, whatever the row last remembered.
func TestTheLinksAppIDWinsOverTheRememberedOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1", "app-2")
	w.project("p")
	w.link("shop", "app-2", "p")
	w.exec(`UPDATE app_audience_outbox SET hosted_app_id = 'app-1'`)
	assert.Equal(t, 1, w.converge().Sent)
	assert.Equal(t, "app-2", w.cp.last().AppID)
}

// A deleted project's apps are private with their owner kept, a restored one's
// are as before, and a merged one's follow the target as a person's choice.
func TestDeleteRestoreAndMerge(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.project("q")
	w.share("p", true)
	w.link("shop", "app-1", "p")
	w.converge()
	require.Equal(t, controlplane.AppAudienceOrg, w.cp.app("app-1").audience)

	w.inTx(func(ctx context.Context) error {
		_, err := store.ScheduleProjectDeletion(ctx, w.env.ORM, "p", owner, time.Now().Add(core.ProjectDeleteWindow), decision())
		return err
	})
	w.converge()
	assert.Equal(t, controlplane.AppAudiencePrivate, w.cp.app("app-1").audience)
	assert.Equal(t, owner, w.cp.app("app-1").owner)
	assert.Equal(t, "p", w.cp.app("app-1").project)

	w.inTx(func(ctx context.Context) error {
		_, err := store.RestoreProjectDeletion(ctx, w.env.ORM, "p", decision())
		return err
	})
	w.converge()
	assert.Equal(t, controlplane.AppAudienceOrg, w.cp.app("app-1").audience)

	_, err := store.MergeProjects(context.Background(), w.env.ORM, core.ProjectMerge{
		SourceID: "p", TargetID: "q", ActorUserID: owner, Decided: decision(),
		DeleteAfter: time.Now().Add(core.ProjectDeleteWindow),
	})
	require.NoError(t, err)
	w.converge()
	assert.Equal(t, "q", w.cp.app("app-1").project)
	assert.Equal(t, controlplane.AppAudiencePrivate, w.cp.app("app-1").audience, "q is private")
	assert.True(t, w.cp.last().ChosenByPerson)
}

// An app whose id was never known waits, uncounted, until a link request brings
// it.
func TestAnAppWithNoKnownIDWaits(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.link("shop", "", "p")
	assert.Zero(t, w.converge().Attempted)
	assert.Zero(t, w.cp.calls())
	due, _, err := store.AppAudienceBacklog(context.Background(), w.env.ORM)
	require.NoError(t, err)
	assert.Zero(t, due)

	_, err = store.LinkAppToProject(context.Background(), w.env.ORM, store.LinkAppToProjectInput{
		OrgID: org, AppID: "app-1", AppName: "shop", OwnerUserID: owner,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, w.converge().Sent)
	assert.Equal(t, "p", w.cp.app("app-1").project)
}

// Every app is sent again once a day, and one with no row gets one.
func TestEveryAppIsSentAgainDaily(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.link("shop", "app-1", "p")
	w.converge()
	first := w.cp.app("app-1").version
	assert.Zero(t, w.converge().Remarked)

	w.exec(`UPDATE app_audience_outbox SET marked_at = now() - interval '25 hours'`)
	pass := w.converge()
	assert.EqualValues(t, 1, pass.Remarked)
	assert.Equal(t, 1, pass.Sent)
	assert.Greater(t, w.cp.app("app-1").version, first)

	w.exec(`DELETE FROM app_audience_outbox`)
	pass = w.converge()
	assert.EqualValues(t, 1, pass.Remarked)
	assert.Equal(t, 1, pass.Sent)
}

// The version and the state go out as one: under concurrent changes, every
// version read carries the state that was committed with it.
func TestVersionAndStateAreReadTogether(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "app-1")
	w.project("p")
	w.link("shop", "app-1", "p")

	read := func() store.AppAudienceState {
		s, ok, err := store.ReadAppAudience(context.Background(), w.env.ORM, org, "shop")
		assert.NoError(t, err)
		assert.True(t, ok)
		return s
	}
	committed := map[int64]bool{read().Version: false}
	done := make(chan struct{})
	var seen []store.AppAudienceState
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				seen = append(seen, read())
			}
		}
	}()
	for i := range 40 {
		on := i%2 == 0
		w.share("p", on)
		s := read()
		committed[s.Version] = on
	}
	close(done)
	wg.Wait()
	require.NotEmpty(t, seen)
	for _, s := range seen {
		shared, ok := committed[s.Version]
		assert.True(t, ok, "version %d was never committed", s.Version)
		assert.Equal(t, shared, s.SharedWithOrg, "version %d with another state", s.Version)
	}
}

// The line the AppAudienceUnsent alert reads: how many apps are due, and the
// age of the oldest, which further changes do not reset.
func TestReportBacklog(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	w := newWorld(t, "app-1")
	line := func() map[string]any {
		logs.Reset()
		require.NoError(t, w.svc.ReportBacklog(context.Background()))
		for _, raw := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
			var got map[string]any
			require.NoError(t, json.Unmarshal([]byte(raw), &got))
			if got["msg"] == appaudience.BacklogMessage {
				return got
			}
		}
		t.Fatalf("no backlog line in %q", logs.String())
		return nil
	}
	assert.Equal(t, float64(0), line()["due"])
	assert.Equal(t, float64(0), line()["oldest_seconds"])

	w.project("p")
	w.link("shop", "app-1", "p")
	w.exec(`UPDATE app_audience_outbox SET due_since = now() - interval '20 minutes'`)
	w.share("p", true)
	got := line()
	assert.Equal(t, float64(1), got["due"])
	assert.GreaterOrEqual(t, got["oldest_seconds"], float64(20*60))

	w.converge()
	assert.Equal(t, float64(0), line()["due"])

	w.share("p", false)
	assert.Less(t, line()["oldest_seconds"], float64(60), "a new change starts a new age")
}

// Without a control plane nothing is sent, and nothing is lost.
func TestWithoutAControlPlaneNothingIsSent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.project("p")
	w.link("shop", "app-1", "p")
	svc := appaudience.New(appaudience.Deps{DB: w.env.ORM})
	pass, err := svc.Converge(context.Background(), 10)
	require.NoError(t, err)
	assert.Zero(t, pass)
	require.NoError(t, svc.ReportBacklog(context.Background()))
	assert.Equal(t, 1, w.unsent())
}
