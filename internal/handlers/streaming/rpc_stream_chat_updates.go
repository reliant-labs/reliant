// Copyright (c) 2025 Reliant Labs
package streaming

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/observe"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/messageproto"
	"github.com/reliant-labs/reliant/internal/streaming"
)

// StreamChatUpdates streams one chat's detail events: an initial sync (a
// snapshot, or a replay from the client's cursor), exactly one caught_up, then
// live chat updates and streaming deltas until the client goes away.
//
// It is independent of StreamUserUpdates. A client opens one per open chat and
// cancels it to switch chats, so a switch costs this stream alone — never the
// user stream, its replay, or the user-level events it would have stalled.
func (s *Service) StreamChatUpdates(
	ctx context.Context,
	req *connect.Request[reliantv1.StreamChatUpdatesRequest],
	stream *connect.ServerStream[reliantv1.ChatStreamEvent],
) error {
	// Note: Authentication is handled by the WrapStreamingHandler interceptor
	userID, ok := auth.GetUserIDFromContext(ctx)
	if !ok {
		return svcerr.ErrUnauthenticated
	}

	chatID := req.Msg.GetChatId()
	if chatID == "" {
		return svcerr.InvalidArgument("chat_id is required")
	}
	sinceSeq := req.Msg.GetSinceSeq()

	// The RPC span lasts as long as the chat stays open; the moment the
	// client had its initial sync is the chat_stream.caught_up event on it.
	opened := time.Now()
	rpcSpan := trace.SpanFromContext(ctx)
	rpcSpan.SetAttributes(attribute.String("chat.id", chatID), attribute.Int64("chat.since_seq", sinceSeq))

	// A shared chat's viewers follow it too (authz.WithViewerReads): every
	// frame they get is shaped for a viewer (viewerChatSender).
	ctx = authz.WithViewerReads(ctx)

	// Verify user owns the chat before subscribing. A missing chat and
	// another user's chat are deliberately the same NotFound: the client drops
	// a refused chat instead of retrying it. The identity read here is also
	// the one a snapshot is built from. It is the chats row alone: this read
	// is in front of everything else the open does, and the activity view
	// GetChat reads computes columns (activity, workflow state, working
	// threads) from the chat's messages, workflows and threads that nothing
	// here uses — measured in prod at p99 274ms, max 3.8s.
	var chat *db.ChatRow
	err := traced(ctx, "chat_stream.authorize", func(ctx context.Context) error {
		var err error
		chat, err = s.deps.ChatRows.GetChatRow(ctx, chatID)
		return err
	})
	if err != nil {
		return svcerr.WrapOr(err, svcerr.Internal("failed to get chat"))
	}
	// Decided once, here, and every frame of the stream is shaped from it:
	// a viewer of a shared chat follows it read-only (viewerChatSender: no
	// tool result, no run output, no resolved value) and is not forwarded
	// the owner's user-level updates. The tick below only asks whether the
	// stream may go on (stillReadable); it never reshapes it.
	access, denied := authz.ReadChatAccess(ctx, userID, chat)
	if denied != nil {
		return svcerr.NotFound("chat")
	}
	// A reply or manage member reads what a viewer reads, plus the whole of
	// the questions they may answer (chat-collaboration.md §11.1).
	viewer := access.Viewer()
	var out chatSender = stream
	if viewer {
		out = viewerChatSender{out: stream, member: access.AtLeast(authz.AccessReply)}
	}

	logging.DebugContext(ctx, LOG_PREFIX_STREAM_CHAT+" Opening chat stream",
		"userID", userID, "chatID", shortID(chatID), "sinceSeq", sinceSeq)

	// Subscribe to the streaming hub for ephemeral events (streaming deltas)
	var deltaCh <-chan streaming.StreamingDelta
	if s.deps.Deltas != nil {
		deltaSub := s.deps.Deltas.Subscribe(ctx, chatID)
		defer deltaSub.Unsubscribe()
		deltaCh = deltaSub.Events()
	}

	// Subscribe to persisted chat updates BEFORE the initial sync below.
	// buildChatSnapshot reads its sequence high-water mark first and then
	// does substantially more DB work; an update committed inside that
	// window would be published with no subscriber attached and, since
	// core NATS has no retention, lost from the live stream — while also
	// being absent from the snapshot, whose sequence predates it. That
	// loses the update permanently when it is the last one of a turn,
	// because no later event ever arrives to trip the client's gap
	// detection. Subscribing first makes the two overlap instead; the
	// seq <= lastChatSeq dedup in the main loop drops the redundancy.
	var chatUpdateCh <-chan streaming.UpdateEvent[db.ChatUpdate]
	if s.deps.ChatUpdates != nil {
		chatUpdateSub := s.deps.ChatUpdates.Subscribe(ctx, chatID)
		defer chatUpdateSub.Unsubscribe()
		chatUpdateCh = chatUpdateSub.Events()
	}

	// The user-level updates about this chat that the client's
	// project-scoped user stream drops (see chatFocusFilter). Only a
	// project-scoped client has any.
	focus := newChatFocusFilter(s.deps.TriggerReads, req.Msg.GetProjectId(), chatID)
	if viewer {
		focus = nil // the owner's user-level updates are theirs
	}
	// Each is decided as the user stream decides it (orgGate): an update
	// about a chat of an org the caller may not read is not forwarded.
	updateOrgs := newOrgGate(s.deps.Repo, s.deps.ChatRows, s.deps.Projects, userID, s.unassignedOrgRecheck)
	var userUpdateCh <-chan streaming.UpdateEvent[db.UserUpdate]
	if focus != nil && s.deps.UserUpdates != nil {
		userUpdateSub := s.deps.UserUpdates.Subscribe(ctx, userID)
		defer userUpdateSub.Unsubscribe()
		userUpdateCh = userUpdateSub.Events()
	}
	// A member at reply or manage follows the chat's activity, which is the
	// owner's user-level update about it (member_activity.go). Subscribed
	// before the activity read that follows the initial sync, so no change
	// falls between the two.
	memberFollows := s.followsActivityAsMember(access)
	var memberActivityCh <-chan streaming.UpdateEvent[db.UserUpdate]
	if memberFollows && s.deps.UserUpdates != nil {
		ownerSub := s.deps.UserUpdates.Subscribe(ctx, chat.UserID)
		defer ownerSub.Unsubscribe()
		memberActivityCh = ownerSub.Events()
	}

	opts := chatSyncOptions{
		toolBodies: messageproto.ResolveToolBodyMode(req.Msg.GetToolBodies(), s.deps.Config.GetTranscript().GetToolBodyStubs()),
		skipTotal:  req.Msg.GetSkipTotal(),
		messages:   int(req.Msg.GetSnapshotMessages()),
	}
	lastChatSeq, err := s.sendInitialChatSync(ctx, chat, sinceSeq, opts, out)
	if err != nil {
		return err
	}

	// The initial chat sync is over, whichever path it took — including a
	// replay of nothing, which sent no chat frame. Say so explicitly: the
	// client shows its cached transcript as "syncing" until this arrives,
	// and no other frame can tell it the sync is complete.
	if err := stream.Send(&reliantv1.ChatStreamEvent{
		Event: &reliantv1.ChatStreamEvent_CaughtUp{
			CaughtUp: &reliantv1.ChatCaughtUp{LatestSequence: lastChatSeq},
		},
	}); err != nil {
		return err
	}
	if memberFollows {
		if err := s.sendMemberActivityNow(ctx, chatID, stream); err != nil {
			return err
		}
	}
	rpcSpan.AddEvent("chat_stream.caught_up", trace.WithAttributes(
		attribute.Int64("chat.latest_sequence", lastChatSeq),
		attribute.Int64("chat_stream.initial_sync_ms", time.Since(opened).Milliseconds())))

	// --- Event-driven main loop ---
	// The chat hub is subscribed above, before the initial sync, so live
	// events overlap the replay rather than falling between the two. The
	// seq <= lastChatSeq check below discards the overlap.
	heartbeatTicker := time.NewTicker(s.heartbeatInterval)
	defer heartbeatTicker.Stop()

	// The open's decision is re-asked while the stream lives: a chat of an
	// org is its owner's only while they are a live member of it, and a
	// removal must end a stream opened before it, not just refuse the next
	// open. The row is re-read on every tick, owner and viewer alike: its
	// org changes when the backfill stamps it and when its project moves to
	// another org (control-plane docs/design/org-project-move.md §4.3), and
	// a stream opened through a credential of the old org must not go on
	// passing a stale check. That is one primary-key read per open stream
	// per interval; membership answers are cached (orgs.CacheTTL), so the
	// decision costs no round trip most of the time. A removal ends the
	// stream within orgs.CacheTTL plus this interval, a move within this
	// interval, and a failed check ends it too (authz fails closed).
	reauthorizeTicker := time.NewTicker(s.reauthorizeInterval)
	defer reauthorizeTicker.Stop()

	// The transcript the live frames carried after the initial sync, by
	// block kind, summed over the stream's life and put on the RPC span as
	// it ends (the initial sync's own spans carry theirs).
	// Live frames are always FULL (sendSingleChatUpdate).
	liveSent := messageproto.TranscriptBytes{ToolBodies: reliantv1.ToolBodyMode_TOOL_BODY_MODE_FULL}
	defer func() { rpcSpan.SetAttributes(liveSent.Attributes("transcript.live")...) }()

	for {
		select {
		case <-ctx.Done():
			return nil

		case event := <-chatUpdateCh:
			// Dedup: skip events already sent during the initial sync
			if event.SequenceNumber <= lastChatSeq {
				continue
			}
			lastChatSeq = event.SequenceNumber
			if err := s.sendSingleChatUpdate(event.Payload, lastChatSeq, &liveSent, out); err != nil {
				return err
			}

		case delta, ok := <-deltaCh:
			if !ok {
				// The ephemeral delta hub went away (NATS restart wiped the
				// memory-backed stream, consumer torn down). That is a
				// DEGRADATION of live token streaming, not a reason to end the
				// stream: everything durable — messages, approvals, tool calls,
				// chat state — still arrives over chatUpdateCh from the DB.
				//
				// Returning here used to end the RPC, which the client reads as
				// a disconnect; it reconnects, resubscribes, the hub fails the
				// same way, and the cycle repeats. Measured in dev at ~20
				// reconnects/second for hours, each dragging a full
				// ListChats/GetChat/ListArchivedChats refetch behind it.
				//
				// Drop to a nil channel so this branch is never selected again
				// and the stream stays up on its durable path.
				logging.WarnContext(ctx, LOG_PREFIX_STREAM_CHAT+" Delta hub closed — continuing without live deltas",
					"chatID", shortID(chatID))
				deltaCh = nil
				continue
			}
			batch, open := drainDeltas(delta, deltaCh, viewer)
			if !open {
				deltaCh = nil
			}
			if err := s.sendStreamingDeltas(chatID, batch, lastChatSeq, out); err != nil {
				return err
			}

		case event, ok := <-userUpdateCh:
			if !ok {
				// Losing these degrades a cross-project chat's status and
				// activity to what the client last read, not its transcript:
				// keep the chat stream up.
				userUpdateCh = nil
				continue
			}
			if !focus.matches(ctx, &event.Payload) || !updateOrgs.allows(ctx, &event.Payload) {
				continue
			}
			if err := stream.Send(&reliantv1.ChatStreamEvent{
				Event: &reliantv1.ChatStreamEvent_UserUpdates{
					UserUpdates: &reliantv1.ChatUserUpdates{
						Updates: []*reliantv1.UserUpdateData{s.userUpdateToProto(event.Payload)},
					},
				},
			}); err != nil {
				return err
			}

		case event, ok := <-memberActivityCh:
			if !ok {
				memberActivityCh = nil
				continue
			}
			// Sent around viewerChatSender, which drops every user update:
			// this frame is built for the member from an allow-list.
			if frame, ok := memberActivityFrame(chatID, &event.Payload); ok {
				if err := stream.Send(frame); err != nil {
					return err
				}
			}

		case <-reauthorizeTicker.C:
			// The decision is made on the row as it is now, not the one
			// the stream opened with: the backfill may have stamped its
			// org, its project may have moved to another org, and a
			// viewer's owner (or an admin) may have made it private. Each
			// must end the stream within one interval rather than at the
			// next reconnect.
			refreshed, err := s.recheckChatRow(ctx, userID, chatID)
			if err != nil {
				return err
			}
			chat = refreshed
			if !stillReadable(ctx, userID, chat, access) {
				logging.InfoContext(ctx, LOG_PREFIX_STREAM_CHAT+" Caller may no longer read the chat; ending its stream",
					"userID", userID, "chatID", shortID(chatID))
				return svcerr.NotFound("chat")
			}

		case <-heartbeatTicker.C:
			if err := stream.Send(&reliantv1.ChatStreamEvent{
				Event: &reliantv1.ChatStreamEvent_Heartbeat{
					Heartbeat: &reliantv1.Heartbeat{Timestamp: time.Now().Unix()},
				},
			}); err != nil {
				// A failed send is the client gone or no longer reading; the
				// stream's end is reported once, at the RPC edge, with its
				// code (see sendStreamingDeltas).
				logging.DebugContext(ctx, LOG_PREFIX_STREAM_CHAT+" Failed to send heartbeat", "error", err)
				return err
			}
		}
	}
}

