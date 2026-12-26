// Copyright (c) 2026 Reliant Labs

package notify_test

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/store"
	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// fakeChannel records what it is given and answers with err.
type fakeChannel struct {
	mu   sync.Mutex
	name notify.ChannelName // "" is Slack
	sent []notify.Message
	to   []notify.Recipient
	err  error
	// during runs while a message is being sent.
	during func()
}

func (c *fakeChannel) Name() notify.ChannelName { return cmp.Or(c.name, notify.ChannelSlack) }

func (c *fakeChannel) Send(_ context.Context, to notify.Recipient, m notify.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent, c.to = append(c.sent, m), append(c.to, to)
	if c.during != nil {
		c.during()
	}
	return c.err
}

// world is a person's Inbox, a clock and a real database that several servers
// share.
type world struct {
	t       *testing.T
	env     *storetest.Env
	now     time.Time
	open    []notify.OpenItem
	readErr error
	orgErr  error
	reads   int
	// reading runs as a pass, its settings read, reads the Inbox.
	reading func()
	channel *fakeChannel
}

func newWorld(t *testing.T) *world {
	t.Helper()
	// Not a whole number of microseconds, as the real clock.
	return &world{t: t, env: storetest.New(t), now: time.Date(2026, 6, 1, 12, 0, 0, 123456789, time.UTC), channel: &fakeChannel{}}
}

func (w *world) server(channels ...notify.Channel) notify.Service {
	w.t.Helper()
	return w.serverWith(store.NewNotificationMessageExtStore(w.env.ORM), channels...)
}

func (w *world) serverWith(messages notify.Messages, channels ...notify.Channel) notify.Service {
	w.t.Helper()
	d, err := notify.New(notify.Deps{
		Inbox: &notify.MockInbox{OpenItemsFunc: func(_ context.Context, userID string) ([]notify.OpenItem, error) {
			assert.Equal(w.t, "ada", userID)
			w.reads++
			if w.reading != nil {
				w.reading()
			}
			return slices.Clone(w.open), w.readErr
		}},
		Orgs:     &notify.MockOrgs{DefaultOrgFunc: func(context.Context, string) (string, error) { return "home", w.orgErr }},
		Settings: store.NewNotificationChannelExtStore(w.env.ORM),
		Items:    store.NewNotificationItemExtStore(w.env.ORM),
		Messages: messages,
		Config:   &configv1.NotificationsConfig{Enabled: true, AppUrl: "https://app.example.test/"},
		Channels: channels,
		Now:      func() time.Time { return w.now },
	})
	require.NoError(w.t, err)
	return d
}

func (w *world) settings() *core.NotificationChannel {
	return &core.NotificationChannel{
		UserID: "ada", Channel: "slack", Enabled: true, ConnectionID: "conn-1", Address: "U1",
		Blocked: core.NotificationNow, NeedsYou: core.NotificationDigest, Automations: core.NotificationDigest, Notices: core.NotificationOff,
		TimeZone: "UTC", QuietStart: 22 * 60, QuietEnd: 8 * 60, DigestMinute: 9 * 60,
	}
}

func (w *world) save(s *core.NotificationChannel) {
	w.t.Helper()
	require.NoError(w.t, store.SaveNotificationChannelSettings(w.t.Context(), w.env.ORM, s, w.now))
}

// pass moves the clock on and runs one pass on d.
func (w *world) pass(d notify.Service, after time.Duration) int {
	w.t.Helper()
	w.now = w.now.Add(after)
	n, err := d.Pass(w.t.Context())
	require.NoError(w.t, err)
	return n
}

// on turns the channel on with an empty Inbox and returns a server that has
// looked at it once.
func (w *world) on() notify.Service {
	w.t.Helper()
	w.save(w.settings())
	d := w.server(w.channel)
	require.Zero(w.t, w.pass(d, 0))
	return d
}

func (w *world) approval(id, org string) notify.OpenItem {
	return notify.OpenItem{OrgID: org, Blocks: true, Item: &reliantv1.InboxItem{
		Kind: reliantv1.InboxItemKind_INBOX_ITEM_KIND_APPROVAL, Category: reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU,
		ItemId: "approval:" + id, ChatId: "chat-" + id, ProjectName: "Website", WaitingSince: w.now.Format(time.RFC3339Nano),
	}}
}

