// Copyright (c) 2025 Reliant Labs
package llm

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// StreamStallPhase names where in a response the content-stall guard fired.
// The two phases have different causes, different deadlines and different
// advice for the user, so the error carries which one it was.
type StreamStallPhase string

const (
	// StallAwaitingContent: no content block was open — before the first one,
	// or between two. Keepalives and nothing else here is the credit-exhaustion
	// signature: Anthropic answered 200 and pinged for 28-43 minutes without
	// ever sending message_start (those turns recorded zero prompt tokens).
	StallAwaitingContent StreamStallPhase = "awaiting_content"

	// StallMidBlock: a content block was open and the provider sent only
	// keepalives for longer than the request's whole output budget could take
	// to generate. The model had started; something wedged partway.
	StallMidBlock StreamStallPhase = "mid_block"
)

// StreamStallError is how a stream cut by the content-stall guard fails.
//
// It matches ErrStreamContentStalled under errors.Is, so every existing check
// keeps working, and adds the phase and the deadline that actually applied —
// the mid-block deadline is per-request, so a fixed constant in a message
// would misreport it. The text keeps "timeout" so autoClassify still reads it
// as transient.
type StreamStallError struct {
	Phase   StreamStallPhase
	Timeout time.Duration
}

func (e *StreamStallError) Error() string {
	if e.Phase == StallMidBlock {
		return fmt.Sprintf("llm stream content stall timeout: a content block stayed open for %s with only keepalives", e.Timeout)
	}
	return fmt.Sprintf("llm stream content stall timeout: provider sent only keepalives for %s with no content block open", e.Timeout)
}

// Is makes every stall match ErrStreamContentStalled.
func (e *StreamStallError) Is(target error) bool {
	return target == ErrStreamContentStalled
}

// ErrorClass: a provider that answers and then sends only keepalives with no
// content block open is, as observed, a subscription with no remaining credit
// (see chatmarkers.KindProviderStreamStalled) — the user's to fix, so it logs
// at INFO and never reaches Sentry. A stall mid-block is a provider or model
// taking too long, which says nothing about the user: no opinion.
func (e *StreamStallError) ErrorClass() svcerr.Class {
	if e.Phase == StallMidBlock {
		return svcerr.ClassNone
	}
	return svcerr.ClassUser
}

// DefaultStreamMidBlockStallTimeout caps how long a content block may stay open
// on keepalives alone, and is the deadline when the request's output budget is
// unknown.
//
// The awaiting-content deadline (5m) cannot serve here: it is sized to the time
// before a first token, and a redacted thinking block streams nothing for as
// long as the model thinks. Chat 622675c2's implementer (claude-5.5-sonnet,
// effort high, ~248k-token context) generated 28-38k thinking tokens a turn at
// 122-128 tok/s — 230-301s of pings per turn — so every turn that thought past
// five minutes was cut, and its five retries repeated the same thinking.
const DefaultStreamMidBlockStallTimeout = 30 * time.Minute

// streamMidBlockFloorTokensPerSecond is the slowest generation rate the
// mid-block deadline allows for: a third of the 122-128 tok/s measured above,
// so a provider running at half speed under load is still nowhere near it.
const streamMidBlockFloorTokensPerSecond = 40

// StreamMidBlockStallTimeout returns how long a content block may stay open
// with only keepalives on a request that may generate up to maxOutputTokens
// (0 when unknown).
//
// The bound is the output budget at the floor rate: a block cannot
// legitimately take longer than generating every token the request allows,
// slowly. So a 4k-token title request is cut at the awaiting deadline, a
// 32k-token haiku turn after ~13m, and a 64k+ turn at the 30m cap. Prompt size
// does not enter into it — prefill happens before the block opens, and measured
// it is seconds even at 585k tokens.
func StreamMidBlockStallTimeout(maxOutputTokens int64) time.Duration {
	return midBlockStallTimeout(maxOutputTokens, StreamContentStallTimeout())
}

// midBlockStallTimeout takes the awaiting deadline explicitly so a transport
// whose awaiting deadline is pinned (tests) derives from that, not the
// config. A configured StreamTimeouts.MidBlock
// (RELIANT_LLM_STREAM_MID_BLOCK_STALL_TIMEOUT) pins it for every request,
// overriding the budget-derived value.
func midBlockStallTimeout(maxOutputTokens int64, awaiting time.Duration) time.Duration {
	if t := streamTimeouts.Load(); t != nil && t.MidBlock > 0 {
		return t.MidBlock
	}

	budget := DefaultStreamMidBlockStallTimeout
	if maxOutputTokens > 0 {
		seconds := maxOutputTokens / streamMidBlockFloorTokensPerSecond
		if seconds < int64(DefaultStreamMidBlockStallTimeout/time.Second) {
			budget = time.Duration(seconds) * time.Second
		}
	}
	// A block being open is more evidence of work than no block, never less,
	// so this deadline is never the tighter of the two.
	return max(budget, awaiting)
}

type streamOutputBudgetKey struct{}

// WithStreamOutputBudget records the most tokens the request made with ctx may
// generate — the max_tokens a driver sends — so the transport can size the
// mid-block deadline to it.
func WithStreamOutputBudget(ctx context.Context, maxOutputTokens int64) context.Context {
	return context.WithValue(ctx, streamOutputBudgetKey{}, maxOutputTokens)
}

