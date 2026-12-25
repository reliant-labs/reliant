package inbox

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
)

type sentRefetches struct{ kinds []core.RefetchType }

func (s *sentRefetches) EmitUserRefetch(_ context.Context, _ string, kind core.RefetchType, _ core.RefetchOpts) error {
	s.kinds = append(s.kinds, kind)
	return errors.New("not delivered")
}

// A dismissal and its undo tell the person's other clients, and stand when
// that fails; a refused one tells nobody.
func TestDismissalsAreAnnounced(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var refused error
	sent := &sentRefetches{}
	items := announcedItems{updates: sent, Items: &MockItems{
		DismissInboxItemsFunc: func(context.Context, string, []string, time.Time) error { return refused },
		RestoreInboxItemsFunc: func(context.Context, string, []string) error { return refused },
	}}
	require.NoError(t, items.DismissInboxItems(ctx, "ada", []string{"approval:1", "approval:2"}, time.Now()))
	require.NoError(t, items.RestoreInboxItems(ctx, "ada", []string{"approval:1"}))
	require.Equal(t, []core.RefetchType{core.RefetchInbox, core.RefetchInbox}, sent.kinds)

	refused = errors.New("refused")
	require.ErrorIs(t, items.DismissInboxItems(ctx, "ada", []string{"approval:1"}, time.Now()), refused)
	require.ErrorIs(t, items.RestoreInboxItems(ctx, "ada", []string{"approval:1"}), refused)
	require.Len(t, sent.kinds, 2)
}
