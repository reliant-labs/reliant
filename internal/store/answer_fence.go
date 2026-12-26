// Copyright (c) 2026 Reliant Labs
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/reliant-labs/forge/pkg/orm"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// THE ANSWER FENCE.
//
// An async question's answer is delivered under a claim on the question
// (ClaimAsyncAnswer), and its context carries the claim (core.AnswerFence).
// Every write of a message or a mailbox row in this package goes through
// withAnswerFence, which — when the context carries a fence — locks the
// question row FOR SHARE in the writing transaction and requires it still
// pending under that claim's token before anything is written. Whoever takes
// a claim over or releases it does so under FOR UPDATE on the same row, and
// only then looks the answer's messages up (SettleAsyncAnswerClaim). So of a
// message write and a takeover, whichever reaches the row first wins: the
// write commits and the takeover finds it, or the takeover commits and the
// write is refused (core.ErrAnswerFenceLost) and writes nothing.
//
// A write with no fence on its context is untouched. A new message or
// mailbox writer must call withAnswerFence too: TestEveryMessageWriterIsFenced
// fails on one that does not, so a fenced answer can never reach an unfenced
// write.

// answerFenceSQL locks the fenced question row for the rest of the writing
// transaction, if it is still pending under the claim.
const answerFenceSQL = `
SELECT 1 FROM questions
WHERE id = $1 AND status = $2 AND answer_claim_token = $3
FOR SHARE`

// withAnswerFence runs write under the answer fence ctx carries, if any: in
// the transaction ctx carries, or in a READ COMMITTED one of its own when it
// carries none, with the question row locked and its claim checked first.
// Without a fence it is write(ctx).
func withAnswerFence(ctx context.Context, db orm.Context, write func(ctx context.Context) error) error {
	fence, ok := core.AnswerFenceFrom(ctx)
	if !ok {
		return write(ctx)
	}
	if orm.InTx(ctx) {
		if err := holdAnswerFence(ctx, db, fence); err != nil {
			return err
		}
		return write(ctx)
	}
	return db.RunTx(ctx, orm.ReadCommitted, func(txCtx context.Context) error {
		if err := holdAnswerFence(txCtx, db, fence); err != nil {
			return err
		}
		return write(txCtx)
	})
}

// holdAnswerFence locks fence's question row in ctx's transaction, and
// refuses with core.ErrAnswerFenceLost when it is no longer pending under
// fence's claim.
func holdAnswerFence(ctx context.Context, db orm.Context, fence core.AnswerFence) error {
	var one int
	err := db.QueryRow(ctx, answerFenceSQL, fence.QuestionID, int32(core.QuestionStatusPending), fence.Token).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return core.ErrAnswerFenceLost
	}
	if err != nil {
		return fmt.Errorf("check the answer's claim on question %s: %w", fence.QuestionID, err)
	}
	return nil
}