func (w *world) itemState(id string) (state string, mentions int) {
	w.t.Helper()
	require.NoError(w.t, w.env.SQL.QueryRow(`SELECT state, mentions FROM notification_items WHERE item_id = $1`, "approval:"+id).Scan(&state, &mentions))
	return state, mentions
}

func TestPass_SendsAnItemOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	assert.Zero(t, w.pass(d, time.Minute), "it has only just arrived")
	assert.Equal(t, 1, w.pass(d, 2*time.Minute))
	for range 10 {
		assert.Zero(t, w.pass(d, 10*time.Minute))
	}
	require.Len(t, w.channel.sent, 1)
	assert.Equal(t, "/o/acme/c/chat-1", w.channel.sent[0].Path)
	assert.Equal(t, "https://app.example.test/o/acme/c/chat-1", w.channel.sent[0].URL)
	assert.Equal(t, []notify.Recipient{{UserID: "ada", ConnectionID: "conn-1", Address: "U1"}}, w.channel.to)

	// Gone and back is not news.
	open := w.open
	w.open = nil
	w.pass(d, time.Hour)
	w.open = open
	assert.Zero(t, w.pass(d, time.Hour))
}

// Two servers that both decided to send the same items: one message.
func TestClaim_OneServerGetsAnItem(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.save(w.settings())
	ctx := t.Context()
	s, err := store.GetNotificationChannelSettings(ctx, w.env.ORM, "ada", "slack")
	require.NoError(t, err)
	seen, err := store.RecordNotificationSightings(ctx, w.env.ORM, s, []core.NotificationSighting{{ItemID: "a"}, {ItemID: "b"}}, false, w.now)
	require.NoError(t, err)

	const servers = 8
	var (
		mu      sync.Mutex
		claimed []string
		wg      sync.WaitGroup
	)
	for i := range servers {
		wg.Go(func() {
			got, err := store.ClaimNotificationMessage(ctx, w.env.ORM, s, &core.NotificationMessage{
				ID: string(rune('a' + i)), UserID: "ada", Channel: "slack", OrgID: "acme", Reason: "now", CreatedAt: w.now,
			}, []core.NotificationItem{seen["a"], seen["b"]})
			assert.NoError(t, err)
			mu.Lock()
			defer mu.Unlock()
			claimed = append(claimed, got...)
		})
	}
	wg.Wait()
	assert.ElementsMatch(t, []string{"a", "b"}, claimed)
	var messages int
	require.NoError(t, w.env.SQL.QueryRow(`SELECT count(*) FROM notification_messages`).Scan(&messages))
	assert.Equal(t, 1, messages, "a server that claimed nothing leaves no message")
}

// Two passes overlap: this one decided what to send, and before it claims it
// another server sent the same item and could not tell whether it arrived. The
// item is that server's now: its reminder comes no sooner, and is the last.
func TestPass_AnOverlappingPassDoesNotRepeatAnItem(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	other := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	w.pass(other, time.Minute)
	w.channel.err = context.DeadlineExceeded

	overlap := func() {}
	slow := w.serverWith(&overlappingMessages{Messages: store.NewNotificationMessageExtStore(w.env.ORM), before: func() { overlap() }}, w.channel)
	// The other server runs once the lease of the slow one is over.
	overlap = func() {
		overlap = func() {}
		w.pass(other, 2*time.Minute)
	}
	assert.Zero(t, w.pass(slow, 2*time.Minute), "the other server's message told of it")
	require.Len(t, w.channel.sent, 1)
	state, mentions := w.itemState("1")
	assert.Equal(t, "uncertain", state)
	assert.Equal(t, 1, mentions)

	// The reminder too, with the other server ahead again.
	overlap = func() {
		overlap = func() {}
		w.pass(other, 2*time.Minute)
	}
	assert.Zero(t, w.pass(slow, 11*time.Minute))
	require.Len(t, w.channel.sent, 2)
	assert.Equal(t, notify.ReasonReminder, w.channel.sent[1].Reason)
	_, mentions = w.itemState("1")
	assert.Equal(t, 2, mentions, "never more than the message and its reminder")
}

