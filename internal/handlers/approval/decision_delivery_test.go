// Copyright (c) 2027 Reliant Labs
package approval

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/store"
)

// A decision is saved with the debt to send it (decision_delivery.go).

// runSignals records what runs are sent.
type runSignals struct {
	err    error
	ended  bool
	names  []string
	sent   []map[string]interface{}
	resets int
}

func (s *runSignals) SaveDecision(ctx context.Context, _ string, save func(context.Context) error) error {
	return save(ctx)
}

func (s *runSignals) SignalWithRecovery(_ context.Context, _, name string, data interface{}, _ map[string]interface{}) error {
	s.resets++
	_, err := s.SignalOpenRun(context.Background(), "", name, data)
	return err
}

func (s *runSignals) SignalOpenRun(_ context.Context, _, name string, data interface{}) (bool, error) {
	if s.err != nil || s.ended {
		return false, s.err
	}
	s.names = append(s.names, name)
	s.sent = append(s.sent, data.(map[string]interface{}))
	return true, nil
}

type owedFixture struct {
	t       *testing.T
	svc     *Service
	repo    *db.TestDB
	card    *db.Approval
	signals *runSignals
}

func newOwedFixture(t *testing.T) *owedFixture {
	t.Helper()
	signals := &runSignals{}
	svc, repo, card := pendingCard(t, func(*db.TestDB) Signaler { return signals }, chatRows)
	return &owedFixture{t: t, svc: svc, repo: repo, card: card, signals: signals}
}

func (f *owedFixture) exec(sql string, args ...any) {
	f.t.Helper()
	_, err := f.repo.ORM().Exec(context.Background(), sql, args...)
	require.NoError(f.t, err)
}

func (f *owedFixture) approve() error {
	_, err := f.svc.Approve(approvalTestCtx(), connect.NewRequest(&reliantv1.ApproveRequest{RequestId: f.card.ID}))
	return err
}

// saveUnsent approves the card while nothing can be sent.
func (f *owedFixture) saveUnsent() {
	f.t.Helper()
	f.signals.err = errors.New("temporal is away")
	require.NoError(f.t, f.approve(), "the decision is accepted")
	f.signals.err = nil
}

func (f *owedFixture) owed() bool {
	f.t.Helper()
	var owed bool
	require.NoError(f.t, f.repo.ORM().Bun().NewRaw(`SELECT decision_delivery_due_at IS NOT NULL FROM approvals WHERE id = ?`, f.card.ID).Scan(context.Background(), &owed))
	return owed
}

// pass makes every debt due and runs one pass of the reconciler's sender.
func (f *owedFixture) pass() int {
	f.t.Helper()
	f.exec(`UPDATE approvals SET decision_delivery_due_at = now() - interval '1 second' WHERE decision_delivery_due_at IS NOT NULL`)
	sent, err := f.svc.DeliverOwedDecisions(context.Background())
	require.NoError(f.t, err)
	return sent
}

func TestOwedDecision_SentByTheRequestOwesNothing(t *testing.T) {
	f := newOwedFixture(t)
	require.NoError(t, f.approve())
	assert.False(t, f.owed())
	assert.Zero(t, f.pass())
	assert.Len(t, f.signals.sent, 1)
}

// The signal fails, or the process died before it: the next pass sends the
// decision once, and resets no run.
func TestOwedDecision_IsSentLater(t *testing.T) {
	for name, save := range map[string]func(*owedFixture){
		"the signal failed": (*owedFixture).saveUnsent,
		"the process died": func(f *owedFixture) {
			now := time.Now()
			approved := int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED)
			require.NoError(f.t, store.DecideApproval(context.Background(), f.repo.ORM(), f.card.ID, approved, nil, nil, nil, &now, "test-user"))
			require.NoError(f.t, store.OweDecisionDelivery(context.Background(), f.repo.ORM(), f.card.ID, now.Add(decisionLease)))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOwedFixture(t)
			save(f)
			require.True(t, f.owed())
			resets := f.signals.resets
			early, err := f.svc.DeliverOwedDecisions(context.Background())
			require.NoError(t, err)
			assert.Zero(t, early, "the request still has time")

			assert.Equal(t, 1, f.pass())
			assert.Zero(t, f.pass(), "settled")

			require.Len(t, f.signals.sent, 1)
			assert.Equal(t, "signal.approval."+f.card.ID, f.signals.names[0])
			assert.Equal(t, "approved", f.signals.sent[0]["status"])
			assert.Equal(t, resets, f.signals.resets, "a pass resets no run")
		})
	}
}