// chatSyncOptions is what the stream's request asks of its initial sync.
type chatSyncOptions struct {
	// toolBodies is how finished tool calls' bodies are sent, resolved
	// against the config's kill switch.
	toolBodies reliantv1.ToolBodyMode
	// skipTotal leaves the snapshot's total 0 instead of counting the chat's
	// messages (StreamChatUpdatesRequest.skip_total).
	skipTotal bool
	// messages is the snapshot window the client asked for
	// (StreamChatUpdatesRequest.snapshot_messages); see window.
	messages int
}

// window is how many main-thread messages the snapshot carries: what the
// client asked for, never more than snapshotMessageLimit, which is also what
// a client that did not ask gets.
func (o chatSyncOptions) window() int {
	if o.messages <= 0 || o.messages > snapshotMessageLimit {
		return snapshotMessageLimit
	}
	return o.messages
}

// sendInitialChatSync sends a snapshot for an initial load (sinceSeq 0),
// otherwise a replay of (sinceSeq, latest] — unless that replay should not be
// attempted (see chatCursorNeedsSnapshot), which also gets a snapshot. It
// returns the chat sequence the sync delivered up to.
func (s *Service) sendInitialChatSync(ctx context.Context, chat *db.ChatRow, sinceSeq int64, opts chatSyncOptions, stream chatSender) (_ int64, err error) {
	chatID := chat.ID
	ctx, span := startSpan(ctx, "chat_stream.initial_sync", attribute.Int64("chat.since_seq", sinceSeq))
	defer func() {
		observe.RecordSpanError(span, err)
		span.End()
	}()

	useSnapshot := sinceSeq == 0
	var chatLatestSeq int64
	if !useSnapshot {
		var err error
		chatLatestSeq, err = s.deps.Repo.GetLatestUpdateSequence(ctx, chatID)
		if err != nil {
			return 0, svcerr.WrapOr(err, svcerr.Internal("failed to read the latest chat update sequence"))
		}
		compactedThrough, err := s.deps.Repo.GetChatCompactedThrough(ctx, chatID)
		if err != nil {
			return 0, svcerr.WrapOr(err, svcerr.Internal("failed to read the chat's compaction watermark"))
		}
		if chatCursorNeedsSnapshot(sinceSeq, chatLatestSeq, compactedThrough) {
			logging.DebugContext(ctx, LOG_PREFIX_STREAM_CHAT+" Cursor not replayable, sending snapshot",
				"chatID", shortID(chatID), "chatSinceSeq", sinceSeq, "chatLatestSeq", chatLatestSeq,
				"chatCompactedThrough", compactedThrough)
			useSnapshot = true
		}
	}

	if useSnapshot {
		span.SetAttributes(attribute.String("chat_stream.sync", "snapshot"))
		// The cursor comes from the snapshot's own high-water mark, not
		// chatLatestSeq above: the snapshot reads it again, later, and
		// anything committed in between is in the snapshot.
		snapshotSeq, err := s.sendChatSnapshot(ctx, chat, opts, stream)
		if err != nil {
			return 0, svcerr.WrapOr(err, svcerr.Internal("failed to send chat snapshot"))
		}
		return snapshotSeq, nil
	}

	span.SetAttributes(attribute.String("chat_stream.sync", "replay"), attribute.Int64("chat.latest_sequence", chatLatestSeq))
	if chatLatestSeq > sinceSeq {
		overtaken, err := s.sendChatUpdateBatches(ctx, chatID, sinceSeq, chatLatestSeq, opts.toolBodies, stream)
		if err != nil {
			return 0, svcerr.WrapOr(err, svcerr.Internal("failed to send chat updates"))
		}
		if overtaken {
			// Compaction passed the replay's position while it read: the
			// batch it would have sent next may be missing rows, and was
			// not sent. A snapshot replaces whatever the replay built.
			span.SetAttributes(attribute.String("chat_stream.sync", "replay+snapshot"))
			snapshotSeq, err := s.sendChatSnapshot(ctx, chat, opts, stream)
			if err != nil {
				return 0, svcerr.WrapOr(err, svcerr.Internal("failed to send chat snapshot"))
			}
			return snapshotSeq, nil
		}
	}
	return chatLatestSeq, nil
}