// overlappingMessages runs before between a pass's decision and its claim.
type overlappingMessages struct {
	notify.Messages
	before func()
}

func (m *overlappingMessages) NotificationHistories(ctx context.Context, userID, channel string) (map[string]core.NotificationHistory, error) {
	h, err := m.Messages.NotificationHistories(ctx, userID, channel)
	m.before()
	return h, err
}

// A pass that read a group as off, and an item that arrived after the person
// turned the group on: the pass leaves it to the next, which sends it.
func TestPass_AGroupTurnedOnDuringAPassIsNotSkipped(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	off := w.settings()
	off.Blocked = core.NotificationOff
	w.save(off)
	d := w.server(w.channel)
	w.pass(d, 0)

	w.now = w.now.Add(time.Hour)
	w.reading = func() {
		w.reading = nil
		w.save(w.settings())
		w.open = []notify.OpenItem{w.approval("1", "acme")}
	}
	assert.Zero(t, w.pass(d, 0))
	assert.Zero(t, w.pass(d, time.Minute))
	assert.Equal(t, 1, w.pass(d, 2*time.Minute))
	assert.Len(t, w.channel.sent, 1)
}

// A person one server is taking is left to it, without waiting for it, and one
// taken is not due again before the next interval.
func TestClaimDue_ServersShareThePeople(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	for _, user := range []string{"ada", "bob"} {
		s := w.settings()
		s.UserID = user
		w.save(s)
	}
	claim := func() []string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		rows, err := store.ClaimDueNotificationChannels(ctx, w.env.ORM, w.now, w.now.Add(time.Minute), 100)
		require.NoError(t, err)
		var users []string
		for _, r := range rows {
			users = append(users, r.UserID)
		}
		return users
	}
	other, err := w.env.SQL.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	defer func() { _ = other.Rollback() }()
	_, err = other.Exec(`SELECT 1 FROM notification_channels WHERE user_id = 'ada' FOR UPDATE`)
	require.NoError(t, err)
	assert.Equal(t, []string{"bob"}, claim())
	require.NoError(t, other.Rollback())
	assert.Equal(t, []string{"ada"}, claim())
	assert.Empty(t, claim())
	w.now = w.now.Add(time.Minute)
	assert.ElementsMatch(t, []string{"ada", "bob"}, claim())
}

func TestPass_WhatIsDealtWithFirstIsNotSent(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	w.pass(d, time.Minute)
	w.open = nil // answered, dismissed, or no longer theirs to read
	assert.Zero(t, w.pass(d, 5*time.Minute))
	assert.Empty(t, w.channel.sent)
}

func TestPass_WhatWasOpenBeforeIsNotNews(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	before, late := w.approval("before", "acme"), w.approval("late", "acme")
	w.now = w.now.Add(time.Hour)
	w.open = []notify.OpenItem{before}
	d := w.on()
	w.open = []notify.OpenItem{before, late} // from before too, in a section that could not be read at first
	assert.Zero(t, w.pass(d, 5*time.Minute))
	w.open = append(w.open, w.approval("new", "acme"))
	assert.Zero(t, w.pass(d, time.Minute))
	assert.Equal(t, 1, w.pass(d, 2*time.Minute))
	require.Len(t, w.channel.sent, 1)
	assert.Equal(t, "/o/acme/c/chat-new", w.channel.sent[0].Path)

	// Off and on again starts afresh.
	off := w.settings()
	off.Enabled = false
	w.save(off)
	w.open = append(w.open, w.approval("while-off", "acme"))
	assert.Zero(t, w.pass(d, time.Hour))
	w.save(w.settings())
	assert.Zero(t, w.pass(d, time.Hour))
	assert.Zero(t, w.pass(d, time.Hour))
}

func TestPass_AFailedReadOnlyDelays(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "")}
	w.pass(d, time.Minute)

	w.readErr = errors.New("database away")
	assert.Zero(t, w.pass(d, 5*time.Minute))
	w.readErr, w.orgErr = nil, errors.New("membership away")
	assert.Zero(t, w.pass(d, 5*time.Minute), "without the org it cannot be linked or matched to a connection")
	w.orgErr = nil
	assert.Equal(t, 1, w.pass(d, 5*time.Minute))
	require.Len(t, w.channel.sent, 1)
	assert.Equal(t, "home", w.channel.sent[0].OrgID, "an item of no org is of the person's default org")
}

