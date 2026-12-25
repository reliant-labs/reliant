// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/nats-io/nats.go"
)

// Transparent chunking for BOTH directions of the daemon request/reply paths.
//
// NATS enforces a per-message max_payload (default 1 MB). Daemon command
// replies (fs.search, worktree.git_changes, file reads, ...) routinely exceed
// it, and a user-initiated RPC has no way to "narrow the search" — the
// transport has to make large replies just work. So the bridge splits an
// oversize reply into chunks published to the requester's reply inbox, each
// carrying a small header envelope (correlation id, sequence, total count,
// total size), and the router reassembles them before handing the bytes to
// the caller. Small replies keep the single-message fast path, byte-identical
// to a plain msg.Respond, so a mixed old/new pair degrades to exactly the old
// behavior for anything that fits.
//
// REQUESTS use the same envelope in the other direction. A 2.5 MB generated
// image base64-encodes to ~3.4 MB inside an fs.write_binary_file command, and
// the old preflight simply rejected it with a hint telling the caller to
// "split large payloads into smaller chunks" — except the caller is our own
// tool code, and the transport already knew how to split in the other
// direction. It splits both ways now.
//
// The two directions are NOT symmetric, and the difference is where the
// subtlety lives:
//
//   - A reply goes to a PRIVATE inbox the requester is already subscribed to.
//     Exactly one stream can arrive there, so requestChunked can reassemble
//     inline: read messages in order off its own sync subscription, with the
//     round trip's own timeout bounding the whole thing.
//   - A request goes to a SHARED subject (daemon.command.{user}.{daemon}) that
//     every caller for that daemon publishes to. Streams from concurrent
//     requests interleave arbitrarily, so the receive side cannot read "the
//     next chunk" — it must demultiplex by correlation id across an unknown
//     number of live streams, which means holding partial state, which means
//     that state has to be bounded in both bytes and time or a requester that
//     dies mid-stream leaks memory on the user's own machine forever. That is
//     chunkAssembler below.
//
// Both ends live in our own binaries and deploy together — no cross-version
// protocol negotiation. Policy (e.g. truncating what an LLM sees) lives in
// the layers above; the transport only moves bytes.

// Chunk header keys. Presence of chunkHeaderID on a message marks it as part
// of a chunked stream; its absence means a plain single message. The same
// four keys carry both directions.
const (
	chunkHeaderID    = "Reliant-Chunk-Id"    // correlation token for one reply stream
	chunkHeaderSeq   = "Reliant-Chunk-Seq"   // 0-based chunk index
	chunkHeaderCount = "Reliant-Chunk-Count" // total number of chunks
	chunkHeaderBytes = "Reliant-Chunk-Bytes" // total reassembled payload size
)

// maxChunkedReplyBytes is the hard absolute cap on a chunked reply. It bounds
// requester-side reassembly memory; beyond it the bridge substitutes the
// structured "response too large" error instead of chunking.
const maxChunkedReplyBytes = 64 << 20 // 64 MB

// chunkReassemblyTimeout bounds the wait between consecutive chunks of one
// reply. Chunks are published back-to-back, so a gap this long means the
// publisher died mid-stream — fail instead of waiting out the (possibly
// multi-minute) overall request timeout.
const chunkReassemblyTimeout = 30 * time.Second

// errReplyExceedsAbsoluteCap is returned by publishReply when the reply is
// too large even for chunking. Callers substitute a structured error reply.
var errReplyExceedsAbsoluteCap = errors.New("reply exceeds absolute chunked-reply cap")

// chunkPayloadBudget is the per-chunk payload size for a connection limit:
// max_payload minus headroom for the chunk headers (and any future ones).
func chunkPayloadBudget(maxPayload int64) int {
	budget := maxPayload - natsPayloadHeadroom
	if budget <= 0 {
		budget = maxPayload
	}
	return int(budget)
}