// chatCursorNeedsSnapshot reports whether a reconnect at chatSinceSeq (> 0)
// should get a fresh snapshot rather than an incremental replay up to
// chatLatestSeq.
//
//   - The gap exceeds maxChatReplayGap: replay would cost more than the
//     snapshot and deliver less useful state. See maxChatReplayGap.
//   - The cursor is AHEAD of the chat: there is nothing to replay from. The
//     cursor belongs to another database, or to a chat whose update log was
//     rebuilt; "replay nothing" sent no chat state at all, leaving the client
//     on its stale cache with no signal that it was wrong.
//   - The cursor is BELOW the chat's compaction watermark: the ledger there
//     keeps only each entity's newest update (store.CompactChatUpdates), so a
//     replay would skip rows — a message update, a tool call's progress —
//     and the client could not tell. A small gap on an idle chat is exactly
//     this case: the cap above does not catch it.
func chatCursorNeedsSnapshot(chatSinceSeq, chatLatestSeq, chatCompactedThrough int64) bool {
	return chatSinceSeq > chatLatestSeq || chatLatestSeq-chatSinceSeq > maxChatReplayGap || chatSinceSeq < chatCompactedThrough
}

// chatUpdateToProto converts a persisted chat update to its wire form.
func chatUpdateToProto(update db.ChatUpdate, toolBodies reliantv1.ToolBodyMode) *reliantv1.ChatUpdateData {
	return &reliantv1.ChatUpdateData{
		UpdateType:     update.UpdateType,
		SequenceNumber: update.SequenceNumber,
		EntityId:       update.EntityID,
		ChatId:         update.ChatID,
		DataJson:       formatChatUpdateDataJSON(update.UpdateType, update.Data, toolBodies),
		CreatedAt:      update.CreatedAt.Format(time.RFC3339Nano),
	}
}