// A message whose fate is unknown is followed by one reminder, and then
// silence, whatever becomes of the reminder.
func TestPass_AnUncertainMessageIsRemindedOnce(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	w.channel.err = context.DeadlineExceeded
	w.pass(d, time.Minute)
	assert.Equal(t, 1, w.pass(d, 3*time.Minute))
	assert.Zero(t, w.pass(d, 6*time.Minute))
	assert.Equal(t, 1, w.pass(d, 6*time.Minute))
	for range 5 {
		assert.Zero(t, w.pass(d, time.Hour))
	}
	require.Len(t, w.channel.sent, 2)
	assert.Equal(t, notify.ReasonReminder, w.channel.sent[1].Reason)
	assert.Equal(t, "Still waiting for you", w.channel.sent[1].Title)
	state, mentions := w.itemState("1")
	assert.Equal(t, "uncertain", state)
	assert.Equal(t, 2, mentions)
}

func TestPass_AnUncertainMessageDealtWithIsNotReminded(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	w.channel.err = context.DeadlineExceeded
	w.pass(d, time.Minute)
	assert.Equal(t, 1, w.pass(d, 3*time.Minute))
	w.open = nil
	assert.Zero(t, w.pass(d, time.Hour))
}

// A server that stopped while sending: another takes the message for one that
// may have arrived.
func TestPass_SettlesWhatAStoppedServerLeft(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	w.pass(d, time.Minute)
	s, err := store.GetNotificationChannelSettings(t.Context(), w.env.ORM, "ada", "slack")
	require.NoError(t, err)
	seen, err := store.RecordNotificationSightings(t.Context(), w.env.ORM, s, []core.NotificationSighting{{ItemID: "approval:1"}}, false, w.now)
	require.NoError(t, err)
	claimed, err := store.ClaimNotificationMessage(t.Context(), w.env.ORM, s, &core.NotificationMessage{
		ID: "left", UserID: "ada", Channel: "slack", OrgID: "acme", Reason: "now", CreatedAt: w.now,
	}, []core.NotificationItem{seen["approval:1"]})
	require.NoError(t, err)
	require.Len(t, claimed, 1)

	assert.Zero(t, w.pass(d, 4*time.Minute), "it may still be being sent")
	assert.Zero(t, w.pass(d, 2*time.Minute))
	state, _ := w.itemState("1")
	assert.Equal(t, "uncertain", state)
	assert.Equal(t, 1, w.pass(d, 11*time.Minute))
	require.Len(t, w.channel.sent, 1)
	assert.Equal(t, notify.ReasonReminder, w.channel.sent[0].Reason)
}

func TestPass_ARateLimitIsWaitedOut(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	w.pass(d, time.Minute)
	w.channel.err = &notify.NotSent{Problem: notify.ProblemRateLimited, RetryAfter: 20 * time.Minute}
	assert.Zero(t, w.pass(d, 3*time.Minute))
	require.Len(t, w.channel.sent, 1)
	state, mentions := w.itemState("1")
	assert.Equal(t, "waiting", state)
	assert.Zero(t, mentions, "it was certainly not sent")

	w.channel.err = nil
	assert.Zero(t, w.pass(d, 19*time.Minute))
	require.Len(t, w.channel.sent, 1, "not asked again before the service said")
	assert.Equal(t, 1, w.pass(d, 2*time.Minute))
	assert.Equal(t, notify.ReasonNow, w.channel.sent[1].Reason, "not a reminder: the first never arrived")
}

