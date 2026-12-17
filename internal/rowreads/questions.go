// Copyright (c) 2025 Reliant Labs
package rowreads

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db/core"
)

// GetQuestionByID reads a question, or (nil, nil) when there is none. It
// checks no owner: the question handlers and the workflow's question
// activity hold the chat or run that raised it.
func (r Reads) GetQuestionByID(ctx context.Context, id string) (*core.Question, error) {
	if r.questions == nil {
		return nil, ErrNoDatabase
	}
	if id == "" {
		return nil, fmt.Errorf("question ID cannot be empty")
	}
	return r.questions.GetQuestion(ctx, id)
}