// sendSingleChatUpdate sends a single chat update event received from the
// UpdateHub, counting what it carried into sent.
//
// A live frame is always FULL, whatever mode the stream asked for: it arrives
// one at a time while someone watches, and detailed mode expands an edit's
// diff the moment it lands (dev-docs/design/chat-lazy-tool-bodies.md, owner
// decision 2).
func (s *Service) sendSingleChatUpdate(update db.ChatUpdate, latestSeq int64, sent *messageproto.TranscriptBytes, stream chatSender) error {
	protoUpdate := chatUpdateToProto(update, reliantv1.ToolBodyMode_TOOL_BODY_MODE_FULL)
	sent.AddChatUpdate(protoUpdate.UpdateType, protoUpdate.DataJson)
	event := &reliantv1.ChatStreamEvent{
		Event: &reliantv1.ChatStreamEvent_Updates{
			Updates: &reliantv1.ChatUpdateBatch{
				Updates:        []*reliantv1.ChatUpdateData{protoUpdate},
				LatestSequence: latestSeq,
			},
		},
	}
	if err := stream.Send(event); err != nil {
		// See sendStreamingDeltas: reported once, at the RPC edge.
		logging.Debug(LOG_PREFIX_STREAM_CHAT+" Failed to send chat update", "error", err)
		return err
	}
	return nil
}

