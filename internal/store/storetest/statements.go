// Copyright (c) 2026 Reliant Labs

package storetest

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/reliant-labs/forge/pkg/orm"
	"github.com/uptrace/bun"
)

// HeldHistoryReads is text only the statement that reads which attachments a
// chat's history holds contains (store.GetAttachmentsForChat).
const HeldHistoryReads = "history_windows"

// CountStatements counts the statements run through o from now on that
// contain text.
func CountStatements(o *orm.Client, text string) *atomic.Int64 {
	hook := &statementCounter{text: text, count: &atomic.Int64{}}
	// WithQueryHook returns a clone; the client under test must be the one counted.
	o.BunDB().AddQueryHook(hook) //nolint:staticcheck // SA1019
	return hook.count
}

type statementCounter struct {
	text  string
	count *atomic.Int64
}

func (h *statementCounter) BeforeQuery(ctx context.Context, _ *bun.QueryEvent) context.Context {
	return ctx
}

func (h *statementCounter) AfterQuery(_ context.Context, event *bun.QueryEvent) {
	if strings.Contains(event.Query, h.text) {
		h.count.Add(1)
	}
}
