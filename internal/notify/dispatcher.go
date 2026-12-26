// Copyright (c) 2026 Reliant Labs

// Package notify tells a person outside the app what waits in their Inbox.
//
// The Inbox stays the only source of what needs them. About once a minute the
// dispatcher reads the Inbox of each person who turned a channel on, compares it
// with what the channel already told them (notification_items) and sends the
// difference (nextMessage decides). Reading what is open, rather than reacting
// to events that can be lost, is why nothing is missed: a restart or a failed
// read only delays a message. An item is claimed in the database before it is
// sent, so no two servers send it.
//
// The one thing that can repeat is a message whose fate is unknown (a timeout, a
// server that stopped while sending): its items are mentioned once more, worded
// as a reminder, if they are still open.
//
// Every channel is off until the person turns it on, and the only recipient is
// the person whose Inbox it is.
//
//forge:provided
package notify

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
)

const (
	// passInterval is how often a server looks for people who are due, and
	// checkInterval how often each person is.
	passInterval  = 15 * time.Second
	checkInterval = time.Minute
	// batch bounds the channels one pass takes, and workers the people it
	// serves at once: each costs an Inbox read.
	batch   = 200
	workers = 4
	// readTimeout and sendTimeout bound one Inbox read and one message, and
	// settleTimeout recording how a message ended.
	readTimeout   = 20 * time.Second
	sendTimeout   = 20 * time.Second
	settleTimeout = 10 * time.Second
	// abandonedAfter is how long a message may be being sent before its server
	// is taken to have stopped. Far above sendTimeout.
	abandonedAfter = 5 * time.Minute
	// retention is how long records are kept, and pruneInterval how often old
	// ones are deleted.
	retention     = 90 * 24 * time.Hour
	pruneInterval = 6 * time.Hour

	// How long a channel that could not send is left alone.
	minRateLimitWait = 30 * time.Second
	maxRateLimitWait = 24 * time.Hour
	unavailableWait  = 5 * time.Minute
	brokenWait       = time.Hour
)

// Deps is what the dispatcher needs.
type Deps struct {
	Inbox    Inbox
	Orgs     Orgs
	Settings Settings
	Items    Items
	Messages Messages
	// Config holds the web app's address and the switch that stops all sending.
	Config *configv1.NotificationsConfig
	// Channels are the ways out this server has. With none, nothing is read
	// and nothing is sent.
	// forge:optional-dep
	Channels []Channel
	// Now is the clock; nil is time.Now.
	// forge:optional-dep
	Now func() time.Time
}

// dispatcher sends what is due.
//
//forge:contract
type dispatcher struct {
	deps     Deps
	channels map[ChannelName]Channel
	appURL   string
	now      func() time.Time
	pruned   time.Time
}

// New builds the dispatcher.
func New(deps Deps) (Service, error) {
	if deps.Inbox == nil || deps.Orgs == nil || deps.Settings == nil || deps.Items == nil || deps.Messages == nil {
		return nil, errors.New("notify: Deps.Inbox, Orgs, Settings, Items and Messages are required")
	}
	d := &dispatcher{
		deps: deps, channels: map[ChannelName]Channel{}, now: deps.Now,
		appURL: strings.TrimRight(strings.TrimSpace(deps.Config.GetAppUrl()), "/"),
	}
	if d.now == nil {
		d.now = time.Now
	}
	if deps.Config.GetEnabled() {
		for _, c := range deps.Channels {
			d.channels[c.Name()] = c
		}
	}
	if len(d.channels) > 0 && d.appURL == "" {
		return nil, errors.New("notify: the web app's address is required to send links to it")
	}
	return d, nil
}