func TestPass_ABrokenChannelSaysSoAndRecovers(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	// Two orgs: the second is not tried on a channel that just failed.
	w.open = []notify.OpenItem{w.approval("1", "acme"), w.approval("2", "globex")}
	w.pass(d, time.Minute)
	w.channel.err = &notify.NotSent{Problem: notify.ProblemNeedsReconnect}
	assert.Zero(t, w.pass(d, 3*time.Minute))
	assert.Len(t, w.channel.sent, 1)
	problem := func() string {
		s, err := store.GetNotificationChannelSettings(t.Context(), w.env.ORM, "ada", "slack")
		require.NoError(t, err)
		return s.Problem
	}
	assert.Equal(t, "needs_reconnect", problem())
	assert.Zero(t, w.pass(d, 30*time.Minute))
	assert.Len(t, w.channel.sent, 1, "tried again hourly, not every minute")

	w.channel.err = nil
	assert.Equal(t, 2, w.pass(d, 31*time.Minute), "one message for each org")
	assert.Empty(t, problem())
	assert.NotEqual(t, w.channel.sent[1].OrgID, w.channel.sent[2].OrgID)
}

// Turning a channel off is final, also for a pass that already read it as on.
func TestPass_ChangedSettingsWin(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme"), w.approval("2", "globex")}
	w.pass(d, time.Minute)
	w.channel.during = func() {
		off := w.settings()
		off.Enabled = false
		assert.NoError(t, store.SaveNotificationChannelSettings(context.Background(), w.env.ORM, off, w.now.Add(time.Second)))
	}
	assert.Equal(t, 1, w.pass(d, 3*time.Minute))
	assert.Len(t, w.channel.sent, 1, "the second org's message was not claimed")
	assert.Zero(t, w.pass(d, time.Hour))
}

// One org's policy refuses Slack: it waits an hour, and the others are served.
func TestPass_AnOrgThatRefusesHoldsUpNoOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	allowed := false
	d := w.server(&policyChannel{fakeChannel: w.channel, refuses: func(orgID string) bool { return orgID == "acme" && !allowed }})
	w.save(w.settings())
	w.pass(d, 0)
	problem := func() string {
		s, err := store.GetNotificationChannelSettings(t.Context(), w.env.ORM, "ada", "slack")
		require.NoError(t, err)
		return s.Problem
	}

	w.open = []notify.OpenItem{w.approval("1", "acme"), w.approval("2", "globex")}
	w.pass(d, time.Minute)
	assert.Equal(t, 1, w.pass(d, 3*time.Minute))
	require.Len(t, w.channel.sent, 1)
	assert.Equal(t, "globex", w.channel.sent[0].OrgID)
	assert.Equal(t, string(notify.ProblemNotAllowed), problem(), "shown although the other org's went out")

	w.open = append(w.open, w.approval("3", "globex"))
	w.pass(d, 10*time.Minute)
	assert.Equal(t, 1, w.pass(d, 10*time.Minute))
	assert.Equal(t, "globex", w.channel.sent[1].OrgID)
	assert.Equal(t, string(notify.ProblemNotAllowed), problem())

	allowed = true
	assert.Equal(t, 1, w.pass(d, time.Hour), "asked again after an hour")
	assert.Equal(t, "acme", w.channel.sent[2].OrgID)
	assert.Empty(t, problem())
}

// A person with Slack and push on is told of an item once on each. What becomes
// of it on one neither holds up nor repeats it on the other.
func TestPass_TwoChannelsAreApart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		err error
		// later is what the failing channel sends once it works again: the item
		// for a certain failure, a reminder for an uncertain one.
		later notify.Reason
	}{
		"both work":    {nil, ""},
		"refused":      {&notify.NotSent{Problem: notify.ProblemRejected}, notify.ReasonNow},
		"no device":    {&notify.NotSent{Problem: notify.ProblemNotConnected}, notify.ReasonNow},
		"rate limited": {&notify.NotSent{Problem: notify.ProblemRateLimited, RetryAfter: time.Hour}, notify.ReasonNow},
		"uncertain":    {errors.New("timeout"), notify.ReasonReminder},
	} {
		for _, failing := range []notify.ChannelName{notify.ChannelSlack, notify.ChannelPush} {
			t.Run(name+" on "+string(failing), func(t *testing.T) {
				t.Parallel()
				w := newWorld(t)
				bad, good := &fakeChannel{name: failing}, &fakeChannel{name: notify.ChannelPush}
				if failing == notify.ChannelPush {
					good.name = notify.ChannelSlack
				}
				d := w.server(bad, good)
				for _, c := range []notify.ChannelName{notify.ChannelSlack, notify.ChannelPush} {
					s := w.settings()
					s.Channel = string(c)
					w.save(s)
				}
				w.pass(d, 0)
				w.open = []notify.OpenItem{w.approval("1", "acme")}
				bad.err = tc.err
				w.pass(d, time.Minute)
				w.pass(d, 3*time.Minute)
				require.Len(t, good.sent, 1)
				require.Len(t, bad.sent, 1)
				assert.NotEqual(t, good.sent[0].ID, bad.sent[0].ID)

				bad.err = nil
				for range 5 {
					w.pass(d, 2*time.Hour)
				}
				assert.Len(t, good.sent, 1, "never repeated")
				if tc.later == "" {
					assert.Len(t, bad.sent, 1)
					return
				}
				require.Len(t, bad.sent, 2)
				assert.Equal(t, tc.later, bad.sent[1].Reason)
			})
		}
	}
}

