// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/store/storetest"
)

// How an email went out is written to the row: on a migrated Postgres, a
// mail-app send persists MAIL_APP with no Gmail message (the send-record
// constraint refuses a SENT row whose sent_via was dropped), and a Gmail send
// persists GMAIL.
func TestSentViaPersistsOnPostgres(t *testing.T) {
	testkit.Slow(t, "builds a fresh database through every migration")
	pgFixture := func(t *testing.T) *fixture {
		f := newFixture(t)
		f.svc = New(Deps{
			Store:       NewStore(storetest.New(t).ORM),
			Gate:        allowGate(orgA, orgB),
			Clock:       &MockClock{NowFunc: func() time.Time { return f.now }},
			Email:       f.email,
			Connections: f.conns,
			Cfg:         aliasesOn,
		})
		return f
	}
	t.Run("a mail-app send reads back SENT from the mail app", func(t *testing.T) {
		f := pgFixture(t)
		it := f.emailItem(t, ItemApproved)
		_, err := f.svc.MarkItemEmailSent(ctx(), person, MarkItemEmailSentInput{ItemID: it.ID, ExpectedRevision: it.Revision})
		require.NoError(t, err)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, got.Status)
		assert.Equal(t, SendMailApp, got.SentVia)
		assert.Empty(t, got.GmailMessageID)
	})
	t.Run("a Gmail send reads back GMAIL", func(t *testing.T) {
		f := pgFixture(t)
		it := f.emailItem(t, ItemApproved)
		_, err := f.svc.SendItemEmail(ctx(), agent, f.send(it))
		require.NoError(t, err)
		got, err := f.svc.GetItem(ctx(), person, GetItemInput{ID: it.ID})
		require.NoError(t, err)
		assert.Equal(t, ItemSent, got.Status)
		assert.Equal(t, SendGmail, got.SentVia)
		assert.Equal(t, "gmail-1", got.GmailMessageID)
	})
}