// recheckChatRow re-reads an open stream's chat for its periodic access
// re-check. A chat that is gone ends the stream as NotFound, and a read that
// failed while the stream is live ends it as Unavailable (authz fails closed:
// the client reopens, and the open decides). A read that failed because the
// stream's own context ended (the client disconnected, or its deadline
// passed, as the tick fired) is that ending, not a server fault: it returns
// the context's error, which svcerr maps to Canceled or DeadlineExceeded, and
// logs at debug.
func (s *Service) recheckChatRow(ctx context.Context, userID, chatID string) (*db.ChatRow, error) {
	chat, err := s.deps.ChatRows.GetChatRow(ctx, chatID)
	switch {
	case err == nil:
		return chat, nil
	case svcerr.IsNotFound(err):
		return nil, svcerr.NotFound("chat")
	case ctx.Err() != nil:
		logging.DebugContext(ctx, LOG_PREFIX_STREAM_CHAT+" Stream ended during its access re-check",
			"userID", userID, "chatID", shortID(chatID), "error", err)
		return nil, svcerr.Wrap(ctx.Err())
	default:
		logging.WarnContext(ctx, LOG_PREFIX_STREAM_CHAT+" Could not re-read the chat; ending its stream",
			"userID", userID, "chatID", shortID(chatID), "error", err)
		return nil, svcerr.Unavailable("could not re-check access to the chat")
	}
}