// Run sends what is due until ctx ends. It returns at once when this server has
// no channel, or sending is switched off.
func (d *dispatcher) Run(ctx context.Context) error {
	if len(d.channels) == 0 {
		return nil
	}
	ticker := time.NewTicker(passInterval)
	defer ticker.Stop()
	for {
		if _, err := d.Pass(ctx); err != nil && ctx.Err() == nil {
			logging.WarnContext(ctx, "[notify] pass failed; the next one tries again", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Pass serves everyone who is due once and returns how many messages went out,
// or may have.
func (d *dispatcher) Pass(ctx context.Context) (int, error) {
	if len(d.channels) == 0 {
		return 0, nil
	}
	now := d.now().UTC()
	if n, err := d.deps.Messages.SettleAbandonedNotificationMessages(ctx, now.Add(-abandonedAfter), now); err != nil {
		return 0, err
	} else if n > 0 {
		logging.WarnContext(ctx, "[notify] messages were left unfinished by a server that stopped", "messages", n)
	}
	d.prune(ctx, now)

	due, err := d.deps.Settings.ClaimDueNotificationChannels(ctx, now, now.Add(checkInterval), batch)
	if err != nil {
		return 0, err
	}
	// One Inbox read serves all of a person's channels.
	people := map[string][]*core.NotificationChannel{}
	for _, s := range due {
		if d.channels[ChannelName(s.Channel)] != nil {
			people[s.UserID] = append(people[s.UserID], s)
		}
	}
	var (
		mu   sync.Mutex
		sent int
		wg   sync.WaitGroup
		slot = make(chan struct{}, workers)
	)
	for userID, settings := range people {
		slot <- struct{}{}
		wg.Go(func() {
			defer func() { <-slot }()
			n := d.serve(ctx, userID, settings)
			mu.Lock()
			sent += n
			mu.Unlock()
		})
	}
	wg.Wait()
	return sent, nil
}

func (d *dispatcher) prune(ctx context.Context, now time.Time) {
	if now.Before(d.pruned.Add(pruneInterval)) {
		return
	}
	d.pruned = now
	if _, err := d.deps.Messages.PruneNotifications(ctx, now.Add(-retention)); err != nil {
		logging.WarnContext(ctx, "[notify] deleting old records failed", "error", err)
	}
}

// serve sends what one person is due on each of settings. A failure is logged
// and costs them nothing but time: they are due again in a minute.
func (d *dispatcher) serve(ctx context.Context, userID string, settings []*core.NotificationChannel) (sent int) {
	open, err := d.openItems(ctx, userID)
	if err != nil {
		if ctx.Err() == nil {
			logging.WarnContext(ctx, "[notify] could not read a person's inbox", "user_id", userID, "error", err)
		}
		return 0
	}
	for _, s := range settings {
		n, err := d.serveChannel(ctx, s, open)
		sent += n
		if err != nil && ctx.Err() == nil {
			logging.WarnContext(ctx, "[notify] could not serve a channel", "user_id", userID, "channel", s.Channel, "error", err)
		}
	}
	return sent
}

// openItems is what may be told of userID's Inbox, each item with its org. The
// Inbox decides what they may still read, now.
func (d *dispatcher) openItems(ctx context.Context, userID string) ([]OpenItem, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	items, err := d.deps.Inbox.OpenItems(ctx, userID)
	if err != nil {
		return nil, err
	}
	items = slices.DeleteFunc(items, func(o OpenItem) bool { return o.group() == groupNone })
	if !slices.ContainsFunc(items, func(o OpenItem) bool { return o.OrgID == "" }) {
		return items, nil
	}
	org, err := d.deps.Orgs.DefaultOrg(ctx, userID)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].OrgID == "" {
			items[i].OrgID = org
		}
	}
	return items, nil
}

func (d *dispatcher) serveChannel(ctx context.Context, s *core.NotificationChannel, open []OpenItem) (sent int, err error) {
	// Settings are validated when saved. A zone that no longer loads must not
	// turn into messages at night.
	loc, err := time.LoadLocation(s.TimeZone)
	if err != nil {
		return 0, err
	}
	now := d.now().UTC()
	seen := make([]core.NotificationSighting, len(open))
	for i, o := range open {
		seen[i] = core.NotificationSighting{ItemID: o.Item.GetItemId(), Skip: !carries(s, o) || fromBefore(now, s, o)}
	}
	records, err := d.deps.Items.RecordNotificationSightings(ctx, s, seen, s.BaselineAt == nil, now)
	if err != nil {
		return 0, err
	}
	var chats []string
	for _, o := range open {
		if o.marksUnread() && o.Item.GetChatId() != "" {
			chats = append(chats, o.Item.GetChatId())
		}
	}
	read, err := d.deps.Items.ListReadNotificationChats(ctx, s.UserID, chats)
	if err != nil {
		return 0, err
	}
	byOrg := map[string][]candidate{}
	for _, o := range open {
		record, ok := records[o.Item.GetItemId()]
		if !ok || !carries(s, o) {
			continue
		}
		byOrg[o.OrgID] = append(byOrg[o.OrgID], candidate{OpenItem: o, record: record, read: read[o.Item.GetChatId()]})
	}
	if len(byOrg) == 0 {
		return 0, nil
	}
	histories, err := d.deps.Messages.NotificationHistories(ctx, s.UserID, s.Channel)
	if err != nil {
		return 0, err
	}
	// An org whose policy refuses the channel waits by itself: the person's
	// other orgs are still told of.
	waiting := func(orgID string) bool {
		at := histories[orgID].RefusedAt
		return at.After(s.UpdatedAt) && now.Before(at.Add(brokenWait))
	}
	refused := false
	for orgID := range byOrg {
		refused = refused || waiting(orgID)
	}
	for orgID, items := range byOrg {
		if waiting(orgID) {
			continue
		}
		p := nextMessage(now, loc, s, items, histories[orgID])
		if p == nil {
			continue
		}
		went, working, err := d.send(ctx, s, orgID, p, refused)
		if went {
			sent++
		}
		if err != nil || !working {
			return sent, err
		}
		refused = refused || s.Problem == string(ProblemNotAllowed)
	}
	return sent, nil
}

// send claims p's items and hands the message to the channel. went is whether it
// was sent or may have been, and working whether the channel can take another.
// refused is whether another org's policy refuses the channel, a problem that a
// message to this one does not end.
func (d *dispatcher) send(ctx context.Context, s *core.NotificationChannel, orgID string, p *plan, refused bool) (went, working bool, err error) {
	now := d.now().UTC()
	planned := make([]core.NotificationItem, len(p.items))
	for i, c := range p.items {
		planned[i] = c.record
	}
	row := &core.NotificationMessage{
		ID: uuid.NewString(), UserID: s.UserID, Channel: s.Channel, OrgID: orgID,
		Reason: string(p.reason), DigestDay: p.day, CreatedAt: now,
	}
	claimed, err := d.deps.Messages.ClaimNotificationMessage(ctx, s, row, planned)
	if err != nil {
		return false, false, err
	}
	if len(claimed) == 0 {
		return false, true, nil
	}
	var items []OpenItem
	for _, c := range p.items {
		if slices.Contains(claimed, c.Item.GetItemId()) {
			items = append(items, c.OpenItem)
		}
	}
	m := compose(row.ID, d.appURL, orgID, p.reason, items, s.IncludeTitles)

	sendCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	sendErr := d.channels[ChannelName(s.Channel)].Send(sendCtx, Recipient{UserID: s.UserID, ConnectionID: s.ConnectionID, Address: s.Address}, m)
	cancel()

	// How it ended is recorded even when the server is stopping.
	ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	now = d.now().UTC()
	outcome, problem, checkAt := outcomeOf(sendErr, now)
	if sendErr != nil {
		logging.WarnContext(ctx, "[notify] a message was not confirmed", "message_id", row.ID, "user_id", s.UserID,
			"channel", s.Channel, "outcome", string(outcome), "problem", string(problem), "error", sendErr)
	} else {
		logging.InfoContext(ctx, "[notify] sent", "message_id", row.ID, "user_id", s.UserID, "channel", s.Channel,
			"reason", string(p.reason), "items", len(items))
	}
	if err := d.deps.Messages.SettleNotificationMessage(ctx, row.ID, outcome, string(problem), now); err != nil {
		return outcome != core.NotificationNotSent, false, err
	}
	if outcome == core.NotificationUncertain {
		return true, true, nil
	}
	if problem == "" && refused {
		problem = ProblemNotAllowed
	}
	if string(problem) != s.Problem || outcome == core.NotificationNotSent {
		if err := d.deps.Settings.RecordNotificationProblem(ctx, s, string(problem), now, checkAt); err != nil {
			return outcome == core.NotificationSent, false, err
		}
		s.Problem = string(problem)
	}
	sent := outcome == core.NotificationSent
	return sent, sent || problem == ProblemNotAllowed, nil
}

// outcomeOf reads a channel's error, and says when to look at the person again.
func outcomeOf(err error, now time.Time) (core.NotificationOutcome, Problem, time.Time) {
	if err == nil {
		return core.NotificationSent, "", now.Add(checkInterval)
	}
	notSent, ok := AsNotSent(err)
	if !ok {
		return core.NotificationUncertain, "", now.Add(checkInterval)
	}
	wait := brokenWait
	switch notSent.Problem {
	case ProblemRateLimited:
		wait = min(max(notSent.RetryAfter, minRateLimitWait), maxRateLimitWait)
	case ProblemUnavailable:
		wait = unavailableWait
	case ProblemNotAllowed:
		// Its org waits, not the channel (serveChannel).
		wait = checkInterval
	}
	problem := notSent.Problem
	if problem == "" {
		problem = ProblemRejected
	}
	return core.NotificationNotSent, problem, now.Add(wait)
}
