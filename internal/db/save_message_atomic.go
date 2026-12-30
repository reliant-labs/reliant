// Copyright (c) 2025 Reliant Labs
package db

import (
	"github.com/reliant-labs/reliant/internal/store"
)

// AtomicMessageWrite is everything one SaveMessage persists: the message row,
// its content blocks, and the chat_update that announces it. Ordinal and Seq
// are allocated by the write itself; see store.AtomicMessageWrite. The write
// is messagewrite.Service.SaveMessageAtomic.
type AtomicMessageWrite = store.AtomicMessageWrite

// AtomicMessageResult reports the numbers the database assigned.
type AtomicMessageResult = store.AtomicMessageResult

// MessageReplacement makes an AtomicMessageWrite take over the row its
// message id already names; see store.MessageReplacement.
type MessageReplacement = store.MessageReplacement