// stillReadable is whether an open chat stream may go on: the read decision
// again, on the row as it is now, at no lower a level than the stream opened
// at. It only ever ends a stream; the stream's shape is the one decided at
// its open, so a later answer can never turn a viewer's frames into the
// owner's. A revoke ends it, and so does a demotion (a manage or reply member
// made a viewer, or removed from a chat the org can still view): the client
// reopens into the poorer shape (chat-collaboration.md §11.1). A promotion
// does not: the stream is poorer than allowed until the next open.
func stillReadable(ctx context.Context, userID string, chat *db.ChatRow, opened authz.Access) bool {
	now, denied := authz.ReadChatAccess(ctx, userID, chat)
	return denied == nil && now.AtLeast(opened)
}

// chatSender is where a chat stream's frames go: the stream itself, or, for
// a viewer, viewerChatSender in front of it.
type chatSender interface {
	Send(*reliantv1.ChatStreamEvent) error
}

// viewerChatSender shapes every frame of a viewer's chat stream (control-plane
// docs/design/org-sharing.md §5.1): the snapshot's transcript without tool
// results and its runs without outputs, and each update through
// messageproto.ViewerChatUpdate, the same rule the viewer's reads apply.
// Which streaming deltas reach it is decided before it, in drainDeltas. A
// member's stream (member) is shaped by messageproto.MemberChatUpdate.
type viewerChatSender struct {
	out    chatSender
	member bool
}

func (v viewerChatSender) Send(ev *reliantv1.ChatStreamEvent) error {
	if v.member {
		return v.out.Send(shapeChatEvent(ev, messageproto.MemberChatUpdate))
	}
	return v.out.Send(viewerChatEvent(ev))
}

// viewerChatEvent reshapes ev for a viewer, in place.
func viewerChatEvent(ev *reliantv1.ChatStreamEvent) *reliantv1.ChatStreamEvent {
	return shapeChatEvent(ev, messageproto.ViewerChatUpdate)
}

// shapeChatEvent reshapes ev for someone who is not the chat's owner, in
// place, each update through shape.
func shapeChatEvent(ev *reliantv1.ChatStreamEvent, shape func(reliantv1.ChatUpdateType, string) string) *reliantv1.ChatStreamEvent {
	switch e := ev.GetEvent().(type) {
	case *reliantv1.ChatStreamEvent_Snapshot:
		snap := e.Snapshot
		messageproto.ElideForViewer(snap.GetMessages())
		for _, u := range snap.GetOtherUpdates() {
			u.DataJson = shape(u.GetUpdateType(), u.GetDataJson())
		}
		messageproto.ElideWorkflowStatesForViewer(snap.GetActiveWorkflows())
	case *reliantv1.ChatStreamEvent_Updates:
		for _, u := range e.Updates.GetUpdates() {
			u.DataJson = shape(u.GetUpdateType(), u.GetDataJson())
		}
	case *reliantv1.ChatStreamEvent_UserUpdates:
		// Never sent to a viewer (the focus filter is off); if one were,
		// it is the owner's and carries nothing for them.
		e.UserUpdates.Updates = nil
	}
	return ev
}

// maxDeltaBatch bounds the deltas one frame carries, so a long backlog still
// reaches the client in pieces it can apply as they arrive.
const maxDeltaBatch = 500

// drainDeltas returns first plus every delta already waiting on ch, up to
// maxDeltaBatch, without blocking, with adjacent text of one block merged.
// open is false when ch was closed while draining. For a viewer only the deltas
// of replies declared part of the transcript are kept
// (streaming.TranscriptDeltas), so the batch may be empty; any other reply
// reaches them when it is saved.
//
// A chat open replays the chat's last five minutes of deltas from the
// deltas buffer, and they are all waiting by the time the snapshot has been
// sent. Sent one frame each, an active chat's open was 1,752 frames (prod,
// 2026-11-04) that the client parsed and applied one store update at a time;
// streams that opened in about 0.2s server-side took over 10s to settle in
// the browser. Live streaming is unchanged: a delta that arrives on an idle
// channel goes out alone, at once.
func drainDeltas(first streaming.StreamingDelta, ch <-chan streaming.StreamingDelta, viewer bool) (_ []streaming.StreamingDelta, open bool) {
	batch, open := takeDeltas(first, ch)
	if viewer {
		batch = streaming.TranscriptDeltas(batch)
	}
	return streaming.CoalesceDeltas(batch), open
}

// takeDeltas is first and what ch already holds, up to maxDeltaBatch.
func takeDeltas(first streaming.StreamingDelta, ch <-chan streaming.StreamingDelta) (_ []streaming.StreamingDelta, open bool) {
	batch := []streaming.StreamingDelta{first}
	for len(batch) < maxDeltaBatch {
		select {
		case d, ok := <-ch:
			if !ok {
				return batch, false
			}
			batch = append(batch, d)
		default:
			return batch, true
		}
	}
	return batch, true
}

