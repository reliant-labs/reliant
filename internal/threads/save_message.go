// Copyright (c) 2025 Reliant Labs
package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/attachment"
	"github.com/reliant-labs/reliant/internal/authortag"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/internal/models/message"
	"github.com/reliant-labs/reliant/internal/ptr"
	"github.com/reliant-labs/reliant/internal/store"
)

// ToolCall is an alias for the canonical message.ToolCall type.
type ToolCall = message.ToolCall

// ToolResult is an alias for the canonical message.ToolResult type.
type ToolResult = message.ToolResult

// ThinkingContent contains extended thinking content from the LLM.
//
// Content and Signature are independently optional. A turn can legitimately
// produce a Signature with no Content — the provider streamed a signed thinking
// block whose text it withheld — and that pairing MUST still be persisted: the
// signature is what lets the next turn replay the block and continue, so
// dropping it strands the thread on a prompt that can only reproduce itself.
type ThinkingContent struct {
	Content   string `json:"content"`
	Signature string `json:"signature"`
	// Redacted is the opaque, encrypted payload of a redacted_thinking block.
	// No readable text; replayed to the provider unchanged.
	Redacted string `json:"redacted,omitempty"`
}

// HasContent reports whether this carries anything worth a durable row —
// readable reasoning, a replayable signature, or a sealed block. Used by the
// write guard so "is there something to save" is defined in exactly one place
// and cannot drift from what createAssistantContentBlocks actually emits.
func (t *ThinkingContent) HasContent() bool {
	if t == nil {
		return false
	}
	return t.Content != "" || t.Signature != "" || t.Redacted != ""
}

// SaveMessageOpts contains options for saving a message to a thread.
type SaveMessageOpts struct {
	// Required fields
	ChatID string
	Thread string
	Role   int32 // MessageRole proto enum value (USER=1, ASSISTANT=2, SYSTEM=3, TOOL=4)

	// Content fields
	Content     string   // Text content
	Attachments []string // Attachment IDs
	// AttachedByAPerson marks Attachments as ones a person attached by hand:
	// a message they queued for a running thread. Every other writer names
	// ids for a run (store.GetAttachmentsForChat).
	AttachedByAPerson bool
	ToolCalls         []ToolCall   // For assistant messages
	ToolResults       []ToolResult // For tool messages
	Thinking          *ThinkingContent

	// Token tracking (provided by caller from LLM response)
	// TokenCount represents the context size (how many tokens the LLM saw)
	TokenCount int
	Cost       float64

	// Provenance (provided by caller from LLM resolution / workflow context)
	// Model is the concrete model that served the completion, captured after tag
	// resolution (e.g. "claude-4.8-opus"). Persisted to messages.model.
	Model string
	// ThinkingLevel is the effective thinking level the completion ran at,
	// after the model reconciled the requested one. Persisted to
	// messages.thinking_level; empty records nothing.
	ThinkingLevel string
	// ProviderAccountID is the provider account that served the completion
	// (messages.provider_account_id). Empty for local / one-shot drivers and
	// for every non-assistant message.
	ProviderAccountID string
	// Agent is the agent/workflow identity that produced the message
	// (e.g. "builtin://agent", "get-it-right"). Persisted to messages.agent.
	Agent string
	// Phase is the OpenAI Responses `phase` of an assistant message
	// ("commentary" / "final_answer"). Persisted onto the TEXT content block —
	// it describes that emission, and the replay path reads it back from
	// there to resend on the next turn. Empty on every other provider.
	Phase string

	// Display and workflow context
	DisplayStyle int32 // DisplayStyle proto enum value (0=unspecified, 1=info, 2=warning, 3=success, 4=hidden)
	WorkflowID   *string
	StepID       string

	// SenderThreadID and SenderKind attribute a message another agent wrote
	// (spawn_send and the other mailbox kinds) to its sender. Empty/zero
	// means the human, or the model's own output. The role stays USER either
	// way: the model must see it as a user turn on every provider.
	SenderThreadID string
	SenderKind     reliantv1.AgentMessageKind
	// SenderSubject is the sending agent's one-line subject (spawn_send's
	// `subject`); empty when it gave none.
	SenderSubject string
	// AuthorUserID and AuthorName name the person who wrote a human message
	// (messages.author_user_id / author_name): a collaborator's id and
	// display name, or the owner's name alone. Empty records nothing (the
	// owner). The mailbox drain copies them from the queued row.
	AuthorUserID string
	AuthorName   string
	// SentAt is when that author sent the message (messages.sent_at): the
	// drain passes the queue time. Nil records none; it is written only with
	// an author.
	SentAt *time.Time
	// OwnerVerified is the queued row's: the chat's owner sent it themselves
	// (messages.owner_verified).
	OwnerVerified *bool

	// Context window control
	// When true, creates a new context window with incremented sequence.
	// Used for compaction - the summary message starts fresh context.
	NewContextSequence bool

	// Idempotency (for Temporal activity retries). A save that finds a row
	// under ActivityID returns that row; ReplaceOnRetry is the one exception.
	ActivityID    *string
	AttemptNumber int32
	// ReplaceOnRetry says ActivityID names one activity of one run, so the row
	// under it is this activity's own and an attempt after the first replaces
	// it, or, when that row has to stay, saves its message after it (see
	// IsOwnMessageKey). Leave it false for a key another run can reach: the row
	// may be that run's message.
	ReplaceOnRetry bool
	// PartialActivityID is the key under which the same activity saved the
	// reply of a turn that was cut off. This save, the complete reply, takes
	// the place of the row at MessageID if it is under exactly that key. A
	// partial's own save leaves it empty, so it never replaces anything.
	PartialActivityID string
	// Kind names the write in logs.
	Kind string

	// MessageID, when non-empty, is the pre-allocated id to persist the
	// message under (delta identity protocol — streamed deltas were stamped
	// with this id, so the saved row must match). Empty generates a uuid.
	MessageID string
}

// SaveMessageResult contains the result of saving a message.
type SaveMessageResult struct {
	MessageID        string
	Ordinal          int64
	ContextWindowID  string
	ThreadTokenCount int
	MessageCount     int
	ToolCalls        []ToolCall   // Pass-through for routing
	ToolResults      []ToolResult // Pass-through for routing
	WasExisting      bool         // True if idempotent return
}

