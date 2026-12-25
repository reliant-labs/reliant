// Copyright (c) 2026 Reliant Labs

package notify

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db/core"
)

func newYork(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	return loc
}

// testSettings are the defaults of a channel that is on, without quiet hours.
func testSettings() *core.NotificationChannel {
	return &core.NotificationChannel{
		UserID: "ada", Channel: string(ChannelSlack), Enabled: true, Address: "U1", ConnectionID: "conn-1",
		Blocked: core.NotificationNow, NeedsYou: core.NotificationDigest,
		Automations: core.NotificationDigest, Notices: core.NotificationOff,
		TimeZone: "America/New_York", QuietStart: 22 * 60, QuietEnd: 8 * 60, DigestMinute: 9 * 60,
	}
}

func approval(id string, since time.Time) OpenItem {
	return OpenItem{OrgID: "acme", Blocks: true, Item: &reliantv1.InboxItem{
		Kind: reliantv1.InboxItemKind_INBOX_ITEM_KIND_APPROVAL, Category: reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU,
		ItemId: "approval:" + id, ChatId: "chat-" + id, ProjectName: "Website", WaitingSince: since.Format(time.RFC3339Nano),
	}}
}

func asyncQuestion(id string, since time.Time) OpenItem {
	return OpenItem{OrgID: "acme", Item: &reliantv1.InboxItem{
		Kind: reliantv1.InboxItemKind_INBOX_ITEM_KIND_QUESTION, Category: reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU,
		ItemId: "question:" + id, ChatId: "chat-" + id, ProjectName: "Website", WaitingSince: since.Format(time.RFC3339Nano),
		Payload: &reliantv1.InboxItem_Question{Question: &reliantv1.InboxQuestion{Async: true}},
	}}
}

func waiting(o OpenItem, seen time.Time) candidate {
	return candidate{OpenItem: o, record: core.NotificationItem{
		ItemID: o.Item.GetItemId(), State: core.NotificationItemWaiting, FirstSeenAt: seen, StateAt: seen,
	}}
}

// The clock changes: 2026-03-08 has no 02:00 to 03:00 in New York, and
// 2026-11-01 has 01:00 to 02:00 twice. Neither skips nor repeats a summary,
// whatever its time, and a pass that comes some minutes after it sends it.
func TestNextMessage_OneDailySummaryPerLocalDayAcrossClockChanges(t *testing.T) {
	t.Parallel()
	loc := newYork(t)
	for name, start := range map[string]time.Time{
		"the hour that does not exist": time.Date(2026, 3, 6, 12, 0, 0, 0, loc),
		"the hour that comes twice":    time.Date(2026, 10, 30, 12, 0, 0, 0, loc),
	} {
		for _, minute := range []int{0, 60 + 30, 2*60 + 30, 9 * 60, 23*60 + 59} {
			t.Run(name+" at "+time.Time{}.Add(time.Duration(minute)*time.Minute).Format("15:04"), func(t *testing.T) {
				t.Parallel()
				s := testSettings()
				s.DigestMinute = minute
				// One item that is never dealt with, so every day has a summary to send.
				items := []candidate{waiting(asyncQuestion("q", start), start)}
				var history core.NotificationHistory
				days := map[string]int{}
				for now := start; now.Before(start.Add(4 * 24 * time.Hour)); now = now.Add(7 * time.Minute) {
					p := nextMessage(now, loc, s, items, history)
					if p == nil {
						continue
					}
					require.Equal(t, ReasonDigest, p.reason)
					days[p.day]++
					history = core.NotificationHistory{LastMessageAt: now, LastDigestDay: p.day}
				}
				require.Len(t, days, 4)
				for day, n := range days {
					assert.Equal(t, 1, n, day)
				}
			})
		}
	}
}

func TestQuietHours_FollowTheWallClock(t *testing.T) {
	t.Parallel()
	loc := newYork(t)
	s := testSettings()
	s.QuietEnabled = true
	for _, day := range []time.Time{
		time.Date(2026, 3, 7, 12, 0, 0, 0, loc), time.Date(2026, 6, 1, 12, 0, 0, 0, loc), time.Date(2026, 10, 31, 12, 0, 0, 0, loc),
	} {
		for now := day; now.Before(day.Add(30 * time.Hour)); now = now.Add(time.Minute) {
			hour := now.In(loc).Hour()
			require.Equal(t, hour >= 22 || hour < 8, quietAt(now, loc, s), now.In(loc).String())
		}
	}

	// Within one day.
	s.QuietStart, s.QuietEnd = 12*60, 13*60
	at := func(h, m int) bool { return quietAt(time.Date(2026, 6, 1, h, m, 0, 0, loc), loc, s) }
	assert.False(t, at(11, 59))
	assert.True(t, at(12, 0))
	assert.True(t, at(12, 59))
	assert.False(t, at(13, 0), "the end is not part of them")

	s.QuietEnd = s.QuietStart
	assert.False(t, at(12, 0), "none when they start and end together")
}

func TestNextMessage_QuietHoursHoldBackAndDoNotDrop(t *testing.T) {
	t.Parallel()
	loc := newYork(t)
	s := testSettings()
	s.QuietEnabled = true
	seen := time.Date(2026, 6, 1, 21, 59, 0, 0, loc)
	items := []candidate{waiting(approval("a", seen), seen), waiting(approval("b", seen), seen.Add(3*time.Hour))}

	assert.Nil(t, nextMessage(time.Date(2026, 6, 1, 22, 5, 0, 0, loc), loc, s, items, core.NotificationHistory{}))
	assert.Nil(t, nextMessage(time.Date(2026, 6, 2, 7, 59, 0, 0, loc), loc, s, items, core.NotificationHistory{}))
	p := nextMessage(time.Date(2026, 6, 2, 8, 0, 0, 0, loc), loc, s, items, core.NotificationHistory{})
	require.NotNil(t, p)
	assert.Len(t, p.items, 2, "one message for the night")

	s.QuietAllowBlocked = true
	p = nextMessage(time.Date(2026, 6, 1, 22, 5, 0, 0, loc), loc, s, items[:1], core.NotificationHistory{})
	require.NotNil(t, p, "what blocks an agent is let through when the person says so")
	assert.Equal(t, ReasonNow, p.reason)
}