// sendStreamingDeltas sends ephemeral streaming deltas, in order, as one
// frame.
func (s *Service) sendStreamingDeltas(chatID string, deltas []streaming.StreamingDelta, lastChatSeq int64, stream chatSender) error {
	now := time.Now().Format(time.RFC3339Nano)
	updates := make([]*reliantv1.ChatUpdateData, 0, len(deltas))
	for _, delta := range deltas {
		delta.Transcript = false // the server's own mark
		deltaJSON, err := json.Marshal(delta)
		if err != nil {
			// Don't break the stream for one unencodable delta.
			logging.Error(LOG_PREFIX_STREAM_CHAT+" Failed to marshal streaming delta", "error", err, "chatID", shortID(chatID))
			continue
		}
		updates = append(updates, &reliantv1.ChatUpdateData{
			UpdateType:     reliantv1.ChatUpdateType_CHAT_UPDATE_TYPE_STREAMING_DELTA,
			SequenceNumber: 0, // Ephemeral - no sequence number
			ChatId:         chatID,
			DataJson:       string(deltaJSON),
			CreatedAt:      now,
		})
	}
	if len(updates) == 0 {
		return nil
	}

	event := &reliantv1.ChatStreamEvent{
		Event: &reliantv1.ChatStreamEvent_Updates{
			Updates: &reliantv1.ChatUpdateBatch{
				Updates:        updates,
				LatestSequence: lastChatSeq,
			},
		},
	}
	if err := stream.Send(event); err != nil {
		// A send fails when the client went away or stopped reading (a
		// write deadline on a browser tab that froze: "i/o timeout"). The
		// error ends the stream and the RPC edge logs that once, at the
		// level its code calls for; an ERROR here as well was an issue per
		// stalled tab (prod ebd5bc38).
		logging.Debug(LOG_PREFIX_STREAM_CHAT+" Failed to send streaming delta", "error", err, "chatID", shortID(chatID))
		return err
	}
	return nil
}

// sendChatSnapshot builds and sends the chat's snapshot, returning the chat
// sequence it is current as of.
func (s *Service) sendChatSnapshot(ctx context.Context, chat *db.ChatRow, opts chatSyncOptions, stream chatSender) (int64, error) {
	snapshot, latestSeq, err := s.buildChatSnapshot(ctx, chat, opts)
	if err != nil {
		return 0, err
	}

	event := &reliantv1.ChatStreamEvent{
		Event: &reliantv1.ChatStreamEvent_Snapshot{
			Snapshot: snapshot,
		},
	}
	// Marshalling and writing a snapshot of a long chat is megabytes, and
	// the write waits on the client's flow-control window.
	err = traced(ctx, "chat_stream.send_snapshot", func(ctx context.Context) error {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("chat_snapshot.bytes", proto.Size(event)))
		return stream.Send(event)
	})
	if err != nil {
		return 0, err
	}

	return latestSeq, nil
}

// sendChatUpdateBatches replays the chat updates in (startSeq, latestSeq].
//
// Every batch is verified before it is sent. Compaction raises the chat's
// watermark before it deletes anything under it, and the watermark only
// rises, so a batch read from currentSeq is whole if the watermark, read
// AFTER the batch, is still at or below currentSeq. If it is above, the batch
// may be missing rows: it is not sent, and the replay stops with overtaken
// true (the caller sends a snapshot). If the watermark cannot be read, the
// replay fails without sending the batch, so the client's cursor never passes
// a batch that was not verified and its reconnect resumes safely.
func (s *Service) sendChatUpdateBatches(ctx context.Context, chatID string, startSeq, latestSeq int64, toolBodies reliantv1.ToolBodyMode, stream chatSender) (overtaken bool, err error) {
	ctx, span := startSpan(ctx, "chat_stream.replay", attribute.Int64("chat_stream.replay_from", startSeq), attribute.Int64("chat_stream.replay_to", latestSeq))
	// What the replay sent, by block kind, over all its batches (after the
	// stub policy).
	sent := messageproto.TranscriptBytes{ToolBodies: toolBodies}
	defer func() {
		span.SetAttributes(sent.Attributes("transcript")...)
		span.SetAttributes(attribute.Bool("chat_stream.replay_overtaken", overtaken))
		observe.RecordSpanError(span, err)
		span.End()
	}()
	currentSeq := startSeq

	for currentSeq < latestSeq {
		updates, err := s.deps.Repo.GetUpdatesSince(ctx, chatID, currentSeq, chatReplayBatchSize)
		if err != nil {
			return false, err
		}

		if len(updates) == 0 {
			break
		}
		compactedThrough, err := s.deps.Repo.GetChatCompactedThrough(ctx, chatID)
		if err != nil {
			return false, fmt.Errorf("verify replay batch against the compaction watermark: %w", err)
		}
		if compactedThrough > currentSeq {
			return true, nil
		}

		protoUpdates := make([]*reliantv1.ChatUpdateData, 0, len(updates))
		maxSeq := currentSeq
		for _, update := range updates {
			if update.SequenceNumber > maxSeq {
				maxSeq = update.SequenceNumber
			}
			protoUpdate := chatUpdateToProto(update, toolBodies)
			sent.AddChatUpdate(protoUpdate.UpdateType, protoUpdate.DataJson)
			protoUpdates = append(protoUpdates, protoUpdate)
		}

		event := &reliantv1.ChatStreamEvent{
			Event: &reliantv1.ChatStreamEvent_Updates{
				Updates: &reliantv1.ChatUpdateBatch{
					Updates:        protoUpdates,
					LatestSequence: maxSeq,
				},
			},
		}
		if err := stream.Send(event); err != nil {
			return false, err
		}

		currentSeq = maxSeq
	}

	return false, nil
}