// SaveMessage saves a message to a thread with all content blocks.
// This is the primary method for persisting messages in the threads system.
//
// A compaction can open a new context window while the message is saved. The
// save then starts over from its first read, since all it reads depends on the
// window or on what was saved meanwhile.
func (s *Service) SaveMessage(ctx context.Context, opts SaveMessageOpts) (*SaveMessageResult, error) {
	if err := validateSaveMessageOpts(opts); err != nil {
		return nil, err
	}
	for range maxWindowChoices {
		result, err := s.saveInNewestWindow(ctx, opts)
		if !errors.Is(err, store.ErrContextWindowMoved) {
			return result, err
		}
		slog.InfoContext(ctx, "SaveMessage: The thread was compacted meanwhile; saving into its new context window",
			"kind", opts.Kind, "thread", opts.Thread)
	}
	return nil, fmt.Errorf("message not saved: thread %s got a new context window during each of %d tries", opts.Thread, maxWindowChoices)
}

// maxWindowChoices bounds how often one save chooses its context window. Each
// further choice takes another compaction of the same thread within a few reads.
const maxWindowChoices = 5

// saveInNewestWindow is one try of SaveMessage. It fails with
// store.ErrContextWindowMoved, having written nothing, when the window it chose
// is no longer the newest.
func (s *Service) saveInNewestWindow(ctx context.Context, opts SaveMessageOpts) (*SaveMessageResult, error) {
	// Get context window for thread - thread must already exist
	cw, err := s.GetLatestContextWindow(ctx, opts.Thread)
	if err != nil {
		return nil, lookupFailed(err,
			fmt.Sprintf("thread %s does not exist - must be created before saving messages", opts.Thread),
			fmt.Sprintf("reading thread %s's latest context window", opts.Thread))
	}
	// The thread is the chat's own.
	thread, err := s.repo.GetThread(ctx, opts.Thread)
	if err != nil && !svcerr.IsNotFound(err) {
		return nil, fmt.Errorf("reading thread %s: %w", opts.Thread, err)
	}
	if err == nil {
		if err := inChat(thread, opts.ChatID); err != nil {
			return nil, err
		}
	}
	if s.messages == nil || s.senders == nil {
		return nil, fmt.Errorf("threads: Deps.Messages and Deps.Senders are required to save a message")
	}

	// Check for existing message (idempotency), before a new window is opened:
	// a match writes nothing and would leave that window empty.
	var replace *db.MessageReplacement
	messageID, activityID := opts.MessageID, opts.ActivityID
	if opts.ActivityID != nil && *opts.ActivityID != "" {
		own, _, err := s.findOwnMessage(ctx, opts)
		if err != nil {
			return nil, err
		}
		if own != nil {
			if !opts.ReplaceOnRetry || opts.AttemptNumber <= 1 {
				return s.keepExisting(ctx, opts, own)
			}
			messageID, activityID = own.ID, own.ActivityID
			replace = &db.MessageReplacement{ActivityID: ptr.From(own.ActivityID), Attempt: opts.AttemptNumber}
		}
	}

	// Handle new context sequence (for compaction)
	// Creates a new context window with incremented sequence and links to parent CW
	if opts.NewContextSequence {
		parentCWID := cw.ID // Capture parent before reassigning cw
		// From the thread's counter, never the latest window's sequence + 1.
		newSeq, err := s.repo.AllocateContextWindowSequence(ctx, opts.Thread)
		if err != nil {
			return nil, fmt.Errorf("failed to allocate context window sequence: %w", err)
		}
		newCWID := contextWindowID(opts.ChatID, opts.Thread, newSeq)
		newCW := &db.ContextWindow{
			ID:                    newCWID,
			ThreadID:              opts.Thread,
			Sequence:              newSeq,
			ParentContextWindowID: &parentCWID, // Link to previous CW for chain traversal
			ForkAtMessageID:       nil,         // Compaction is not a branch
			CreatedAt:             now(),
		}
		// Try to create - if it exists (idempotent retry), just use it
		if _, err := s.repo.CreateContextWindow(ctx, newCW); err != nil {
			if !strings.Contains(err.Error(), "UNIQUE constraint") {
				return nil, fmt.Errorf("failed to create new context window: %w", err)
			}
			// Already exists - get it
			existingCW, err := s.GetContextWindow(ctx, newCWID)
			if err != nil {
				return nil, fmt.Errorf("failed to get existing context window: %w", err)
			}
			newCW = existingCW
		}
		cw = newCW
	}

	// Second check, on the PRE-ALLOCATED id: the row may have been written under
	// another key, and the insert would collide on messages_pkey, the same way on
	// every retry. Two writers share the id:
	//
	//   1. CallLLM persists the partial of a turn that was cut off.
	//   2. A later attempt of the same activity finishes the turn. Its reply
	//      takes the partial's place, known by the partial's exact key.
	//
	// Any other row under the id is a finished message and stays.
	if replace == nil && opts.MessageID != "" {
		existing, err := s.messages.FindMessage(ctx, opts.MessageID)
		if err != nil {
			return nil, fmt.Errorf("failed to check for existing message by id: %w", err)
		}
		if existing != nil {
			if opts.PartialActivityID == "" || ptr.From(existing.ActivityID) != opts.PartialActivityID {
				return s.keepExisting(ctx, opts, existing)
			}
			replace = &db.MessageReplacement{ActivityID: opts.PartialActivityID, Attempt: opts.AttemptNumber}
		}
	}

	// Get effective message count
	messageCount, err := s.repo.GetEffectiveMessageCount(ctx, opts.ChatID, opts.Thread)
	if err != nil {
		return nil, fmt.Errorf("failed to count messages: %w", err)
	}

	// Get thread token count from opts (context size from LLM response), and
	// the compaction threshold that goes with it. Both ride on the message's
	// chat_update, which keeps the client's compaction indicator current
	// between snapshots, so they must be what a snapshot would report
	// (GetContextUsage): the threshold of the model that produced the count.
	threadTokenCount := opts.TokenCount
	compactionThreshold := DefaultCompactionThreshold
	if threadTokenCount > 0 {
		// This message carries the count, so it is the latest token-bearing
		// message and its model is the one GetContextUsage would resolve.
		compactionThreshold = models.CompactionThresholdForModel(opts.Model)
	} else {
		contextUsage, err := s.repo.GetContextUsage(ctx, opts.ChatID, opts.Thread)
		if err != nil {
			slog.WarnContext(ctx, "Failed to get context usage for token count", "error", err)
		} else if contextUsage != nil {
			threadTokenCount = int(contextUsage.ThreadTokenCount)
			compactionThreshold = int(contextUsage.CompactionThreshold)
		}
	}

	timestamp := now()
	if messageID == "" {
		messageID = uuid.New().String()
	}

	// Build everything the write needs BEFORE opening the transaction.
	//
	// Block construction is pure except for attachment lookup, and doing it
	// out here means the durable write below is a single round trip with no
	// reads holding locks open. This is the whole point of the rewrite: the
	// previous version made 5+N round trips inside a SERIALIZABLE transaction
	// (MAX(ordinal) scan, a WITH RECURSIVE seq walk, the message insert, one
	// insert per content block, then the chat_update), and the duration of
	// that transaction — not the amount of work in it — was what produced the
	// 40001 storms.
	write := func() (*db.AtomicMessageResult, error) {
		var blocks []db.MessageContentBlock
		build := func(ctx context.Context, held []string) (_ []db.MessageContentBlock, err error) {
			if blocks, err = s.buildContentBlocks(ctx, messageID, opts, timestamp, held); err != nil {
				return nil, err
			}
			for i := range blocks {
				blocks[i].AttemptNumber = int(opts.AttemptNumber)
			}
			return blocks, nil
		}
		first, err := build(ctx, nil)
		if err != nil {
			return nil, err
		}

		message := db.AtomicMessageWrite{
			MessageID:         messageID,
			ChatID:            opts.ChatID,
			ThreadID:          opts.Thread,
			ContextWindowID:   cw.ID,
			Role:              reliantv1.MessageRole(opts.Role),
			DisplayStyle:      displayStylePtrIfNonZero(opts.DisplayStyle),
			Model:             ptr.StringIfNotEmpty(opts.Model),
			ThinkingLevel:     ptr.StringIfNotEmpty(opts.ThinkingLevel),
			Agent:             ptr.StringIfNotEmpty(opts.Agent),
			ProviderAccountID: ptr.StringIfNotEmpty(opts.ProviderAccountID),
			SenderThreadID:    ptr.StringIfNotEmpty(opts.SenderThreadID),
			SenderKind:        senderKindPtrIfNonZero(opts.SenderKind),
			SenderSubject:     ptr.StringIfNotEmpty(opts.SenderSubject),
			AuthorUserID:      ptr.StringIfNotEmpty(opts.AuthorUserID),
			AuthorName:        ptr.StringIfNotEmpty(opts.AuthorName),
			SentAt:            authorSentAt(opts),
			OwnerVerified:     opts.OwnerVerified,
			TokenCount:        ptr.IntIfPositive(opts.TokenCount),
			Cost:              ptr.Float64IfPositive(opts.Cost),
			WorkflowID:        opts.WorkflowID,
			NodeID:            ptr.StringIfNotEmpty(opts.StepID),
			ActivityID:        activityID,
			CreatedAt:         timestamp,
			Blocks:            blocks,
			Replace:           replace,

			ChatUpdateType:   db.UpdateTypeMessage,
			ChatUpdateEntity: messageID,
			// ordinal and seq are not known until the statement allocates them,
			// so the payload is rendered from the RETURNING values.
			ChatUpdateData: func(ordinal, seq, _ int64) (string, error) {
				return s.buildChatUpdateData(ctx, opts, messageID, blocks, ordinal, seq, cw.Sequence, threadTokenCount, compactionThreshold, timestamp)
			},
		}
		// A rewrite of a row keeps the attachments that row already holds,
		// whatever the chat would take by id now.
		if replace != nil && saveNamesAttachments(opts) {
			message.Rewrite = func(ctx context.Context, held []string) ([]db.MessageContentBlock, error) {
				// Built again only when the row holds a file the build above
				// left out, so the row's lock is not held over the reads
				// otherwise.
				if !slices.ContainsFunc(held, func(id string) bool { return saveNames(opts, id) && !namedBy(first, id) }) {
					blocks = first
					return first, nil
				}
				return build(ctx, held)
			}
		}
		return s.repo.SaveMessageAtomic(ctx, message)
	}

	written, err := write()
	for replace != nil && errors.Is(err, store.ErrMessageNotReplaceable) {
		// The row has to stay as it is, or another attempt took it over just
		// now. The run goes on with what this attempt answers, so that must be
		// stored all the same.
		//
		// Unless a newer attempt wrote the row. This attempt then lost its
		// heartbeat and nobody waits for its answer: the run goes on with the
		// newer one's.
		own, freeKey, findErr := s.findOwnMessage(ctx, opts)
		if findErr != nil {
			return nil, findErr
		}
		newer, findErr := s.newerAttemptsMessage(ctx, opts, own, messageID)
		if findErr != nil {
			return nil, findErr
		}
		if newer != nil {
			return s.keepExisting(ctx, opts, newer)
		}
		if own != nil {
			keep, keepErr := s.standsForSave(ctx, opts, own)
			if keepErr != nil {
				return nil, keepErr
			}
			if keep {
				return s.keepExisting(ctx, opts, own)
			}
		}
		if own != nil && ptr.From(own.ActivityID) != replace.ActivityID {
			messageID, activityID = own.ID, own.ActivityID
			replace = &db.MessageReplacement{ActivityID: ptr.From(own.ActivityID), Attempt: opts.AttemptNumber}
		} else {
			slog.WarnContext(ctx, "SaveMessage: Cannot replace the saved message; saving this one after it",
				"kind", opts.Kind,
				"messageID", messageID,
				"attemptNumber", opts.AttemptNumber)
			messageID, activityID, replace = uuid.New().String(), &freeKey, nil
		}
		written, err = write()
	}
	if err != nil {
		return nil, fmt.Errorf("failed to save message: %w", err)
	}
	if replace == nil { // a replaced row is in the count already
		messageCount++
	}

	result := SaveMessageResult{
		MessageID:        messageID,
		Ordinal:          written.Ordinal,
		ContextWindowID:  cw.ID,
		ThreadTokenCount: threadTokenCount,
		MessageCount:     messageCount,
		ToolCalls:        opts.ToolCalls,
		ToolResults:      opts.ToolResults,
		WasExisting:      false,
	}

	slog.DebugContext(ctx, "[SaveMessage] Created",
		"messageID", result.MessageID,
		"role", opts.Role,
		"ordinal", result.Ordinal,
		"attempt", opts.AttemptNumber)

	return &result, nil
}