// publishReply publishes data to the reply subject. A payload within the
// connection's max_payload budget goes out as a single plain message —
// byte-identical on the wire to msg.Respond. An oversize payload is split
// into chunk messages that requestWithChunkedReply reassembles. Returns the
// number of messages published (1 == single-message fast path), or
// errReplyExceedsAbsoluteCap when the payload is over maxChunkedReplyBytes.
//
// Every message carries ctx's trace context (injectTraceHeaders), every chunk
// included, so the reply can be linked to the span that produced it however
// it is read. A ctx with no trace adds no headers, and the fast path stays
// byte-identical to msg.Respond.
func publishReply(ctx context.Context, nc *nats.Conn, reply string, data []byte) (int, error) {
	if reply == "" {
		return 0, errors.New("publishReply: empty reply subject")
	}
	maxPayload := nc.MaxPayload()
	if !exceedsNATSPayloadLimit(len(data), maxPayload) {
		return 1, publishTraced(ctx, nc, reply, data)
	}
	if len(data) > maxChunkedReplyBytes {
		return 0, fmt.Errorf("%w: %d bytes > %d", errReplyExceedsAbsoluteCap, len(data), int64(maxChunkedReplyBytes))
	}

	budget := chunkPayloadBudget(maxPayload)
	id := nats.NewInbox() // opaque unique correlation token
	count := (len(data) + budget - 1) / budget
	for seq := 0; seq < count; seq++ {
		start := seq * budget
		end := min(start+budget, len(data))
		m := &nats.Msg{
			Subject: reply,
			Data:    data[start:end],
			Header: nats.Header{
				chunkHeaderID:    []string{id},
				chunkHeaderSeq:   []string{strconv.Itoa(seq)},
				chunkHeaderCount: []string{strconv.Itoa(count)},
				chunkHeaderBytes: []string{strconv.Itoa(len(data))},
			},
		}
		injectTraceHeaders(ctx, m)
		if err := nc.PublishMsg(m); err != nil {
			return seq, fmt.Errorf("publish reply chunk %d/%d: %w", seq+1, count, err)
		}
	}
	return count, nil
}

// requestWithChunkedReply performs a NATS request where EITHER direction may
// be chunked. It is a drop-in replacement for nc.RequestMsg.
//
// Outbound, an oversize request is split by publishChunkedRequest and
// reassembled by the receiver's chunkAssembler; a request that fits goes out
// as one plain message, byte-identical to a bare PublishMsg. Inbound, a plain
// single-message reply (no chunk headers) is returned as-is, preserving
// today's semantics exactly — including nats.ErrTimeout and
// nats.ErrNoResponders (NextMsg translates the server's 503 status) — and a
// chunked reply is reassembled into a single synthesized message.
//
// timeout bounds the wait for the first reply message (like RequestMsg);
// subsequent chunks must each arrive within chunkReassemblyTimeout and before
// the overall deadline. Reassembly is capped at maxChunkedReplyBytes.
func requestWithChunkedReply(nc *nats.Conn, reqMsg *nats.Msg, timeout time.Duration) (*nats.Msg, error) {
	if timeout <= 0 {
		return nil, nats.ErrTimeout
	}

	inbox, err := openReplyInbox(nc, nc.NewRespInbox())
	if err != nil {
		return nil, err
	}
	defer inbox.close()

	reqMsg.Reply = inbox.subject
	if _, err := publishChunkedRequest(nc, reqMsg); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(timeout)
	first, err := inbox.sub.NextMsg(timeout)
	if err != nil {
		return nil, err
	}
	return inbox.reassemble(first, deadline)
}

// replyInbox is the subscription a request's replies arrive on — a private
// inbox, or a tool request's result subject (toolResultSubject) — read one
// complete reply at a time, chunked or not.
type replyInbox struct {
	subject string
	sub     *nats.Subscription
}

// openReplyInbox subscribes to subject. Subscribe BEFORE publishing the
// request, or a fast reply can arrive before anyone is listening.
func openReplyInbox(nc *nats.Conn, subject string) (*replyInbox, error) {
	sub, err := nc.SubscribeSync(subject)
	if err != nil {
		return nil, err
	}
	// A large chunked reply can burst faster than we append; default pending
	// limits (64MB) sit right at the reassembly cap, so lift them — memory is
	// already bounded by maxChunkedReplyBytes in reassemble.
	_ = sub.SetPendingLimits(-1, -1)
	return &replyInbox{subject: subject, sub: sub}, nil
}

func (in *replyInbox) close() { _ = in.sub.Unsubscribe() }

