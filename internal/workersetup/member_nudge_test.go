// Copyright (c) 2026 Reliant Labs
package workersetup

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/controlplane"
	"github.com/reliant-labs/reliant/internal/store"
)

type fakeNudgeLedger struct {
	due      []store.InboxNudgeDue
	recorded map[string]string
}

func (f *fakeNudgeLedger) DueInboxNudges(context.Context, time.Time, time.Time, time.Duration, int) ([]store.InboxNudgeDue, error) {
	return f.due, nil
}

func (f *fakeNudgeLedger) RecordInboxNudge(_ context.Context, userID, orgID string, day time.Time, _ int, outcome string, _ time.Time) error {
	f.recorded[userID+"@"+orgID+"@"+day.Format(time.DateOnly)] = outcome
	return nil
}

type fakeNudger struct {
	answers map[string]controlplane.MemberUnreadAnswer
	errs    map[string]error
	asked   []controlplane.MemberUnreadNotice
}

func (f *fakeNudger) NotifyMemberUnreadNotices(_ context.Context, n controlplane.MemberUnreadNotice) (controlplane.MemberUnreadAnswer, error) {
	f.asked = append(f.asked, n)
	return f.answers[n.UserID], f.errs[n.UserID]
}

func TestSweepMemberNudges(t *testing.T) {
	now := time.Date(2030, 1, 2, 15, 4, 5, 0, time.UTC)
	ledger := &fakeNudgeLedger{recorded: map[string]string{}, due: []store.InboxNudgeDue{
		{UserID: "ada", OrgID: "o", Unread: 3},
		{UserID: "bob", OrgID: "o", Unread: 1},
		{UserID: "cy", OrgID: "o", Unread: 2},
		{UserID: "dee", OrgID: "o", Unread: 1},
		{UserID: "eve", OrgID: "o", Unread: 1},
		{UserID: "fay", OrgID: "o", Unread: 1},
	}}
	nudger := &fakeNudger{
		answers: map[string]controlplane.MemberUnreadAnswer{"ada": {Sent: true}, "bob": {OptedOut: true}, "cy": {Deduplicated: true}, "fay": {Suppressed: true}},
		errs:    map[string]error{"dee": errors.New("unavailable"), "eve": controlplane.ErrOrgNotifyUnsupported},
	}
	asked := sweepMemberNudges(context.Background(), ledger, nudger, now)
	assert.Equal(t, 5, asked, "every answer but the outage is recorded")
	assert.Equal(t, map[string]string{
		"ada@o@2030-01-02": "sent", "bob@o@2030-01-02": "opted_out", "cy@o@2030-01-02": "deduplicated", "eve@o@2030-01-02": "unsupported",
		"fay@o@2030-01-02": "suppressed",
	}, ledger.recorded, "an outage is not recorded, so the next sweep asks again")
	assert.Len(t, nudger.asked, 6)
	assert.Equal(t, controlplane.MemberUnreadNotice{OrgID: "o", UserID: "ada", Unread: 3, Day: time.Date(2030, 1, 2, 0, 0, 0, 0, time.UTC)}, nudger.asked[0], "the day is the UTC day")
}