// validateSaveMessageOpts validates the save message options.
func validateSaveMessageOpts(opts SaveMessageOpts) error {
	if opts.ChatID == "" {
		return fmt.Errorf("chat_id is required")
	}
	if opts.Thread == "" {
		return fmt.Errorf("thread is required")
	}
	if opts.Role == 0 {
		return fmt.Errorf("role cannot be unspecified")
	}
	switch reliantv1.MessageRole(opts.Role) {
	case reliantv1.MessageRole_MESSAGE_ROLE_USER,
		reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT,
		reliantv1.MessageRole_MESSAGE_ROLE_TOOL,
		reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM:
		// valid
	default:
		return fmt.Errorf("invalid role value: %d", opts.Role)
	}

	// Validate display_style if provided
	if opts.DisplayStyle != 0 {
		switch reliantv1.DisplayStyle(opts.DisplayStyle) {
		case reliantv1.DisplayStyle_DISPLAY_STYLE_INFO,
			reliantv1.DisplayStyle_DISPLAY_STYLE_WARNING,
			reliantv1.DisplayStyle_DISPLAY_STYLE_SUCCESS,
			reliantv1.DisplayStyle_DISPLAY_STYLE_HIDDEN,
			reliantv1.DisplayStyle_DISPLAY_STYLE_TRANSCRIPT:
			// valid
		default:
			return fmt.Errorf("invalid display_style value: %d", opts.DisplayStyle)
		}
	}

	// Role-specific validation
	switch reliantv1.MessageRole(opts.Role) {
	case reliantv1.MessageRole_MESSAGE_ROLE_USER:
		if opts.Content == "" && len(opts.Attachments) == 0 {
			return fmt.Errorf("content or attachments are required for user messages")
		}
	case reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT:
		// An assistant message with nothing in it produces a row with ZERO
		// content blocks, and that row is durable poison: every later turn
		// loads it as the tail of the conversation, so CallLLM's
		// end-of-history guard fires with
		//
		//   conversation history ends with assistant message after all
		//   transformations ... this usually means the user message was saved
		//   to a different thread than CallLLM reads from
		//
		// which is a misleading message for this cause — nothing is misrouted.
		// The chat then cannot advance: the retry ladder re-runs CallLLM, the
		// same empty row is still the tail, and it fails identically. Measured
		// on real data: 22 such rows accumulated, and the two newest (both at
		// 18:10:14) are exactly the two chats that wedged, at 24 logged
		// failures each.
		//
		// This used to warn and continue. Warning was the wrong call: the row
		// it allows is unrecoverable without hand-editing the database,
		// whereas rejecting the write costs only the turn that produced
		// nothing — and a turn that produced nothing has no content to lose.
		// Fail closed, at the point where the bad state would be created.
		//
		// Thinking counts as content: createAssistantContentBlocks emits a
		// thinking block, so a thinking-only turn is NOT blockless and stays
		// allowed. The condition below mirrors that function's inputs exactly,
		// so this predicate and the block-creation logic cannot drift.
		//
		// "Thinking" here includes a signature or a sealed redacted payload
		// with no readable text. That pairing used to be rejected as blockless,
		// which was the bug: the provider had signed a real thinking block, and
		// refusing the row threw away the one artifact that lets the next turn
		// resume — so the retry replayed an identical prompt and stalled the
		// same way, indefinitely.
		if opts.Content == "" && len(opts.ToolCalls) == 0 && !opts.Thinking.HasContent() {
			return fmt.Errorf(
				"refusing to save an assistant message with no content, tool calls, or thinking "+
					"(chat=%s, thread=%s): the row would have zero content blocks and would wedge "+
					"every subsequent turn of this thread",
				opts.ChatID, opts.Thread,
			)
		}
	case reliantv1.MessageRole_MESSAGE_ROLE_TOOL:
		if len(opts.ToolResults) == 0 {
			return fmt.Errorf("tool_results is required for tool messages")
		}
	}

	return nil
}