// A server that lacks a channel (push, with no key) does nothing for a person
// who has it on: no Inbox read, no record, no problem.
func TestPass_AChannelThisServerLacks(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	s := w.settings()
	s.Channel = string(notify.ChannelPush)
	w.save(s)
	d := w.server(w.channel)
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	for range 3 {
		assert.Zero(t, w.pass(d, time.Hour))
	}
	assert.Zero(t, w.reads)
	assert.Empty(t, w.channel.sent)
	got, err := store.GetNotificationChannelSettings(t.Context(), w.env.ORM, "ada", string(notify.ChannelPush))
	require.NoError(t, err)
	assert.Empty(t, got.Problem)
	history, err := store.NotificationHistories(t.Context(), w.env.ORM, "ada", string(notify.ChannelPush))
	require.NoError(t, err)
	assert.Empty(t, history)
}

// A new device ends the wait of push that had none, and of nothing else.
func TestWakeNotificationChannel(t *testing.T) {
	t.Parallel()
	for problem, wakes := range map[notify.Problem]bool{notify.ProblemNotConnected: true, notify.ProblemRateLimited: false} {
		t.Run(string(problem), func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			d := w.on()
			w.open = []notify.OpenItem{w.approval("1", "acme")}
			w.channel.err = &notify.NotSent{Problem: problem, RetryAfter: time.Hour}
			w.pass(d, time.Minute)
			w.pass(d, 3*time.Minute)
			require.Len(t, w.channel.sent, 1)
			w.channel.err = nil
			w.pass(d, 2*time.Minute)
			require.Len(t, w.channel.sent, 1, "it waits")
			require.NoError(t, store.WakeNotificationChannel(t.Context(), w.env.ORM, "ada", "slack", w.now))
			w.pass(d, time.Second)
			assert.Equal(t, wakes, len(w.channel.sent) == 2)

			off := w.settings()
			off.Enabled = false
			w.save(off)
			require.NoError(t, store.WakeNotificationChannel(t.Context(), w.env.ORM, "ada", "slack", w.now))
			got, err := store.GetNotificationChannelSettings(t.Context(), w.env.ORM, "ada", "slack")
			require.NoError(t, err)
			assert.False(t, got.Enabled, "it turns nothing on")
		})
	}
}

// policyChannel refuses an org's messages, as its integrations policy does.
type policyChannel struct {
	*fakeChannel
	refuses func(orgID string) bool
}

func (c *policyChannel) Send(ctx context.Context, to notify.Recipient, m notify.Message) error {
	if c.refuses(m.OrgID) {
		return &notify.NotSent{Problem: notify.ProblemNotAllowed}
	}
	return c.fakeChannel.Send(ctx, to, m)
}

// Of several requests for a test, one sends it.
func TestClaimNotificationTest(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.save(w.settings())
	s, err := store.GetNotificationChannelSettings(t.Context(), w.env.ORM, "ada", "slack")
	require.NoError(t, err)
	claim := func(after time.Duration) bool {
		now := w.now.Add(after)
		ok, err := store.ClaimNotificationTest(context.Background(), w.env.ORM, s, now.Add(-10*time.Second), now)
		assert.NoError(t, err)
		return ok
	}
	var won atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if claim(0) {
				won.Add(1)
			}
		})
	}
	wg.Wait()
	assert.EqualValues(t, 1, won.Load())
	assert.False(t, claim(9*time.Second))
	assert.True(t, claim(10*time.Second))

	w.now = w.now.Add(time.Minute)
	w.save(w.settings())
	assert.False(t, claim(time.Hour), "the settings changed since they were read")
}