// A summary set inside the quiet hours goes out when they end.
func TestNextMessage_SummaryTimeInQuietHoursMovesToTheirEnd(t *testing.T) {
	t.Parallel()
	loc := newYork(t)
	s := testSettings()
	s.QuietEnabled, s.DigestMinute = true, 6*60
	seen := time.Date(2026, 6, 1, 12, 0, 0, 0, loc)
	items := []candidate{waiting(asyncQuestion("q", seen), seen)}
	assert.Nil(t, nextMessage(time.Date(2026, 6, 2, 6, 0, 0, 0, loc), loc, s, items, core.NotificationHistory{}))
	assert.Nil(t, nextMessage(time.Date(2026, 6, 2, 7, 59, 0, 0, loc), loc, s, items, core.NotificationHistory{}))
	require.NotNil(t, nextMessage(time.Date(2026, 6, 2, 8, 0, 0, 0, loc), loc, s, items, core.NotificationHistory{}))
}

// Moving the summary to later in the day does not send a second one.
func TestNextMessage_ChangedSummaryTimeSendsNoSecondOne(t *testing.T) {
	t.Parallel()
	loc := newYork(t)
	s := testSettings()
	seen := time.Date(2026, 6, 1, 7, 0, 0, 0, loc)
	items := []candidate{waiting(asyncQuestion("q", seen), seen)}
	sent := core.NotificationHistory{LastMessageAt: time.Date(2026, 6, 2, 9, 0, 0, 0, loc), LastDigestDay: "2026-06-02"}
	s.DigestMinute = 18 * 60
	assert.Nil(t, nextMessage(time.Date(2026, 6, 2, 10, 0, 0, 0, loc), loc, s, items, sent))
	assert.Nil(t, nextMessage(time.Date(2026, 6, 2, 18, 0, 0, 0, loc), loc, s, items, sent))
	assert.NotNil(t, nextMessage(time.Date(2026, 6, 3, 18, 0, 0, 0, loc), loc, s, items, sent))
}

func TestNextMessage_Waits(t *testing.T) {
	t.Parallel()
	seen := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	machine := approval("m", seen)
	machine.Item.Kind = reliantv1.InboxItemKind_INBOX_ITEM_KIND_WAITING_FOR_MACHINE
	read := waiting(approval("r", seen), seen)
	read.read = true
	for name, tc := range map[string]struct {
		item candidate
		wait time.Duration
	}{
		"an approval":              {waiting(approval("a", seen), seen), 2 * time.Minute},
		"a machine that may start": {waiting(machine, seen), 10 * time.Minute},
		"a chat that was read":     {read, 15 * time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			items := []candidate{tc.item}
			assert.Nil(t, nextMessage(seen.Add(tc.wait-time.Second), time.UTC, testSettings(), items, core.NotificationHistory{}))
			assert.NotNil(t, nextMessage(seen.Add(tc.wait), time.UTC, testSettings(), items, core.NotificationHistory{}))
		})
	}

	fresh := waiting(approval("b", seen), seen.Add(2*time.Minute))
	p := nextMessage(seen.Add(2*time.Minute), time.UTC, testSettings(), []candidate{waiting(approval("a", seen), seen), fresh, read}, core.NotificationHistory{})
	require.NotNil(t, p)
	assert.Len(t, p.items, 2, "a new item goes with one that is due; one whose chat was read keeps waiting")

	last := core.NotificationHistory{LastMessageAt: seen}
	items := []candidate{waiting(approval("a", seen), seen)}
	assert.Nil(t, nextMessage(seen.Add(messageGap-time.Second), time.UTC, testSettings(), items, last), "too soon after the last message")
	assert.NotNil(t, nextMessage(seen.Add(messageGap), time.UTC, testSettings(), items, last))
}

func TestGroups(t *testing.T) {
	t.Parallel()
	item := func(kind reliantv1.InboxItemKind, category reliantv1.InboxCategory) OpenItem {
		return OpenItem{Item: &reliantv1.InboxItem{Kind: kind, Category: category}}
	}
	since := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	assert.Equal(t, groupBlocked, approval("a", since).group())
	assert.Equal(t, groupNeedsYou, asyncQuestion("q", since).group())
	assert.Equal(t, groupAutomations, item(reliantv1.InboxItemKind_INBOX_ITEM_KIND_AUTOMATION_FAILING, reliantv1.InboxCategory_INBOX_CATEGORY_AUTOMATION).group())
	assert.Equal(t, groupNotices, item(reliantv1.InboxItemKind_INBOX_ITEM_KIND_NOTICE, reliantv1.InboxCategory_INBOX_CATEGORY_AUTOMATION).group())
	assert.Equal(t, groupNone, item(reliantv1.InboxItemKind_INBOX_ITEM_KIND_STORAGE, reliantv1.InboxCategory_INBOX_CATEGORY_HOUSEKEEPING).group())
	assert.Equal(t, groupNeedsYou, item(9999, reliantv1.InboxCategory_INBOX_CATEGORY_NEEDS_YOU).group(), "a kind this build does not know")
}