// afterKeptRow separates a message key from the number of rows under it that
// had to stay when a later attempt saved its own message.
const afterKeptRow = "|after-"

// IsOwnMessageKey reports whether rowKey names a message saved under key: key
// itself, or the key of a later attempt's message that stands after one which
// had to stay.
func IsOwnMessageKey(rowKey, key string) bool {
	return key != "" && (rowKey == key || strings.HasPrefix(rowKey, key+afterKeptRow))
}

// findOwnMessage returns the last message saved under opts.ActivityID
// (IsOwnMessageKey), or nil, and the first of its keys that is free. Every
// attempt walks the same keys, so it finds what the ones before it saved.
func (s *Service) findOwnMessage(ctx context.Context, opts SaveMessageOpts) (own *db.Message, freeKey string, err error) {
	freeKey = ptr.From(opts.ActivityID)
	for kept := 1; ; kept++ {
		existing, err := s.messages.FindMessageByActivity(ctx, opts.ChatID, ptr.From(opts.WorkflowID), freeKey)
		if err != nil {
			return nil, "", fmt.Errorf("failed to check for existing message: %w", err)
		}
		if existing == nil {
			return own, freeKey, nil
		}
		// Another thread's message is never this save's. The chat's unique index
		// on the key would refuse the insert, so say why here.
		if existing.ThreadID != opts.Thread {
			return nil, "", fmt.Errorf("activity %s already saved message %s in thread %s, not in thread %s",
				freeKey, existing.ID, existing.ThreadID, opts.Thread)
		}
		own = existing
		if !opts.ReplaceOnRetry {
			return own, "", nil
		}
		freeKey = fmt.Sprintf("%s%s%d", *opts.ActivityID, afterKeptRow, kept)
	}
}

// newerAttemptsMessage returns the message a newer attempt than this save's
// wrote, or nil: own, or without one the row that was to be replaced.
func (s *Service) newerAttemptsMessage(ctx context.Context, opts SaveMessageOpts, own *db.Message, replacedID string) (*db.Message, error) {
	row := own
	if row == nil {
		var err error
		if row, err = s.messages.FindMessage(ctx, replacedID); err != nil {
			return nil, fmt.Errorf("failed to check for a newer attempt's message: %w", err)
		}
		if row == nil {
			return nil, nil
		}
	}
	blocks, err := s.repo.ListContentBlocks(ctx, row.ID)
	if err != nil {
		return nil, fmt.Errorf("read the saved message %s: %w", row.ID, err)
	}
	for _, block := range blocks {
		if block.AttemptNumber > int(opts.AttemptNumber) {
			return row, nil
		}
	}
	return nil, nil
}