// next returns the next complete reply, waiting until deadline. A deadline
// that passes is nats.ErrTimeout, ctx ending is ctx's error, and the server's
// no-responders status is nats.ErrNoResponders, as with a plain request.
//
// Only the wait for a reply's FIRST message follows ctx. Once a chunked reply
// has started, its remaining chunks are read regardless (each within
// chunkReassemblyTimeout, all before deadline): abandoning one half-read would
// lose the reply, not merely postpone it.
//
// A reply published in another trace than ctx's — a tool result redelivered
// by the gateway a later stream reached — is recorded in ctx's trace, linked
// to its publisher (linkForeignReply).
func (in *replyInbox) next(ctx context.Context, deadline time.Time) (*nats.Msg, error) {
	waitCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	first, err := in.sub.NextMsgWithContext(waitCtx)
	if err != nil {
		// The parent may be canceled just after the inbox deadline fires.
		// Report its error, not the child's stale DeadlineExceeded: callers
		// distinguish cancellation of a probe from their own deadline.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, nats.ErrTimeout
		}
		return nil, err
	}
	msg, err := in.reassemble(first, deadline)
	if err == nil {
		linkForeignReply(ctx, msg, "nats.receive reply")
	}
	return msg, err
}

// reassemble returns first as the whole reply, or, when it opens a chunked
// stream, reads the rest of the stream and returns the joined payload.
func (in *replyInbox) reassemble(first *nats.Msg, deadline time.Time) (*nats.Msg, error) {
	sub := in.sub
	id := first.Header.Get(chunkHeaderID)
	if id == "" {
		// Single-message fast path — the common case.
		return first, nil
	}

	count, err := strconv.Atoi(first.Header.Get(chunkHeaderCount))
	if err != nil || count <= 0 {
		return nil, fmt.Errorf("chunked reply: invalid chunk count %q", first.Header.Get(chunkHeaderCount))
	}
	totalBytes, err := strconv.Atoi(first.Header.Get(chunkHeaderBytes))
	if err != nil || totalBytes < 0 {
		return nil, fmt.Errorf("chunked reply: invalid total size %q", first.Header.Get(chunkHeaderBytes))
	}
	if totalBytes > maxChunkedReplyBytes {
		return nil, fmt.Errorf("chunked reply: declared size %s exceeds the %s reassembly cap",
			formatByteSize(int64(totalBytes)), formatByteSize(maxChunkedReplyBytes))
	}
	if seq := first.Header.Get(chunkHeaderSeq); seq != "0" {
		return nil, fmt.Errorf("chunked reply: stream starts at sequence %q, want 0", seq)
	}

	buf := make([]byte, 0, totalBytes)
	buf = append(buf, first.Data...)
	for seq := 1; seq < count; seq++ {
		wait := min(chunkReassemblyTimeout, time.Until(deadline))
		if wait <= 0 {
			return nil, fmt.Errorf("chunked reply: deadline exceeded after %d/%d chunks: %w", seq, count, nats.ErrTimeout)
		}
		msg, err := sub.NextMsg(wait)
		if err != nil {
			return nil, fmt.Errorf("chunked reply: waiting for chunk %d/%d: %w", seq+1, count, err)
		}
		if got := msg.Header.Get(chunkHeaderID); got != id {
			return nil, fmt.Errorf("chunked reply: interleaved reply stream (chunk id %q, want %q)", got, id)
		}
		if got := msg.Header.Get(chunkHeaderSeq); got != strconv.Itoa(seq) {
			return nil, fmt.Errorf("chunked reply: out-of-order chunk (seq %q, want %d)", got, seq)
		}
		if len(buf)+len(msg.Data) > maxChunkedReplyBytes {
			return nil, fmt.Errorf("chunked reply: reassembled size exceeds the %s cap", formatByteSize(maxChunkedReplyBytes))
		}
		buf = append(buf, msg.Data...)
	}
	if len(buf) != totalBytes {
		return nil, fmt.Errorf("chunked reply: reassembled %d bytes, expected %d", len(buf), totalBytes)
	}
	return &nats.Msg{Subject: first.Subject, Data: buf, Header: traceHeadersOf(first.Header)}, nil
}

// traceHeadersOf is the W3C trace context headers in h, without the chunk
// headers: what a reassembled reply keeps of its first chunk's headers, so its
// reader can still link to the producer. Nil when h carries none.
func traceHeadersOf(h nats.Header) nats.Header {
	var out nats.Header
	for _, key := range []string{"traceparent", "tracestate"} {
		if v := h.Values(key); len(v) > 0 {
			if out == nil {
				out = nats.Header{}
			}
			out[key] = v
		}
	}
	return out
}