func TestPass_AnOrgsConnectionCarriesOnlyItsItems(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	s := w.settings()
	s.ConnectionOrgID = "acme"
	w.save(s)
	d := w.server(w.channel)
	w.pass(d, 0)
	w.open = []notify.OpenItem{w.approval("1", "acme"), w.approval("2", "globex"), w.approval("3", "")}
	w.pass(d, time.Minute)
	assert.Equal(t, 1, w.pass(d, 3*time.Minute))
	assert.Zero(t, w.pass(d, time.Hour))
	require.Len(t, w.channel.sent, 1)
	assert.Equal(t, "acme", w.channel.sent[0].OrgID)
	assert.Len(t, w.channel.sent[0].Lines, 1)
}

func TestPass_OneDailySummary(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	question := w.approval("1", "acme")
	question.Blocks = false
	w.open = []notify.OpenItem{question}
	sent := 0
	for range 20 { // 12:00 to 08:00
		sent += w.pass(d, time.Hour)
	}
	assert.Zero(t, sent)
	assert.Equal(t, 1, w.pass(d, time.Hour))
	for range 48 {
		assert.Zero(t, w.pass(d, time.Hour), "named once, not every day")
	}
	require.Len(t, w.channel.sent, 1)
	assert.Equal(t, notify.ReasonDigest, w.channel.sent[0].Reason)
}

// A chat read since the item arrived delays it; it does not silence it.
func TestPass_AReadChatWaitsLonger(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	_, err := w.env.SQL.Exec(`INSERT INTO chats (id, title, project_id, user_id, unread, created_at, updated_at, last_active)
		VALUES ('chat-1', 'x', $1, 'ada', 0, $2, $2, $2)`, storetest.SeedProjectID, w.now)
	require.NoError(t, err)
	d := w.on()
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	w.pass(d, time.Minute)
	assert.Zero(t, w.pass(d, 10*time.Minute))
	assert.Equal(t, 1, w.pass(d, 6*time.Minute))
}

// Without a channel, or switched off, a server reads and sends nothing.
func TestRun_NothingWithoutAChannel(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.save(w.settings())
	w.open = []notify.OpenItem{w.approval("1", "acme")}
	d := w.server()
	require.NoError(t, d.Run(t.Context()), "it returns at once")
	assert.Zero(t, w.pass(d, time.Hour))
	assert.Zero(t, w.reads)

	off, err := notify.New(notify.Deps{
		Inbox: &notify.MockInbox{}, Orgs: &notify.MockOrgs{}, Settings: &notify.MockSettings{}, Items: &notify.MockItems{}, Messages: &notify.MockMessages{},
		Config: &configv1.NotificationsConfig{Enabled: false, AppUrl: "https://app.example.test"}, Channels: []notify.Channel{w.channel},
	})
	require.NoError(t, err)
	require.NoError(t, off.Run(t.Context()))
	assert.Empty(t, w.channel.sent)

	var rows int
	require.NoError(t, w.env.SQL.QueryRow(`SELECT (SELECT count(*) FROM notification_items) + (SELECT count(*) FROM notification_messages)`).Scan(&rows))
	assert.Zero(t, rows)
}

func TestPrune_KeepsWhatIsOpen(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	d := w.on()
	stays, goes := w.approval("stays", "acme"), w.approval("goes", "acme")
	w.open = []notify.OpenItem{stays, goes}
	w.pass(d, time.Minute)
	w.pass(d, 3*time.Minute)
	w.open = w.open[:1]
	for range 100 {
		w.pass(d, 24*time.Hour)
	}
	var ids []string
	rows, err := w.env.SQL.Query(`SELECT item_id FROM notification_items`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id string
		require.NoError(t, rows.Scan(&id))
		ids = append(ids, id)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, []string{"approval:stays"}, ids, "an item still open is remembered, or it would be sent again")
	assert.Len(t, w.channel.sent, 1)
}