// standsForSave reports whether own, a row that cannot be replaced, answers
// this save: it says the same (a repeat of a write that went through), or this
// is the first attempt, which never writes over another. So does any row of
// tool results: a second one would answer the same calls twice.
func (s *Service) standsForSave(ctx context.Context, opts SaveMessageOpts, own *db.Message) (bool, error) {
	if opts.AttemptNumber <= 1 || reliantv1.MessageRole(opts.Role) == reliantv1.MessageRole_MESSAGE_ROLE_TOOL {
		return true, nil
	}
	differs, err := s.savedContentDiffers(ctx, opts, own.ID)
	return !differs, err
}

// keepExisting answers a save with the row that is already there, and warns
// when that row says something else: what this save carried is then not stored.
func (s *Service) keepExisting(ctx context.Context, opts SaveMessageOpts, existing *db.Message) (*SaveMessageResult, error) {
	log := slog.DebugContext
	// Only how loud the line is, so a failed read counts as no difference.
	if differs, err := s.savedContentDiffers(ctx, opts, existing.ID); err == nil && differs {
		log = slog.WarnContext
	}
	log(ctx, "SaveMessage: Keeping the message already saved",
		"kind", opts.Kind,
		"messageID", existing.ID,
		"attemptNumber", opts.AttemptNumber)

	messageCount, err := s.repo.GetEffectiveMessageCount(ctx, opts.ChatID, opts.Thread)
	if err != nil {
		return nil, fmt.Errorf("failed to get effective message count: %w", err)
	}
	return &SaveMessageResult{
		MessageID:        existing.ID,
		Ordinal:          existing.Ordinal,
		ContextWindowID:  existing.ContextWindowID,
		ThreadTokenCount: opts.TokenCount,
		MessageCount:     messageCount,
		ToolCalls:        opts.ToolCalls,
		ToolResults:      opts.ToolResults,
		WasExisting:      true,
	}, nil
}

// savedContentDiffers reports whether message messageID holds other content
// than this save would store.
func (s *Service) savedContentDiffers(ctx context.Context, opts SaveMessageOpts, messageID string) (bool, error) {
	saved, err := s.repo.ListContentBlocks(ctx, messageID)
	if err != nil {
		return false, fmt.Errorf("read the saved message %s: %w", messageID, err)
	}
	// What the row holds counts as this save's: a rewrite would keep it.
	incoming, err := s.buildContentBlocks(ctx, messageID, opts, now(), attachmentIDsIn(saved))
	if err != nil {
		return false, err
	}
	stored := func(text *string) string { return store.StorableText(ptr.From(text)) }
	return !slices.EqualFunc(saved, incoming, func(a *db.MessageContentBlock, b db.MessageContentBlock) bool {
		return a.BlockType == b.BlockType && stored(a.Content) == stored(b.Content) && stored(a.ToolCallID) == stored(b.ToolCallID) &&
			stored(a.ToolName) == stored(b.ToolName) && stored(a.ToolInput) == stored(b.ToolInput)
	}), nil
}

// saveNamesAttachments reports whether this save names any attachment.
func saveNamesAttachments(opts SaveMessageOpts) bool {
	return len(opts.Attachments) > 0 || slices.ContainsFunc(opts.ToolResults, func(r ToolResult) bool { return len(r.AttachmentIDs) > 0 })
}

// saveNames reports whether this save names attachment id.
func saveNames(opts SaveMessageOpts, id string) bool {
	return slices.Contains(opts.Attachments, id) ||
		slices.ContainsFunc(opts.ToolResults, func(r ToolResult) bool { return slices.Contains(r.AttachmentIDs, id) })
}

// namedBy reports whether one of blocks is id's.
func namedBy(blocks []db.MessageContentBlock, id string) bool {
	return slices.ContainsFunc(blocks, func(b db.MessageContentBlock) bool {
		switch b.BlockType {
		case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE,
			reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT,
			reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE:
			return ptr.From(b.Content) == id
		}
		return false
	})
}

// attachmentIDsIn is the attachment ids blocks name.
func attachmentIDsIn(blocks []*db.MessageContentBlock) []string {
	var ids []string
	for _, b := range blocks {
		switch b.BlockType {
		case reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE,
			reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT,
			reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE:
			if b.Content != nil && *b.Content != "" {
				ids = append(ids, *b.Content)
			}
		}
	}
	return ids
}

// attachmentsFor is those of ids a block of this save may name, by id: what
// the chat may hold (GetAttachmentsForChat), and of held, what the row being
// written again already holds.
func (s *Service) attachmentsFor(ctx context.Context, chatID string, ids, held []string) (map[string]*db.Attachment, error) {
	usable, err := s.repo.GetAttachmentsForChat(ctx, chatID, ids)
	if err != nil {
		return nil, err
	}
	var kept []string
	for _, id := range ids {
		if usable[id] == nil && slices.Contains(held, id) {
			kept = append(kept, id)
		}
	}
	if len(kept) == 0 {
		return usable, nil
	}
	atts, err := s.repo.GetAttachmentsByIDs(ctx, kept)
	if err != nil {
		return nil, err
	}
	if usable == nil {
		usable = make(map[string]*db.Attachment, len(atts))
	}
	for _, att := range atts {
		usable[att.ID] = att
	}
	return usable, nil
}

// createContentBlocks creates the appropriate content blocks based on message role.
func (s *Service) buildContentBlocks(ctx context.Context, messageID string, opts SaveMessageOpts, timestamp time.Time, held []string) ([]db.MessageContentBlock, error) {
	switch reliantv1.MessageRole(opts.Role) {
	case reliantv1.MessageRole_MESSAGE_ROLE_USER:
		return s.buildUserContentBlocks(ctx, messageID, opts, timestamp, held)
	case reliantv1.MessageRole_MESSAGE_ROLE_ASSISTANT:
		return s.buildAssistantContentBlocks(messageID, opts, timestamp), nil
	case reliantv1.MessageRole_MESSAGE_ROLE_TOOL:
		return s.buildToolContentBlocks(ctx, messageID, opts, timestamp, held)
	case reliantv1.MessageRole_MESSAGE_ROLE_SYSTEM:
		return s.buildSystemContentBlocks(messageID, opts, timestamp), nil
	}
	return nil, nil
}