func streamOutputBudget(ctx context.Context) int64 {
	budget, _ := ctx.Value(streamOutputBudgetKey{}).(int64)
	return budget
}

// StreamLiveness is the transport's report that a stream is mid-block and its
// reader is still pulling keepalives — progress the driver has no event for.
//
// CallLLM's progress guard watches driver events, and a redacted thinking block
// produces none until it ends; without this the guard would cut, at 10 minutes,
// a block the transport still considers healthy. The report is honest about
// what it proves: the transport only sees a Read when the driver's own
// goroutine calls it, so a touch means that goroutine is alive and the provider
// is mid-block. A driver that wedges stops reading and stops touching.
//
// It keeps two signals, because its two readers may trust different things:
//
//   - Touch / Since: a KEEPALIVE inside an open block. The progress guard reads
//     this one. The mid-block deadline bounds it, since a keepalive never
//     resets that deadline.
//   - SawBlockFrame / LastBlockFrame: ANY frame inside an open block. The
//     first-token guard reads this one, and bounds it with its own cap. Nothing
//     in the transport does: a frame that is not a keepalive resets the content
//     deadline, so the progress guard must not wait on this signal, or a block
//     that streams empty deltas for ever would never be cut.
type StreamLiveness struct {
	lastNanos      atomic.Int64
	lastBlockNanos atomic.Int64

	mu        sync.Mutex
	frames    map[string]int
	lastFrame string
}

// NewStreamLiveness returns a liveness record nothing has touched yet.
func NewStreamLiveness() *StreamLiveness {
	return &StreamLiveness{}
}

// Touch records a keepalive read inside an open block now; it is a block frame
// too. Safe on a nil receiver.
func (l *StreamLiveness) Touch() {
	if l != nil {
		l.lastNanos.Store(time.Now().UnixNano())
		l.SawBlockFrame()
	}
}

// SawBlockFrame records that a frame of any kind was read inside an open block
// now. Safe on a nil receiver.
func (l *StreamLiveness) SawBlockFrame() {
	if l != nil {
		l.lastBlockNanos.Store(time.Now().UnixNano())
	}
}

// Since reports how long ago the last touch was, and false if there never was
// one.
func (l *StreamLiveness) Since() (time.Duration, bool) {
	last, ok := l.Last()
	if !ok {
		return 0, false
	}
	return time.Since(last), true
}

// Last reports when the last touch was, and false if there never was one.
// Safe on a nil receiver.
func (l *StreamLiveness) Last() (time.Time, bool) {
	if l == nil {
		return time.Time{}, false
	}
	return fromNanos(l.lastNanos.Load())
}

// LastBlockFrame reports when the last frame inside an open block was read, and
// false if there never was one. Safe on a nil receiver.
func (l *StreamLiveness) LastBlockFrame() (time.Time, bool) {
	if l == nil {
		return time.Time{}, false
	}
	return fromNanos(l.lastBlockNanos.Load())
}

func fromNanos(nanos int64) (time.Time, bool) {
	if nanos == 0 {
		return time.Time{}, false
	}
	return time.Unix(0, nanos), true
}

// A log line names at most this many kinds of frame, each at most this long;
// the rest count as otherFrameKind. The names come off the wire.
const (
	maxFrameKinds    = 16
	maxFrameKindLen  = 48
	otherFrameKind   = "other"
	commentFrameKind = "comment"
)

// countFrame counts one SSE frame by its event name, so a stream cut for
// producing no output can say what it did send. Safe on a nil receiver.
func (l *StreamLiveness) countFrame(kind string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.frames == nil {
		l.frames = make(map[string]int)
	}
	if _, known := l.frames[kind]; len(kind) > maxFrameKindLen || (!known && len(l.frames) >= maxFrameKinds) {
		kind = otherFrameKind
	}
	l.frames[kind]++
	l.lastFrame = kind
}

// Frames lists how many frames of each kind the stream sent, sorted by name
// ("content_block_delta=35 ping=2"), and the kind that came last. Names and
// counts only, never what a frame carried. Safe on a nil receiver.
func (l *StreamLiveness) Frames() (counts, last string) {
	if l == nil {
		return "", ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	kinds := make([]string, 0, len(l.frames))
	for kind, n := range l.frames {
		kinds = append(kinds, fmt.Sprintf("%s=%d", kind, n))
	}
	slices.Sort(kinds)
	return strings.Join(kinds, " "), l.lastFrame
}

type streamLivenessKey struct{}

// WithStreamLiveness attaches l to ctx; the transport touches it for the
// request made with that context.
func WithStreamLiveness(ctx context.Context, l *StreamLiveness) context.Context {
	return context.WithValue(ctx, streamLivenessKey{}, l)
}

// StreamLivenessFrom returns the liveness record attached to ctx, or nil.
func StreamLivenessFrom(ctx context.Context) *StreamLiveness {
	l, _ := ctx.Value(streamLivenessKey{}).(*StreamLiveness)
	return l
}

// streamStallPolicy is one response's content-stall configuration.
type streamStallPolicy struct {
	// awaiting bounds keepalives-only while no content block is open.
	awaiting time.Duration
	// midBlock bounds keepalives-only while a content block is open.
	midBlock time.Duration
	// liveness, when set, is told of every frame, and which were mid-block.
	liveness *StreamLiveness
}

func (p streamStallPolicy) deadline(midBlock bool) time.Duration {
	if midBlock {
		return p.midBlock
	}
	return p.awaiting
}