// chatFocusFilter picks the user-level updates a chat stream forwards: those
// about its chat, or about a chat its chat started through agent.start_run,
// that the client's project-scoped user stream drops.
//
// The client's focus is the chat it has open, whichever project that chat is
// in. A deep link or notification can open a chat outside the project the
// client last selected; without these, that chat's status, activity and run
// state were all dropped, and so were the chats an agent started from it,
// because all of them are project-filtered user updates.
//
// The user stream used to exempt its subscribed chat from the project filter.
// Now that it has no subscribed chat, the chat stream carries exactly the
// complement: an update the user stream delivers (userUpdateMatchesProject) is
// never forwarded here, so no update reaches the client twice.
type chatFocusFilter struct {
	projectID string
	chatID    string
	// parentOf returns the chat that started chatID through agent.start_run,
	// or "" when chatID was not started that way. A non-nil error means the
	// answer is unknown, not "none".
	parentOf func(ctx context.Context, chatID string) (string, error)
	// childOfFocus memoizes parentOf(chat) == chatID per chat.
	childOfFocus map[string]bool
}

// newChatFocusFilter returns nil when the client's user stream is not
// project-scoped: it then receives every update itself, and the chat stream
// has nothing to add.
func newChatFocusFilter(repo TriggerReads, projectID, chatID string) *chatFocusFilter {
	if projectID == "" {
		return nil
	}
	f := &chatFocusFilter{projectID: projectID, chatID: chatID, childOfFocus: map[string]bool{}}
	if repo != nil {
		f.parentOf = func(ctx context.Context, chatID string) (string, error) {
			ev, err := repo.GetTriggerEventByChat(ctx, core.TriggerEventKindAgentStartRun, chatID)
			if errors.Is(err, core.ErrTriggerEventNotFound) {
				return "", nil
			}
			if err != nil {
				return "", err
			}
			parent, _ := ev.Payload["parent_chat_id"].(string)
			return parent, nil
		}
	}
	return f
}

// matches reports whether the chat stream should forward the update. A
// stream is used by one goroutine, so the memo needs no lock.
func (f *chatFocusFilter) matches(ctx context.Context, update *db.UserUpdate) bool {
	if userUpdateMatchesProject(update, f.projectID) {
		return false // the user stream delivers it
	}
	chatID := userUpdateChatID(update)
	if chatID == "" {
		return false
	}
	if chatID == f.chatID {
		return true
	}
	if f.parentOf == nil {
		return false
	}
	child, ok := f.childOfFocus[chatID]
	if !ok {
		parent, err := f.parentOf(ctx, chatID)
		if err != nil {
			// Unknown: drop this update, ask again for the next one.
			return false
		}
		child = parent == f.chatID
		f.childOfFocus[chatID] = child
	}
	return child
}

// userUpdateChatID is the chat a chat-scoped update is about, or "".
func userUpdateChatID(update *db.UserUpdate) string {
	if update.ChatID != nil {
		return *update.ChatID
	}
	if update.EntityType == db.EntityTypeChat {
		return update.EntityID
	}
	return ""
}

// shortID is an id prefix for log lines, safe for ids shorter than eight.
func shortID(id string) string {
	return id[:min(8, len(id))]
}