// createUserContentBlocks creates content blocks for user messages.
// buildUserContentBlocks is one of two builders that take a context (the other
// is buildToolContentBlocks): both resolve attachment metadata, and that read
// must happen BEFORE the write statement rather than inside it. Reading here
// keeps the durable write a single round trip with no lookups holding locks
// open.
func (s *Service) buildUserContentBlocks(ctx context.Context, messageID string, opts SaveMessageOpts, timestamp time.Time, held []string) ([]db.MessageContentBlock, error) {
	var blocks []db.MessageContentBlock
	position := 0

	// Create text block if content is provided
	if opts.Content != "" {
		blocks = append(blocks, db.MessageContentBlock{
			ID:        uuid.New().String(),
			MessageID: messageID,
			Position:  position,
			BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT,
			Content:   &opts.Content,
			Version:   ptr.Of(1),
			CreatedAt: timestamp,
			UpdatedAt: timestamp,
		})
		position++
	}

	// Create attachment blocks. Each id must name an attachment the chat may
	// hold (GetAttachmentsForChat). One that is missing or not usable here
	// becomes a note in its place, the same for both so the message never
	// says which, rather than failing the save: a mailbox drain or a
	// workflow's save step that failed on it would retry the same ids forever
	// and wedge the thread.
	read := ctx
	if opts.AttachedByAPerson {
		read = authz.WithPersonAttaching(ctx)
	}
	usable, err := s.attachmentsFor(read, opts.ChatID, opts.Attachments, held)
	if err != nil {
		return nil, fmt.Errorf("failed to read the message's attachments: %w", err)
	}
	for _, attachmentID := range opts.Attachments {
		att := usable[attachmentID]
		if att == nil {
			slog.WarnContext(ctx, "SaveMessage: attachment withheld from the message: missing, or not usable in this chat",
				"attachment_id", attachmentID, "chat_id", opts.ChatID)
			note := core.UnavailableAttachmentNote(attachmentID)
			blocks = append(blocks, db.MessageContentBlock{
				ID:        uuid.New().String(),
				MessageID: messageID,
				Position:  position,
				BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT,
				Content:   &note,
				Version:   ptr.Of(1),
				CreatedAt: timestamp,
				UpdatedAt: timestamp,
			})
			position++
			continue
		}

		var blockType reliantv1.ContentBlockType
		switch att.AttachmentType {
		case string(attachment.TypeImage):
			blockType = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE
		case string(attachment.TypeFileReference):
			blockType = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_FILE_REFERENCE
		case "document":
			blockType = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT
		default:
			return nil, fmt.Errorf("invalid attachment type %q for attachment %s", att.AttachmentType, attachmentID)
		}

		attachmentRef := attachmentID
		blocks = append(blocks, db.MessageContentBlock{
			ID:        uuid.New().String(),
			MessageID: messageID,
			Position:  position,
			BlockType: blockType,
			Content:   &attachmentRef,
			Version:   ptr.Of(1),
			CreatedAt: timestamp,
			UpdatedAt: timestamp,
		})
		position++
	}

	return blocks, nil
}

// createAssistantContentBlocks creates content blocks for assistant messages.
func (s *Service) buildAssistantContentBlocks(messageID string, opts SaveMessageOpts, timestamp time.Time) []db.MessageContentBlock {
	var blocks []db.MessageContentBlock
	position := 0

	// Create thinking block when there is readable reasoning OR a signature.
	//
	// The signature alone is worth a row: it is what the provider verifies to
	// let the model resume its own reasoning next turn. Persisting text-only
	// used to drop signature-bearing turns entirely, which is what wedged a
	// thread into replaying the same prompt forever.
	if opts.Thinking != nil && (opts.Thinking.Content != "" || opts.Thinking.Signature != "") {
		var thinkingSig *string
		if opts.Thinking.Signature != "" {
			thinkingSig = &opts.Thinking.Signature
		}

		slog.Debug("[SaveMessage] Creating thinking block",
			"message_id", messageID,
			"thinking_len", len(opts.Thinking.Content),
			"has_signature", opts.Thinking.Signature != "",
			"position", position)

		blocks = append(blocks, db.MessageContentBlock{
			ID:               uuid.New().String(),
			MessageID:        messageID,
			Position:         position,
			BlockType:        reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_THINKING,
			Content:          &opts.Thinking.Content,
			ThoughtSignature: thinkingSig,
			Version:          ptr.Of(1),
			CreatedAt:        timestamp,
			UpdatedAt:        timestamp,
		})
		position++
	}

	// Create the redacted thinking block, if the provider sealed one. Its own
	// block type, so nothing downstream can read the ciphertext as reasoning.
	if opts.Thinking != nil && opts.Thinking.Redacted != "" {
		slog.Debug("[SaveMessage] Creating redacted thinking block",
			"message_id", messageID,
			"data_len", len(opts.Thinking.Redacted),
			"position", position)

		blocks = append(blocks, db.MessageContentBlock{
			ID:        uuid.New().String(),
			MessageID: messageID,
			Position:  position,
			BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_REDACTED_THINKING,
			Content:   &opts.Thinking.Redacted,
			Version:   ptr.Of(1),
			CreatedAt: timestamp,
			UpdatedAt: timestamp,
		})
		position++
	}

	// Create text block if content is provided
	if opts.Content != "" {
		// Phase belongs to the TEXT block specifically: it labels the
		// assistant's message emission ("commentary" / "final_answer"), which
		// is the text, and the replay path rebuilds assistant history from
		// these blocks. Nil when unreported so the column stays NULL rather
		// than storing "" — the wire field is an enum, and "absent" and
		// "empty" must not collapse.
		var phase *string
		if opts.Phase != "" {
			phase = &opts.Phase
		}

		blocks = append(blocks, db.MessageContentBlock{
			ID:        uuid.New().String(),
			MessageID: messageID,
			Position:  position,
			BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT,
			Content:   &opts.Content,
			Phase:     phase,
			Version:   ptr.Of(1),
			CreatedAt: timestamp,
			UpdatedAt: timestamp,
		})
		position++
	}

	// Create tool_call blocks
	for i, toolCall := range opts.ToolCalls {
		var thoughtSig *string
		if toolCall.ThoughtSignature != "" {
			thoughtSig = &toolCall.ThoughtSignature
		}

		blocks = append(blocks, db.MessageContentBlock{
			ID:               uuid.New().String(),
			MessageID:        messageID,
			Position:         position + i,
			BlockType:        reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_CALL,
			ToolName:         &toolCall.Name,
			ToolCallID:       &toolCall.ID,
			ToolInput:        &toolCall.Input,
			ThoughtSignature: thoughtSig,
			Version:          ptr.Of(1),
			CreatedAt:        timestamp,
			UpdatedAt:        timestamp,
		})
	}

	return blocks
}

