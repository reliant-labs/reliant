// Copyright (c) 2026 Reliant Labs

package notify

import (
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

const (
	// settleWait is how long an item is open before it is sent: time to deal
	// with it in the app.
	settleWait = 2 * time.Minute
	// machineWait is settleWait for a run waiting for its machine, which
	// usually starts by itself.
	machineWait = 10 * time.Minute
	// readWait is settleWait for an item whose chat was read since it arrived.
	// It is a longer wait, not silence: the app marks the open chat read even
	// in a window nobody is looking at.
	readWait = 15 * time.Minute
	// messageGap is the least time between two messages about one org.
	messageGap = 5 * time.Minute
	// reminderWait is how long after a message that may not have arrived its
	// items are mentioned again.
	reminderWait = 10 * time.Minute
	// maxMentions is how many messages may name one item: the first, and one
	// reminder when that one may not have arrived.
	maxMentions = 2
	// baselineWindow is how long after a channel's first pass an item from
	// before it was turned on may still turn up (a section of the Inbox that
	// could not be read at first) and be left out.
	baselineWindow = 10 * time.Minute

	dayFormat = time.DateOnly
)

// candidate is an open item with what the channel already did about it.
type candidate struct {
	OpenItem
	record core.NotificationItem
	// read is whether its chat was read since it arrived.
	read bool
}

// plan is the message to send now about one org's items.
type plan struct {
	reason Reason
	items  []candidate
	// day is the local day of a daily summary.
	day string
}

// nextMessage decides what s sends now about one org's open items, nil for
// nothing. It is a pure function of its arguments.
func nextMessage(now time.Time, loc *time.Location, s *core.NotificationChannel, items []candidate, history core.NotificationHistory) *plan {
	if now.Before(history.LastMessageAt.Add(messageGap)) {
		return nil
	}
	quiet := quietAt(now, loc, s)

	var send []candidate
	due := false
	for _, c := range items {
		if !c.open() || !c.sendsNow(s) {
			continue
		}
		if quiet && (!s.QuietAllowBlocked || c.group() != groupBlocked) {
			continue
		}
		switch ready := c.ready(now); {
		case ready:
			due = true
			send = append(send, c)
		case c.record.Mentions == 0 && c.wait() == settleWait:
			// Not due on its own, but it goes with one that is.
			send = append(send, c)
		}
	}
	if due {
		reason := ReasonReminder
		for _, c := range send {
			if c.record.Mentions == 0 {
				reason = ReasonNow
			}
		}
		return &plan{reason: reason, items: send}
	}

	if quiet {
		return nil
	}
	at, day := lastDigest(now, loc, s)
	if history.LastDigestDay >= day {
		return nil
	}
	send, due = nil, false
	for _, c := range items {
		if !c.open() || c.sendsNow(s) {
			continue
		}
		send = append(send, c)
		// What arrived after that time waits for the next.
		due = due || c.record.FirstSeenAt.Before(at)
	}
	if !due {
		return nil
	}
	return &plan{reason: ReasonDigest, items: send, day: day}
}

// open is whether another message may name the item.
func (c candidate) open() bool {
	switch c.record.State {
	case core.NotificationItemWaiting, core.NotificationItemUncertain:
		return c.record.Mentions < maxMentions
	}
	return false
}

// sendsNow is whether the item goes in a message of its own time rather than
// the daily summary: as its group is set, or as the reminder of one that may
// not have arrived.
func (c candidate) sendsNow(s *core.NotificationChannel) bool {
	return c.record.Mentions > 0 || deliveryOf(s, c.group()) == core.NotificationNow
}

func (c candidate) ready(now time.Time) bool {
	switch {
	case c.record.State == core.NotificationItemUncertain:
		return !now.Before(c.record.StateAt.Add(reminderWait))
	case c.record.Mentions > 0:
		return true // its reminder was certainly not sent
	}
	return !now.Before(c.record.FirstSeenAt.Add(c.wait()))
}

func (c candidate) wait() time.Duration {
	switch {
	case c.read && c.marksUnread():
		return readWait
	case c.Item.GetKind() == reliantv1.InboxItemKind_INBOX_ITEM_KIND_WAITING_FOR_MACHINE:
		return machineWait
	}
	return settleWait
}

// fromBefore is whether an item first seen now was open before s was turned
// on, which is not news: it is recorded and never sent.
func fromBefore(now time.Time, s *core.NotificationChannel, o OpenItem) bool {
	if s.EnabledAt == nil {
		return true
	}
	if s.BaselineAt != nil && !now.Before(s.BaselineAt.Add(baselineWindow)) {
		return false
	}
	return o.since().Before(*s.EnabledAt)
}

// quietAt is whether now is in s's quiet hours, by the clock on the wall in
// loc: they start and end at the same local time across a clock change. They
// may pass midnight, and the end is not part of them.
func quietAt(now time.Time, loc *time.Location, s *core.NotificationChannel) bool {
	local := now.In(loc)
	return quietMinute(local.Hour()*60+local.Minute(), s)
}

func quietMinute(minute int, s *core.NotificationChannel) bool {
	switch {
	case !s.QuietEnabled || s.QuietStart == s.QuietEnd:
		return false
	case s.QuietStart < s.QuietEnd:
		return minute >= s.QuietStart && minute < s.QuietEnd
	}
	return minute >= s.QuietStart || minute < s.QuietEnd
}

// lastDigest is when the latest daily summary up to now was due, and the local
// day it is for: yesterday's until today's time comes, so one missed just
// before midnight still goes out. A time inside the quiet hours is moved to
// their end.
func lastDigest(now time.Time, loc *time.Location, s *core.NotificationChannel) (time.Time, string) {
	minute := s.DigestMinute
	if quietMinute(minute, s) {
		minute = s.QuietEnd
	}
	local := now.In(loc)
	on := func(day int) time.Time {
		return time.Date(local.Year(), local.Month(), day, minute/60, minute%60, 0, 0, loc)
	}
	at, day := on(local.Day()), local.Day()
	if now.Before(at) {
		at, day = on(local.Day()-1), local.Day()-1
	}
	// Named at noon, which no clock change moves to another day.
	return at, time.Date(local.Year(), local.Month(), day, 12, 0, 0, 0, loc).Format(dayFormat)
}
