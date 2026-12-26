// Copyright (c) 2026 Reliant Labs
package core

import (
	"context"
	"errors"
)

// AnswerFence is the claim an async question's answer is delivered under
// (internal/handlers/question/async_answer.go): the question and the claim's
// token. A message saved or queued under a context carrying one is written
// only while the question is still pending under that very claim, checked
// in the transaction that writes it (store's answer fence). So a delivery
// whose claim was taken over — its request stalled after losing its lock —
// writes nothing, and one that wrote first is what the takeover finds.
type AnswerFence struct {
	QuestionID string
	Token      string
}

type answerFenceKey struct{}

// WithAnswerFence returns ctx carrying fence: every message and mailbox row
// written under it is fenced by the claim.
func WithAnswerFence(ctx context.Context, fence AnswerFence) context.Context {
	return context.WithValue(ctx, answerFenceKey{}, fence)
}

// AnswerFenceFrom reports the fence ctx carries, if any.
func AnswerFenceFrom(ctx context.Context) (AnswerFence, bool) {
	fence, ok := ctx.Value(answerFenceKey{}).(AnswerFence)
	return fence, ok && fence.QuestionID != "" && fence.Token != ""
}

// ErrAnswerFenceLost refuses a fenced write whose claim is no longer the
// question's: it was taken over or released, or the question was resolved
// or withdrawn. Nothing was written. It is no serialization failure, so a
// transaction that retries those does not retry it.
var ErrAnswerFenceLost = errors.New("this answer no longer holds its question's claim; nothing was written")