// buildToolContentBlocks builds the content blocks for tool messages.
//
// A tool result may carry attachment ids (see message.ToolResult.AttachmentIDs).
// Each one becomes a sibling IMAGE block immediately after its tool_result
// block, in exactly the representation the user-upload path produces: block
// type IMAGE with the attachment id as Content. Reusing that representation is
// the whole point — the attachment fetch, the /api/attachments/{id} serving and
// the existing renderer all key off it, so a generated image travels the same
// road as an uploaded one rather than needing a second one built for it.
//
// This BUILDS rather than writes, unlike the createToolContentBlocks it
// replaces: every block for a message now goes in through one atomic statement
// (SaveMessageAtomic) so concurrent writers cannot collide on seq. The
// attachment lookup still needs a DB read, so this keeps a ctx and an error
// return even though nothing here writes.
//
// `position` is therefore explicit and no longer the loop index: an attachment
// block occupies a position of its own, so with any attachment present the
// tool_result for result i is no longer at position i.
func (s *Service) buildToolContentBlocks(ctx context.Context, messageID string, opts SaveMessageOpts, timestamp time.Time, held []string) ([]db.MessageContentBlock, error) {
	blocks := make([]db.MessageContentBlock, 0, len(opts.ToolResults))
	position := 0

	// One read for every result's attachments. A failed one costs the media
	// blocks and not the save (toolAttachmentBlock).
	var attachmentIDs []string
	for _, result := range opts.ToolResults {
		attachmentIDs = append(attachmentIDs, result.AttachmentIDs...)
	}
	var usable map[string]*db.Attachment
	var readErr error
	if len(attachmentIDs) > 0 {
		if usable, readErr = s.attachmentsFor(ctx, opts.ChatID, attachmentIDs, held); readErr != nil {
			slog.WarnContext(ctx, "[SaveMessage] Failed to load tool result attachments; skipping their content blocks",
				"error", readErr, "message_id", messageID)
		}
	}

	for _, result := range opts.ToolResults {
		blocks = append(blocks, db.MessageContentBlock{
			ID:         uuid.New().String(),
			MessageID:  messageID,
			Position:   position,
			BlockType:  reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TOOL_RESULT,
			ToolCallID: &result.ToolCallID,
			ToolName:   ptr.StringIfNotEmpty(result.Name),
			Content:    &result.Content,
			IsError:    &result.IsError,
			Version:    ptr.Of(1),
			CreatedAt:  timestamp,
			UpdatedAt:  timestamp,
		})
		position++

		resultAt := len(blocks) - 1
		content := result.Content
		for _, attachmentID := range result.AttachmentIDs {
			if attachmentID == "" || readErr != nil {
				continue
			}
			att := usable[attachmentID]
			if att == nil {
				slog.WarnContext(ctx, "[SaveMessage] Tool result attachment withheld: missing, or not usable in this chat",
					"attachment_id", attachmentID, "chat_id", opts.ChatID, "message_id", messageID)
				// In the result's own text: a tool message holds nothing but
				// results and their media.
				content += "\n\n" + core.UnavailableAttachmentNote(attachmentID)
				blocks[resultAt].Content = &content
				continue
			}
			block, ok := toolAttachmentBlock(ctx, messageID, att, position, timestamp)
			if !ok {
				continue
			}
			blocks = append(blocks, block)
			position++
		}
	}
	return blocks, nil
}

// toolAttachmentBlock is one attachment as a content block on a tool message,
// reporting whether there is a block to append.
//
// An attachment the chat may not hold (GetAttachmentsForChat) never gets here:
// the caller says so in the result's text. It, an unreadable one and a
// non-image never fail the save: the message also carries the tool's textual
// result and the model's own view of the image, and failing the whole save
// would discard a completed turn — including work that cost money — over a
// thumbnail.
//
// It BUILDS rather than writes (it used to end in CreateContentBlock), because
// every block for a message is now inserted by one atomic statement.
func toolAttachmentBlock(ctx context.Context, messageID string, att *db.Attachment, position int, timestamp time.Time) (db.MessageContentBlock, bool) {
	// A generated video rides in an IMAGE-typed block like an image does: the
	// block type only says "render this attachment", and the UI splits the two
	// by MIME. Replay to the model drops it (see messageconv.ContentBlockToPart).
	// An image a tool presented to the user (TypeDisplay) is rendered the same
	// way and dropped from replay the same way. A document (a PDF the view or
	// read_attachment tool returned) gets a DOCUMENT block, which the history
	// reload folds back into its tool result (messageconv.foldToolResultMedia).
	var blockType reliantv1.ContentBlockType
	switch att.AttachmentType {
	case string(attachment.TypeImage), string(attachment.TypeVideo), string(attachment.TypeDisplay):
		blockType = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_IMAGE
	case string(attachment.TypeDocument):
		blockType = reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_DOCUMENT
	default:
		slog.WarnContext(ctx, "[SaveMessage] Tool result attachment is not an image, video or document; skipping its content block",
			"attachment_id", att.ID, "attachment_type", att.AttachmentType, "message_id", messageID)
		return db.MessageContentBlock{}, false
	}

	attachmentRef := att.ID
	return db.MessageContentBlock{
		ID:        uuid.New().String(),
		MessageID: messageID,
		Position:  position,
		BlockType: blockType,
		Content:   &attachmentRef,
		Version:   ptr.Of(1),
		CreatedAt: timestamp,
		UpdatedAt: timestamp,
	}, true
}

// createSystemContentBlocks creates content blocks for system messages.
func (s *Service) buildSystemContentBlocks(messageID string, opts SaveMessageOpts, timestamp time.Time) []db.MessageContentBlock {
	if opts.Content == "" {
		return nil
	}
	return []db.MessageContentBlock{{
		ID:        uuid.New().String(),
		MessageID: messageID,
		Position:  0,
		BlockType: reliantv1.ContentBlockType_CONTENT_BLOCK_TYPE_TEXT,
		Content:   &opts.Content,
		Version:   ptr.Of(1),
		CreatedAt: timestamp,
		UpdatedAt: timestamp,
	}}
}

