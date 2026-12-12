package secretexec

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

func TestRedeemReturnsTheTicketsIdentityOnce(t *testing.T) {
	store := &memoryStore{}
	ticket := core.SecretExecTicket{
		ID: "ticket", ApprovalID: "approval", ChatID: "chat", ThreadID: "thread", OwnerUserID: "owner", DaemonID: "daemon",
		RefsSHA256: strings.Repeat("a", 64), ArgvSHA256: strings.Repeat("b", 64), RecipientPublicKey: "key",
		ExpiresAt: time.Now().Add(time.Minute),
	}
	ok, err := store.CreateSecretExecTicket(context.Background(), ticket)
	require.NoError(t, err)
	require.True(t, ok)

	// Malformed digests never reach the store; a mismatch does not consume.
	for _, req := range []RedeemRequest{
		{TicketID: "ticket", RefsSHA256: "short", ArgvSHA256: ticket.ArgvSHA256},
		{TicketID: "ticket", RefsSHA256: strings.Repeat("A", 64), ArgvSHA256: ticket.ArgvSHA256},
		{TicketID: "", RefsSHA256: ticket.RefsSHA256, ArgvSHA256: ticket.ArgvSHA256},
		{TicketID: "ticket", RefsSHA256: ticket.RefsSHA256, ArgvSHA256: strings.Repeat("c", 64)},
	} {
		_, err := Redeem(context.Background(), store, req)
		assert.EqualError(t, err, "secret exec ticket denied")
	}
	meta, err := Redeem(context.Background(), store, RedeemRequest{TicketID: "ticket", RefsSHA256: ticket.RefsSHA256, ArgvSHA256: ticket.ArgvSHA256})
	require.NoError(t, err)
	assert.Equal(t, &Metadata{
		ApproverUserID: "owner", ApprovalID: "approval", ChatID: "chat", ThreadID: "thread", DaemonID: "daemon",
		RefsSHA256: ticket.RefsSHA256, ArgvSHA256: ticket.ArgvSHA256, RecipientPublicKey: "key", ExpiresAt: ticket.ExpiresAt.UTC(),
	}, meta)
	_, err = Redeem(context.Background(), store, RedeemRequest{TicketID: "ticket", RefsSHA256: ticket.RefsSHA256, ArgvSHA256: ticket.ArgvSHA256})
	assert.EqualError(t, err, "secret exec ticket denied", "one use")
}

func TestRedeemReportsAStoreOutageAsUnavailable(t *testing.T) {
	_, err := Redeem(context.Background(), &failingStore{}, RedeemRequest{TicketID: "t", RefsSHA256: strings.Repeat("a", 64), ArgvSHA256: strings.Repeat("b", 64)})
	assert.EqualError(t, err, "secret exec ticket redemption unavailable")
}

type failingStore struct{ memoryStore }

func (*failingStore) RedeemSecretExecTicket(context.Context, string, string, string) (*core.SecretExecTicket, error) {
	return nil, errors.New("db down")
}