// A decision that cannot be recorded with its debt is not recorded at all.
func TestOwedDecision_IsSavedWithItsDebtOrNotAtAll(t *testing.T) {
	f := newOwedFixture(t)
	f.svc.deps.Deliveries = &MockDecisionDeliveries{OweDecisionDeliveryFunc: func(context.Context, string, time.Time) error {
		return errors.New("no")
	}}
	require.Error(t, f.approve())
	got, err := store.GetApproval(context.Background(), f.repo.ORM(), f.card.ID)
	require.NoError(t, err)
	assert.Equal(t, int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_PENDING), got.Status)
	assert.Empty(t, f.signals.sent)
}

// A run that ended keeps its decision owed for a day, for its owner may continue
// it.
func TestOwedDecision_OfAnEndedRun(t *testing.T) {
	f := newOwedFixture(t)
	f.saveUnsent()
	f.signals.ended = true
	assert.Zero(t, f.pass())
	assert.True(t, f.owed())
	f.exec(`UPDATE approvals SET resolved_at = now() - interval '25 hours'`)
	assert.Zero(t, f.pass())
	assert.False(t, f.owed())
}

// Of a chat on hold, only a decision saved before the hold began is sent.
func TestOwedDecision_InAHeldChat(t *testing.T) {
	for name, tc := range map[string]struct {
		heldAt string
		sent   int
	}{
		"saved before the hold": {"now() + interval '1 second'", 1},
		"saved after it began":  {"now() - interval '1 minute'", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newOwedFixture(t)
			f.saveUnsent()
			f.exec(`INSERT INTO chat_holds (chat_id, reason, created_at) VALUES ($1, 'project_deleted', `+tc.heldAt+`)`, f.card.ChatID)
			assert.Equal(t, tc.sent, f.pass())
			assert.Len(t, f.signals.sent, tc.sent)
		})
	}
}

// A decision saved without the debt, as every one was before it, is never sent.
func TestOwedDecision_OneSavedWithoutTheDebtIsNotSent(t *testing.T) {
	f := newOwedFixture(t)
	long := time.Now().Add(-30 * 24 * time.Hour)
	require.NoError(t, store.DecideApproval(context.Background(), f.repo.ORM(), f.card.ID,
		int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), nil, nil, nil, &long, "test-user"))
	assert.Zero(t, f.pass())
	assert.Empty(t, f.signals.sent)
}

// The signal built from the row is the one the request sends, but for the
// sign-in.
func TestSavedDecisionSignal(t *testing.T) {
	str := func(s string) *string { return &s }
	approved, denied := int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_APPROVED), int32(reliantv1.ApprovalStatus_APPROVAL_STATUS_DENIED)
	for name, tc := range map[string]struct {
		card *db.Approval
		want map[string]interface{}
	}{
		"approved": {&db.Approval{Status: approved}, map[string]interface{}{"status": "approved", "action_taken": ""}},
		"with an option": {&db.Approval{Status: approved, ActionTaken: str("run_once")},
			map[string]interface{}{"status": "approved", "action_taken": "run_once"}},
		"denied": {&db.Approval{Status: denied, DenialReason: str("not today")},
			map[string]interface{}{"status": "denied", "action_taken": "", "denial_reason": "not today"}},
		"a connection": {&db.Approval{Status: approved, Metadata: str(`{"connection_id":"conn-1"}`)},
			map[string]interface{}{"status": "approved", "action_taken": "", "connection_id": "conn-1"}},
		"a grant": {&db.Approval{Status: approved, Metadata: str(`{"change_approval_grant_id":"grant-1"}`)},
			map[string]interface{}{"status": "approved", "action_taken": "", "change_approval_grant_id": "grant-1"}},
	} {
		assert.Equal(t, tc.want, savedDecisionSignal(tc.card), name)
	}
}