// emitChatUpdate emits a chat_update for the frontend.
// buildChatUpdateData renders the chat_update payload for a message.
//
// It takes the blocks it was ASKED to write rather than re-reading them. The
// previous version issued a ListContentBlocks against rows the same
// transaction had just inserted — a round trip whose only possible answer was
// the slice already in hand, paid while holding locks on the hottest write
// path in the system.
//
// ordinal and seq arrive as parameters because they do not exist until the
// write statement allocates them; the caller supplies them from its RETURNING
// values.
func (s *Service) buildChatUpdateData(ctx context.Context, opts SaveMessageOpts, messageID string, blocks []db.MessageContentBlock, ordinal int64, seq int64, contextSequence int, threadTokenCount int, compactionThreshold int, timestamp time.Time) (string, error) {
	blockPtrs := make([]*db.MessageContentBlock, len(blocks))
	for i := range blocks {
		blockPtrs[i] = &blocks[i]
	}

	// One serializer for a block's wire shape, shared with every other path
	// that emits a live message update (core.ContentBlockPayloadsWithToolCalls). This is the
	// PRIMARY live path: when it open-coded its own copy of the loop, a spawn's
	// tool-call block shipped without the child_workflow_id that names the
	// thread it owns, and the spawn's preview had nothing to render for the
	// whole run.
	toolCallsByID := make(map[string]*db.ToolCall)
	if calls, err := s.repo.ListToolCallsByMessageIDs(ctx, []string{messageID}); err != nil {
		slog.WarnContext(ctx, "failed to load tool calls for chat_update", "error", err, "message_id", messageID)
	} else {
		for _, call := range calls {
			toolCallsByID[call.ID] = call
		}
	}
	contentBlocks := core.ContentBlockPayloadsWithToolCalls(blockPtrs, toolCallsByID)
	attachmentIDs := core.AttachmentIDsFromBlocks(blockPtrs)

	// Fetch attachment metadata
	attachments := []map[string]interface{}{}
	if len(attachmentIDs) > 0 {
		attachmentsData, err := s.repo.GetAttachmentsByIDs(ctx, attachmentIDs)
		if err != nil {
			slog.WarnContext(ctx, "Failed to fetch attachments for chat_update", "error", err)
		} else {
			attachmentMap := make(map[string]*db.Attachment)
			for _, att := range attachmentsData {
				attachmentMap[att.ID] = att
			}
			for _, attID := range attachmentIDs {
				if att, found := attachmentMap[attID]; found {
					attachments = append(attachments, map[string]interface{}{
						"id":        att.ID,
						"filename":  att.Filename,
						"size":      att.Size,
						"mime_type": att.MimeType,
						"url":       fmt.Sprintf("/api/attachments/%s", att.ID),
					})
				} else {
					slog.WarnContext(ctx, "attachment not found in database, skipping",
						"attachment_id", attID,
						"message_id", messageID,
					)
				}
			}
		}
	}

	// Build update data
	// seq is the chat-global order the client sorts by. This is the primary
	// live-message path, so omitting it means every message a user sends or
	// receives arrives with seq 0 and sorts to the TOP of the transcript
	// instead of the bottom — delivered, but rendered where nobody looks.
	updateData := db.MessageUpdateData{
		UpdateType:          "message",
		ID:                  messageID,
		Role:                opts.Role,
		Seq:                 seq,
		Ordinal:             ordinal,
		Thread:              opts.Thread,
		ContextSequence:     &contextSequence,
		CreatedAt:           timestamp.Format("2006-01-02T15:04:05.999999999Z07:00"),
		UpdatedAt:           timestamp.Format("2006-01-02T15:04:05.999999999Z07:00"),
		ContentBlocks:       contentBlocks,
		Attachments:         &attachments,
		ThreadTokenCount:    &threadTokenCount,
		CompactionThreshold: &compactionThreshold,
	}

	// Add optional fields
	if opts.DisplayStyle != 0 {
		updateData.DisplayStyle = &opts.DisplayStyle
	}
	if opts.TokenCount > 0 {
		updateData.TokenCount = &opts.TokenCount
	}
	if opts.SenderThreadID != "" {
		title := s.senderTitle(ctx, opts.SenderThreadID)
		updateData.Sender = db.NewMessageSenderPayload(opts.SenderThreadID, title, opts.SenderKind, opts.SenderSubject)
	}
	updateData.AuthorUserID, updateData.AuthorName = authortag.Wire(ptr.StringIfNotEmpty(opts.AuthorUserID), ptr.StringIfNotEmpty(opts.AuthorName))

	updateDataJSON, err := json.Marshal(updateData)
	if err != nil {
		slog.ErrorContext(ctx, "[SaveMessage] Failed to marshal chat_update data",
			"error", err,
			"chat_id", opts.ChatID,
			"message_id", messageID)
		return "", fmt.Errorf("failed to marshal chat_update data: %w", err)
	}

	return string(updateDataJSON), nil
}

func senderKindPtrIfNonZero(k reliantv1.AgentMessageKind) *reliantv1.AgentMessageKind {
	if k == reliantv1.AgentMessageKind_AGENT_MESSAGE_KIND_UNSPECIFIED {
		return nil
	}
	return &k
}

func displayStylePtrIfNonZero(i int32) *reliantv1.DisplayStyle {
	if i == 0 {
		return nil
	}
	value := reliantv1.DisplayStyle(i)
	return &value
}

// senderTitle is the heading for a message from threadID: its title, or the
// run's for another run's untitled main thread. Best-effort: an untitled
// sender degrades a card's heading, never the transcript, so a failed lookup
// is no title rather than an error.
func (s *Service) senderTitle(ctx context.Context, threadID string) *string {
	titles, err := s.senders.SenderTitlesByThreadIDs(ctx, []string{threadID})
	if err != nil {
		return nil
	}
	title, ok := titles[threadID]
	if !ok {
		return nil
	}
	return &title
}

// authorSentAt is opts.SentAt for a message with an author stamp, nil for any
// other: messages.sent_at is set exactly when the row names its author.
func authorSentAt(opts SaveMessageOpts) *time.Time {
	if opts.SentAt == nil || (opts.AuthorUserID == "" && opts.AuthorName == "") {
		return nil
	}
	at := opts.SentAt.UTC()
	return &at
}
