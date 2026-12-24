// Copyright (c) 2025 Reliant Labs
package toolexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"strings"
	"sync"
	"time"

	"github.com/reliant-labs/forge/pkg/observe/natsotel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/daemonpolicy"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/observability"
)

// NATSToolBridge subscribes to per-daemon NATS subjects when a daemon connects
// and unsubscribes when it disconnects. It forwards messages to the local
// DaemonConnectionManager (ToolsDaemonService) that holds daemon gRPC streams.
// This runs on the daemon-gateway in distributed mode.
type NATSToolBridge struct {
	nc  *nats.Conn
	js  jetstream.JetStream
	mgr DaemonConnectionManager // The local ToolsDaemonService

	// Per-daemon NATS subscriptions, keyed by daemonKey(userID, daemonID) so
	// one user's connect/disconnect can never tear down another user's.
	daemonSubs map[string][]*nats.Subscription
	subsMu     sync.Mutex

	// Per-daemon cancel functions for output-forwarder goroutines, keyed by daemonKey.
	daemonCancels map[string]context.CancelFunc
	// Per-daemon pending-command pollers, held apart from daemonCancels so a
	// drain can stop one while the forwarders run on. Keyed by daemonKey;
	// guarded by cancelsMu. See pendingPoller.
	pollers   map[string]*pendingPoller
	cancelsMu sync.Mutex

	// excused counts, per queued pending command, the deliveries that failed
	// through no fault of the command (see excuseDelivery). Lazily made;
	// guarded by excusedMu.
	excused   map[uint64]uint64
	excusedMu sync.Mutex

	// ctx and cancel control the lifetime of the entire bridge.
	ctx    context.Context
	cancel context.CancelFunc
	// wg counts the bridge's goroutines; Close waits for them. Every Add
	// goes through goTracked, under trackMu, so none can race Close's Wait:
	// a subscription callback still running when Close begins (nats.go
	// delivers on its own goroutines, and Close unsubscribes only after
	// waiting) would otherwise Add to a WaitGroup that is being waited on.
	wg      sync.WaitGroup
	trackMu sync.RWMutex
	closed  bool // guarded by trackMu

	// inFlight bounds the number of concurrently-handled request/reply
	// messages. See handleAsync.
	inFlight chan struct{}
	// daemonInFlight counts each machine's share of inFlight, by daemonKey,
	// bounded by maxInFlightPerDaemon. Guarded by daemonInFlightMu.
	daemonInFlight   map[string]int
	daemonInFlightMu sync.Mutex

	// requestChunks reassembles oversize REQUESTS arriving on the shared
	// per-daemon subjects. One assembler for the whole bridge, not one per
	// subscription: the budgets it enforces (maxChunkAssemblyBytes,
	// maxInFlightChunkAssemblies) are meant to bound this PROCESS's memory,
	// and a per-subscription assembler would multiply them by the number of
	// connected daemons. Chunk ids are globally unique inboxes, so sharing
	// one map across subjects cannot collide.
	requestChunks *chunkAssembler

	// localModelInFlight bounds concurrent relayed local-model requests,
	// separately from inFlight so long generations cannot starve tool calls.
	// localModelRelays tracks them by request id (see localmodel_bridge.go).
	localModelInFlight chan struct{}
	localModelMu       sync.Mutex
	localModelRelays   map[string]*localModelRelayState
}

// maxInFlightRequests bounds concurrent request/reply handlers across all
// daemons on this pod. Each slot costs one goroutine parked on a channel
// receive, so this is generous — it exists to stop a runaway agent loop from
// spawning unbounded goroutines, not to pace normal traffic.
//
// A tool call holds its slot for as long as the tool runs (a shell_wait, a
// build: minutes), so real traffic is not small: in prod in December 2026 one
// replica averaged 200 requests in flight over a minute, and one machine 134.
// At 512 the budget ran out on 2026-12-13, when a stream that had gone silent,
// still held here while its daemon reconnected elsewhere, parked 465 of one
// worktree sweep's requests in 22s and every machine on the replica was
// refused for 30s.
const maxInFlightRequests = 2048

// maxInFlightPerDaemon bounds one machine's share of maxInFlightRequests, so a
// machine whose requests stop completing is refused on its own instead of
// crowding out every other machine on the replica. A quarter of the budget is
// several times the busiest machine seen (above).
const maxInFlightPerDaemon = maxInFlightRequests / 4

// NewNATSToolBridge creates a new bridge.
func NewNATSToolBridge(nc *nats.Conn, js jetstream.JetStream, mgr DaemonConnectionManager) *NATSToolBridge {
	ctx, cancel := context.WithCancel(context.Background())
	return &NATSToolBridge{
		nc:             nc,
		js:             js,
		mgr:            mgr,
		daemonSubs:     make(map[string][]*nats.Subscription),
		daemonCancels:  make(map[string]context.CancelFunc),
		pollers:        make(map[string]*pendingPoller),
		ctx:            ctx,
		cancel:         cancel,
		inFlight:       make(chan struct{}, maxInFlightRequests),
		daemonInFlight: make(map[string]int),
		requestChunks:  newChunkAssembler(),

		localModelInFlight: make(chan struct{}, maxInFlightLocalModelRequests),
		localModelRelays:   make(map[string]*localModelRelayState),
	}
}

// Start logs startup. Subscriptions are created lazily via OnDaemonConnected.
func (b *NATSToolBridge) Start() error {
	logging.Info("[NATSToolBridge] Started — subscriptions will be created per-daemon on connect")
	return nil
}

// handleAsync runs fn on its own goroutine so the NATS subscription callback
// can return immediately.
//
// nats.go delivers messages for a subscription to its callback ONE AT A TIME,
// in order. Any request/reply handler that waits on the daemon round-trip
// inline therefore blocks every other message on the same subject for the full
// duration of that tool call — and the subject is per-{user,daemon}, so a
// single `go test` stalled every other chat sharing the daemon behind it. A
// 3ms `sed` was observed taking 209s, completing 12ms after the slow neighbour
// ahead of it released the callback.
//
// The reply is published from the goroutine; msg.Respond is just a publish to
// msg.Reply, so it is safe off-callback.
//
// If the in-flight budget is exhausted, fail the request immediately rather
// than blocking the callback — blocking here would reintroduce exactly the
// head-of-line stall this exists to prevent. onOverload should send whatever
// error shape the caller's subject expects, with the reason it is given:
// nothing ran, and the requester may send it again.
//
// daemon is the daemonKey of the machine the request is for. One machine
// holds at most maxInFlightPerDaemon of the budget, so a single daemon's
// requests piling up (a stream that stopped answering, a client flooding its
// subject) are refused on their own and never crowd out every other machine
// on this replica.
func (b *NATSToolBridge) handleAsync(daemon, subject string, msg *nats.Msg, onOverload func(reason string), fn func()) {
	if !b.admitDaemon(daemon) {
		logging.Warn("[NATSToolBridge] One machine's in-flight request share exhausted, rejecting",
			"subject", subject, "limit", maxInFlightPerDaemon)
		onOverload(fmt.Sprintf("this machine already has %d requests in flight through its gateway; nothing ran, retry in a few seconds", maxInFlightPerDaemon))
		return
	}
	select {
	case b.inFlight <- struct{}{}:
	default:
		b.releaseDaemon(daemon)
		logging.Error("[NATSToolBridge] In-flight request budget exhausted, rejecting",
			"subject", subject, "limit", maxInFlightRequests)
		onOverload(fmt.Sprintf("the daemon gateway already has %d requests in flight; nothing ran, retry in a few seconds", maxInFlightRequests))
		return
	}

	if !b.goTracked(func() {
		defer b.releaseDaemon(daemon)
		defer func() { <-b.inFlight }()
		defer func() {
			// A panic here would otherwise take down the whole gateway
			// process, since this no longer runs on nats.go's callback
			// goroutine. The caller is left to time out.
			if r := recover(); r != nil {
				logging.Error("[NATSToolBridge] Panic in async handler",
					"subject", subject, "panic", r)
			}
		}()
		fn()
	}) {
		<-b.inFlight // the bridge is closing; the caller is left to time out
		b.releaseDaemon(daemon)
	}
}

// admitDaemon takes one of daemon's maxInFlightPerDaemon slots, reporting
// false when it holds them all.
func (b *NATSToolBridge) admitDaemon(daemon string) bool {
	b.daemonInFlightMu.Lock()
	defer b.daemonInFlightMu.Unlock()
	if b.daemonInFlight[daemon] >= maxInFlightPerDaemon {
		return false
	}
	b.daemonInFlight[daemon]++
	return true
}

// releaseDaemon returns a slot admitDaemon took. A machine with none left in
// flight leaves the map, so it holds only machines with work in flight.
func (b *NATSToolBridge) releaseDaemon(daemon string) {
	b.daemonInFlightMu.Lock()
	defer b.daemonInFlightMu.Unlock()
	if n := b.daemonInFlight[daemon]; n > 1 {
		b.daemonInFlight[daemon] = n - 1
	} else {
		delete(b.daemonInFlight, daemon)
	}
}

// goTracked runs fn on a goroutine Close waits for, and reports false — fn
// not run — once Close has begun.
func (b *NATSToolBridge) goTracked(fn func()) bool {
	b.trackMu.RLock()
	defer b.trackMu.RUnlock()
	if b.closed {
		return false
	}
	b.wg.Add(1)
	go func() {
		defer b.wg.Done()
		fn()
	}()
	return true
}

// assembleRequest feeds a received message through the request-chunk
// assembler. It returns the message to handle and true when a complete request
// is available — immediately for the single-message fast path (which is the
// overwhelming majority and costs one map-free header lookup), or once the
// final chunk of a chunked stream lands.
//
// It returns false when more chunks are expected, and also when the stream is
// unusable: in that case onError is called with a caller-facing message so the
// subject's own error-envelope shape can be published, since a requester
// blocked on its inbox has no other way to learn the request died.
func (b *NATSToolBridge) assembleRequest(subject string, msg *nats.Msg, onError func(errMsg string)) (*nats.Msg, bool) {
	full, done, err := b.requestChunks.accept(msg)
	if err != nil {
		logging.Error("[NATSToolBridge] Failed to reassemble chunked request",
			"subject", subject, "error", err)
		observability.NATSErrorsTotal.WithLabelValues(subject, "chunk_reassembly").Inc()
		onError(err.Error())
		return nil, false
	}
	if !done {
		return nil, false
	}
	if full != msg {
		logging.Debug("[NATSToolBridge] Reassembled chunked request",
			"subject", subject, "requestBytes", len(full.Data))
	}
	return full, true
}

// chunkedRequestSub lifts the default pending limits on a subscription that
// may receive chunked requests. nats.go's defaults (512K messages / 64MB)
// would drop chunks — and therefore fail the whole request — when a multi-MB
// stream arrives faster than the callback drains it. Memory stays bounded by
// the assembler's own budgets, which is where that decision belongs. Passes
// the (sub, err) pair straight through so it composes with addSub.
func chunkedRequestSub(sub *nats.Subscription, err error) (*nats.Subscription, error) {
	if err == nil && sub != nil {
		_ = sub.SetPendingLimits(-1, -1)
	}
	return sub, err
}

// daemonKey scopes bridge bookkeeping to the owning user. A NUL separator
// cannot appear in either id, so distinct pairs never collide.
func daemonKey(userID, daemonID string) string {
	return userID + "\x00" + daemonID
}

// OnDaemonConnected implements DaemonConnectionListener. It creates per-daemon
// NATS subscriptions for all 11 subjects that the bridge handles.
func (b *NATSToolBridge) OnDaemonConnected(userID, daemonID string) {
	// First, tear down any leftover subscriptions (e.g. reconnecting daemon).
	b.OnDaemonDisconnected(userID, daemonID)

	// Create a per-daemon context for output forwarder goroutines.
	daemonCtx, daemonCancel := context.WithCancel(b.ctx)
	b.cancelsMu.Lock()
	b.daemonCancels[daemonKey(userID, daemonID)] = daemonCancel
	b.cancelsMu.Unlock()

	var subs []*nats.Subscription

	// Helper to collect subscriptions and log errors.
	addSub := func(sub *nats.Subscription, err error) {
		if err != nil {
			logging.Error("[NATSToolBridge] Failed to subscribe", "userID", userID, "error", err)
			return
		}
		subs = append(subs, sub)
	}

	// -----------------------------------------------------------------------
	// Fire-and-forget subjects (plain Subscribe — only this pod has the connection)
	// -----------------------------------------------------------------------

	// 1. tools.request.{userID}.{daemonID}
	addSub(b.nc.Subscribe(daemonSubject(toolRequestSubject, userID, daemonID), func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.tools.request")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("tools.request").Inc()

		var request ToolExecutionRequest
		if err := json.Unmarshal(msg.Data, &request); err != nil {
			logging.Error("[NATSToolBridge] Failed to unmarshal tool request", "error", err)
			return
		}

		if err := b.mgr.SendToolRequest(ctx, userID, daemonID, &request); err != nil {
			observability.ToolExecutionErrorsTotal.WithLabelValues("forward_request").Inc()
			logging.Warn("[NATSToolBridge] Failed to forward tool request", "error", err, "userID", userID)
		}
	}))

	// 2. tools.cancel.{userID}.{daemonID}
	addSub(b.nc.Subscribe(daemonSubject(toolCancelSubject, userID, daemonID), func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.tools.cancel")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("tools.cancel").Inc()

		var cancel struct {
			RequestID string `json:"request_id"`
			Reason    string `json:"reason"`
		}
		if err := json.Unmarshal(msg.Data, &cancel); err != nil {
			logging.Error("[NATSToolBridge] Failed to unmarshal cancel request", "error", err)
			return
		}

		if err := b.mgr.SendToolExecutionCancel(ctx, userID, daemonID, cancel.RequestID, cancel.Reason); err != nil {
			observability.ToolExecutionErrorsTotal.WithLabelValues("forward_cancel").Inc()
			logging.Warn("[NATSToolBridge] Failed to forward cancel", "error", err, "userID", userID, "requestID", cancel.RequestID)
		}
	}))

	// 2b. tools.background.{userID}.{daemonID}
	addSub(b.nc.Subscribe(daemonSubject(toolBackgroundSubj, userID, daemonID), func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.tools.background")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("tools.background").Inc()

		var bg struct {
			RequestID  string `json:"request_id"`
			ToolCallID string `json:"tool_call_id"`
		}
		if err := json.Unmarshal(msg.Data, &bg); err != nil {
			logging.Error("[NATSToolBridge] Failed to unmarshal background request", "error", err)
			return
		}

		if err := b.mgr.SendToolExecutionBackground(ctx, userID, daemonID, bg.RequestID, bg.ToolCallID); err != nil {
			observability.ToolExecutionErrorsTotal.WithLabelValues("forward_background").Inc()
			logging.Warn("[NATSToolBridge] Failed to forward background", "error", err, "userID", userID, "requestID", bg.RequestID)
		}
	}))

	// 3. daemon.config.load.{userID}.{daemonID}
	addSub(b.nc.Subscribe(daemonSubject(configLoadSubject, userID, daemonID), func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.daemon.config.load")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("daemon.config.load").Inc()

		var req struct {
			ProjectPath string `json:"project_path"`
			RequestID   string `json:"request_id"`
		}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			logging.Error("[NATSToolBridge] Failed to unmarshal config load request", "error", err)
			return
		}

		if err := b.mgr.SendLoadProjectConfigs(ctx, userID, daemonID, req.ProjectPath, req.RequestID); err != nil {
			observability.ToolExecutionErrorsTotal.WithLabelValues("forward_config_load").Inc()
			logging.Warn("[NATSToolBridge] Failed to forward config load", "error", err, "userID", userID)
		}
	}))

	// 4. daemon.config.watch.{userID}.{daemonID}
	addSub(b.nc.Subscribe(daemonSubject(configWatchSubject, userID, daemonID), func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.daemon.config.watch")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("daemon.config.watch").Inc()

		var req struct {
			ProjectPath    string `json:"project_path"`
			IncludeInitial bool   `json:"include_initial"`
		}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			logging.Error("[NATSToolBridge] Failed to unmarshal config watch request", "error", err)
			return
		}

		if err := b.mgr.SendWatchProjectConfigs(ctx, userID, daemonID, req.ProjectPath, req.IncludeInitial); err != nil {
			observability.ToolExecutionErrorsTotal.WithLabelValues("forward_config_watch").Inc()
			logging.Warn("[NATSToolBridge] Failed to forward config watch", "error", err, "userID", userID)
		}
	}))

	// 5. daemon.terminal.input.{userID}.{daemonID}.> (wildcard on sessionID)
	addSub(b.nc.Subscribe(daemonSubject(terminalInputSubject, userID, daemonID)+".>", func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.daemon.terminal.input")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("daemon.terminal.input").Inc()

		// Subject: daemon.terminal.input.{userID}.{daemonID}.{sessionID}
		parts := strings.SplitN(msg.Subject, ".", 6)
		if len(parts) < 6 {
			logging.Warn("[NATSToolBridge] Invalid terminal input subject", "subject", msg.Subject)
			return
		}
		sessionID := parts[5]

		var req struct {
			Data []byte `json:"data"`
		}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			logging.Error("[NATSToolBridge] Failed to unmarshal terminal input", "error", err)
			return
		}

		if err := b.sendTerminalInput(ctx, userID, daemonID, sessionID, req.Data); err != nil {
			logging.Warn("[NATSToolBridge] Failed to forward terminal input", "error", err, "userID", userID, "sessionID", sessionID)
		}
	}))

	// 6. daemon.terminal.resize.{userID}.{daemonID}.> (wildcard on sessionID)
	addSub(b.nc.Subscribe(daemonSubject(terminalResizeSubject, userID, daemonID)+".>", func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.daemon.terminal.resize")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("daemon.terminal.resize").Inc()

		// Subject: daemon.terminal.resize.{userID}.{daemonID}.{sessionID}
		parts := strings.SplitN(msg.Subject, ".", 6)
		if len(parts) < 6 {
			logging.Warn("[NATSToolBridge] Invalid terminal resize subject", "subject", msg.Subject)
			return
		}
		sessionID := parts[5]

		var req struct {
			Cols uint32 `json:"cols"`
			Rows uint32 `json:"rows"`
		}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			logging.Error("[NATSToolBridge] Failed to unmarshal terminal resize", "error", err)
			return
		}

		if err := b.sendTerminalResize(ctx, userID, daemonID, sessionID, req.Cols, req.Rows); err != nil {
			logging.Warn("[NATSToolBridge] Failed to forward terminal resize", "error", err, "userID", userID, "sessionID", sessionID)
		}
	}))

	// 7. daemon.process.subscribe.{userID}.{daemonID}
	addSub(b.nc.Subscribe(daemonSubject(processOutputSubscribeSubject, userID, daemonID), func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.daemon.process.subscribe")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("daemon.process.subscribe").Inc()

		var req struct {
			ProcessID string `json:"process_id"`
			NewOnly   bool   `json:"new_only"`
		}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			logging.Error("[NATSToolBridge] Failed to unmarshal process subscribe request", "error", err)
			return
		}

		b.startProcessOutputForwarder(daemonCtx, ctx, userID, daemonID, req.ProcessID, req.NewOnly)
	}))

	// 7b. daemon.terminal.subscribe.{userID}.{daemonID}.{sessionID}
	// A terminal-output-subscribe request from a remote subscriber
	// (NATSDaemonRouter). This starts the terminal output forwarder, which in
	// turn sends the terminal-output-subscribe message down to the daemon and
	// starts its PTY pump. Mirrors the process-output subscribe handler above.
	//
	// A request that names a reply subject is told whether the session is now
	// being forwarded (terminalSubscribeAck).
	forwarders := newTerminalForwarders()
	addSub(b.nc.Subscribe(daemonSubject(terminalSubscribeSubject, userID, daemonID)+".*", func(msg *nats.Msg) {
		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.daemon.terminal.subscribe")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("daemon.terminal.subscribe").Inc()

		// Subject: daemon.terminal.subscribe.{userID}.{daemonID}.{sessionID}
		parts := strings.SplitN(msg.Subject, ".", 6)
		if len(parts) < 6 {
			logging.Warn("[NATSToolBridge] Invalid terminal subscribe subject", "subject", msg.Subject)
			return
		}
		sessionID := parts[5]

		err := b.startTerminalOutputForwarder(daemonCtx, ctx, forwarders, userID, daemonID, sessionID)
		if msg.Reply == "" {
			return
		}
		var ack terminalSubscribeAck
		if err != nil {
			ack.Error = err.Error()
		}
		data, _ := json.Marshal(ack)
		_ = msg.Respond(data)
	}))

	// -----------------------------------------------------------------------
	// Request-reply subjects (plain Subscribe — only this pod responds)
	// -----------------------------------------------------------------------

	// 8. tools.online.{userID}.{daemonID}
	addSub(b.nc.Subscribe(daemonSubject(toolOnlineSubject, userID, daemonID), func(msg *nats.Msg) {
		_, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.tools.online")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("tools.online").Inc()

		// Connected, but draining for a restart: say until when, so a
		// waiting tool call waits that long (daemon_upgrade.go).
		if up, ok := b.mgr.(DaemonUpgradeReporter); ok {
			if until, updating := up.DaemonUpdatingUntil(userID, daemonID); updating {
				_ = msg.Respond(EncodeOnlineReplyUpdating(until))
				return
			}
		}
		_ = msg.Respond([]byte("true"))
	}))

	// 9. daemon.process.kill.{userID}.{daemonID}
	addSub(b.nc.Subscribe(daemonSubject(daemonKillSubject, userID, daemonID), func(msg *nats.Msg) {
		_, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.daemon.process.kill")
		defer span.End()
		observability.NATSReceiveTotal.WithLabelValues("daemon.process.kill").Inc()

		var req struct {
			ProcessID string `json:"process_id"`
		}
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			_ = msg.Respond([]byte(`{"error":"invalid payload"}`))
			return
		}

		if err := b.mgr.SendKillProcess(userID, daemonID, req.ProcessID); err != nil {
			resp, _ := json.Marshal(map[string]string{"error": err.Error()})
			_ = msg.Respond(resp)
			return
		}
		_ = msg.Respond([]byte(`{"ok":true}`))
	}))

	// 10. daemon.command.{userID}.{daemonID}
	addSub(chunkedRequestSub(b.nc.Subscribe(daemonSubject(daemonCommandSubject, userID, daemonID), func(chunk *nats.Msg) {
		// Requests may arrive chunked (an fs.write_binary_file carrying a
		// multi-MB image). Reassemble before doing anything else; a request
		// that fits is returned untouched by the first call.
		msg, ok := b.assembleRequest("daemon.command", chunk, func(errMsg string) {
			errResp, _ := json.Marshal(map[string]interface{}{
				"success": false, "error_message": errMsg, "error_code": ErrorCodeDaemonRoundTrip,
			})
			_ = chunk.Respond(errResp)
		})
		if !ok {
			return
		}

		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.daemon.command")
		observability.NATSReceiveTotal.WithLabelValues("daemon.command").Inc()

		var req daemonCommandWire
		if err := json.Unmarshal(msg.Data, &req); err != nil {
			span.End()
			// Self-describing, because this is where a reassembled request
			// surfaces as garbage. A bare "invalid payload" cannot distinguish
			// a malformed command from a chunked stream that reassembled to the
			// wrong bytes, and the envelope is far too large to log — so report
			// the size and the framing, which is what tells the two apart.
			opens, closes := payloadFraming(msg.Data)
			logging.Error("[NATSToolBridge] daemon.command payload did not parse",
				"requestBytes", len(msg.Data), "error", err,
				"jsonOpens", opens, "jsonCloses", closes)
			errResp, _ := json.Marshal(map[string]any{
				"success": false,
				"error_message": fmt.Sprintf("invalid payload (%d bytes): %v",
					len(msg.Data), err),
			})
			_ = msg.Respond(errResp)
			return
		}

		// Off the callback goroutine: SendDaemonCommand blocks on the daemon
		// round-trip. See handleAsync.
		b.handleAsync(daemonKey(userID, daemonID), "daemon.command", msg, func(reason string) {
			span.End()
			errResp, _ := json.Marshal(map[string]any{
				"success":       false,
				"error_message": "daemon gateway overloaded: " + reason,
				"error_code":    ErrorCodeDaemonRoundTrip,
			})
			_ = msg.Respond(errResp)
		}, func() {
			defer span.End()
			b.respondDaemonCommand(ctx, msg, userID, daemonID, &req)
		})
	})))

	// 11. tools.request.sync.{userID}.{daemonID}
	addSub(chunkedRequestSub(b.nc.Subscribe(daemonSubject(toolRequestSyncSubject, userID, daemonID), func(chunk *nats.Msg) {
		msg, ok := b.assembleRequest("tools.request.sync", chunk, func(errMsg string) {
			errResp, _ := json.Marshal(&ToolExecutionResponse{
				Success:      false,
				IsError:      true,
				Content:      errMsg,
				ErrorMessage: errMsg,
				ErrorCode:    ErrorCodeDaemonRoundTrip,
			})
			_ = chunk.Respond(errResp)
		})
		if !ok {
			return
		}

		ctx, span := natsotel.StartConsumerSpan(context.Background(), msg.Subject, msg.Header, "nats.handle.tools.request.sync")
		observability.NATSReceiveTotal.WithLabelValues("tools.request.sync").Inc()

		var request ToolExecutionRequest
		if err := json.Unmarshal(msg.Data, &request); err != nil {
			span.End()
			_ = msg.Respond([]byte(`{"success":false,"is_error":true,"error_message":"invalid payload","error_code":"INVALID_REQUEST"}`))
			return
		}

		// Off the callback goroutine: SendToolRequestSync blocks for the whole
		// tool execution (up to 600s). See handleAsync.
		b.handleAsync(daemonKey(userID, daemonID), "tools.request.sync", msg, func(reason string) {
			span.End()
			errResp, _ := json.Marshal(&ToolExecutionResponse{
				RequestID:    request.RequestID,
				Success:      false,
				IsError:      true,
				Content:      "The daemon gateway is overloaded and did not run this tool call: " + reason + ".",
				ErrorMessage: "in-flight request budget exhausted: " + reason,
				ErrorCode:    ErrorCodeDaemonRoundTrip,
			})
			_ = msg.Respond(errResp)
		}, func() {
			defer span.End()
			b.respondToolRequestSync(ctx, msg, userID, daemonID, &request)
		})
	})))

	subs = append(subs, b.localModelSubscriptions(userID, daemonID)...)

	b.finishDaemonConnected(daemonCtx, userID, daemonID, subs)
}

// daemonCommandWire is the JSON envelope for a daemon.command NATS request.
type daemonCommandWire struct {
	RequestID   string                   `json:"request_id"`
	CommandType string                   `json:"command_type"`
	Payload     json.RawMessage          `json:"payload"`
	TimeoutMs   int32                    `json:"timeout_ms"`
	Policy      *daemonpolicy.WirePolicy `json:"policy,omitempty"`
}

// respondDaemonCommand performs the daemon round-trip for a daemon.command
// message and publishes the reply. Runs off the NATS callback goroutine.
//
// The subject names the daemon (daemon.command.{userID}.{daemonID}), and the
// command runs on THAT daemon. The caller chose it deliberately — the
// router's SendDaemonCommandToDaemon exists so an operation and its recorded
// owner agree — and the user's default daemon may be a different machine.
func (b *NATSToolBridge) respondDaemonCommand(ctx context.Context, msg *nats.Msg, userID, daemonID string, req *daemonCommandWire) {
	if req.CommandType == RequestRestartCommand {
		b.respondRequestRestart(ctx, msg, userID, daemonID, req)
		return
	}
	protoReq := &reliantv1.DaemonCommandRequest{
		RequestId:   req.RequestID,
		CommandType: req.CommandType,
		Payload:     req.Payload,
		TimeoutMs:   req.TimeoutMs,
		// Forwarded so the daemon can enforce connector confinement. Nil
		// for first-party traffic, which the daemon treats as unrestricted.
		Policy: daemonpolicy.WireToProto(req.Policy),
	}

	handleSpan := trace.SpanFromContext(ctx)
	handleSpan.SetAttributes(
		attribute.String("reliant.daemon.id", daemonID),
		attribute.String("reliant.daemon.command.type", req.CommandType),
		attribute.String("reliant.daemon.command.request_id", req.RequestID),
	)
	resp, err := b.mgr.SendDaemonCommandToDaemon(ctx, userID, daemonID, protoReq)
	if err != nil {
		natsotel.RecordError(handleSpan, err)
		// Coded, so the requester can tell the gateway failing the round
		// trip from the daemon refusing the command.
		errResp, _ := json.Marshal(map[string]interface{}{
			"success":       false,
			"error_message": err.Error(),
			"error_code":    transportErrorCode(err),
		})
		_ = msg.Respond(errResp)
		return
	}

	reply := map[string]interface{}{
		"success":       resp.Success,
		"payload":       resp.Payload,
		"error_message": resp.ErrorMessage,
	}
	// Only the code a daemon may answer with: the others are this gateway's
	// own account of the round trip, and the requester trusts them as such.
	if !resp.Success && resp.ErrorCode == ErrorCodeDaemonUpdating {
		reply["error_code"] = resp.ErrorCode
	}
	respData, _ := json.Marshal(reply)
	// A reply exceeding the NATS server's max_payload can't transit as a
	// single message — and the old `_ = msg.Respond(...)` DISCARDED the
	// publish error, so the caller waited out its full timeout with zero
	// diagnostics (2026-07-09: worktree.git_changes / fs.search replies of
	// 1.7-5.4MB against the 1MB default surfaced as bare "nats: timeout").
	// publishReply keeps the single-message fast path for small replies
	// (byte-identical to Respond) and transparently chunks oversize ones;
	// the router reassembles, so user RPCs get the full payload. Only
	// beyond the absolute cap do we substitute a structured, actionable
	// error reply in the same envelope format.
	// The reply is its own span: a multi-MB reply is chunked, and its
	// publish is part of the round trip the requester waits on.
	replyCtx, replySpan := natsotel.StartProducerSpan(ctx, msg.Reply, "nats.reply daemon.command")
	chunks, err := publishReply(replyCtx, b.nc, msg.Reply, respData)
	replySpan.SetAttributes(
		attribute.Int("messaging.message.body.size", len(respData)),
		attribute.Int("reliant.nats.reply.chunks", chunks),
	)
	natsotel.RecordError(replySpan, err)
	replySpan.End()
	switch {
	case errors.Is(err, errReplyExceedsAbsoluteCap):
		logging.ErrorContext(ctx, "[NATSToolBridge] Daemon command reply exceeds absolute reply cap",
			"commandType", req.CommandType, "requestID", req.RequestID,
			"replyBytes", len(respData), "cap", int64(maxChunkedReplyBytes))
		errResp, _ := json.Marshal(map[string]interface{}{
			"success":       false,
			"error_message": oversizeNATSPayloadError("response", len(respData), maxChunkedReplyBytes, oversizeReplyHint),
		})
		if rerr := msg.Respond(errResp); rerr != nil {
			logging.ErrorContext(ctx, "[NATSToolBridge] Failed to publish oversize-reply error for daemon command",
				"commandType", req.CommandType, "requestID", req.RequestID, "error", rerr)
		}
		return
	case err != nil:
		logging.ErrorContext(ctx, "[NATSToolBridge] Failed to publish daemon command reply",
			"commandType", req.CommandType, "requestID", req.RequestID,
			"replyBytes", len(respData), "error", err)
	case chunks > 1:
		logging.DebugContext(ctx, "[NATSToolBridge] Chunked oversize daemon command reply",
			"commandType", req.CommandType, "requestID", req.RequestID,
			"replyBytes", len(respData), "chunks", chunks, "maxPayload", b.nc.MaxPayload())
	}
}

// respondToolRequestSync performs the daemon round-trip for a tools.request.sync
// message and publishes the reply. Runs off the NATS callback goroutine.
func (b *NATSToolBridge) respondToolRequestSync(ctx context.Context, msg *nats.Msg, userID, daemonID string, request *ToolExecutionRequest) {
	resp, err := b.mgr.SendToolRequestSync(ctx, userID, daemonID, request)
	if err != nil {
		errResp, _ := json.Marshal(&ToolExecutionResponse{
			Success:      false,
			IsError:      true,
			ErrorMessage: err.Error(),
			ErrorCode:    transportErrorCode(err),
		})
		_ = msg.Respond(errResp)
		return
	}

	respData, _ := json.Marshal(resp)
	// Same transparent chunking as daemon.command — the transport doesn't
	// decide policy, it just moves the bytes; how much of an oversize tool
	// result an LLM actually sees is capped at the tool-result consumption
	// layer (RemoteExecutor). Only beyond the absolute cap do we substitute a
	// structured error, with Content set (not just ErrorMessage) because the
	// LLM sees the tool result's Content — that's what lets the model react by
	// narrowing its search.
	chunks, err := publishReply(ctx, b.nc, msg.Reply, respData)
	switch {
	case errors.Is(err, errReplyExceedsAbsoluteCap):
		logging.ErrorContext(ctx, "[NATSToolBridge] Tool sync reply exceeds absolute reply cap",
			"toolName", request.ToolName, "requestID", request.RequestID,
			"replyBytes", len(respData), "cap", int64(maxChunkedReplyBytes))
		oversizeMsg := oversizeNATSPayloadError("tool result", len(respData), maxChunkedReplyBytes, oversizeReplyHint)
		errResp, _ := json.Marshal(&ToolExecutionResponse{
			RequestID:    request.RequestID,
			Success:      false,
			IsError:      true,
			Content:      oversizeMsg,
			ErrorMessage: oversizeMsg,
			ErrorCode:    "RESPONSE_TOO_LARGE",
		})
		if rerr := msg.Respond(errResp); rerr != nil {
			logging.ErrorContext(ctx, "[NATSToolBridge] Failed to publish oversize-reply error for tool sync request",
				"toolName", request.ToolName, "requestID", request.RequestID, "error", rerr)
		}
		return
	case err != nil:
		logging.ErrorContext(ctx, "[NATSToolBridge] Failed to publish tool sync reply",
			"toolName", request.ToolName, "requestID", request.RequestID,
			"replyBytes", len(respData), "error", err)
	case chunks > 1:
		logging.DebugContext(ctx, "[NATSToolBridge] Chunked oversize tool sync reply",
			"toolName", request.ToolName, "requestID", request.RequestID,
			"replyBytes", len(respData), "chunks", chunks, "maxPayload", b.nc.MaxPayload())
	}
}

// transportErrorCode is the code a failed daemon round trip is reported under.
// An interruption gets its own: the requester may ask again after the daemon
// redials, but only for a request it knows is safe to repeat, and it cannot
// tell that from a message.
func transportErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrDaemonConnectionInterrupted):
		return ErrorCodeDaemonInterrupted
	case errors.Is(err, ErrDaemonReconnecting):
		return ErrorCodeDaemonReconnecting
	case errors.Is(err, ErrDaemonUpdating):
		return ErrorCodeDaemonUpdating
	}
	return ErrorCodeDaemonRoundTrip
}

// finishDaemonConnected stores the subscription set for a daemon and kicks off
// the pending-command drain.
func (b *NATSToolBridge) finishDaemonConnected(daemonCtx context.Context, userID, daemonID string, subs []*nats.Subscription) {
	// Store all subscriptions for this daemon.
	b.subsMu.Lock()
	b.daemonSubs[daemonKey(userID, daemonID)] = subs
	b.subsMu.Unlock()

	// Live at the server before the gateway acknowledges the daemon's
	// registration (this runs first): a daemon moving off a draining replica
	// sends its work here from the ack on, and a request published before
	// the server has the subscriptions finds no responder.
	if b.nc != nil {
		if err := b.nc.FlushTimeout(drainFlushTimeout); err != nil {
			logging.WarnContext(daemonCtx, "[NATSToolBridge] Could not confirm a daemon's subscriptions",
				"userID", userID, "daemonID", daemonID, "error", err)
		}
	}

	logging.InfoContext(daemonCtx, "[NATSToolBridge] Subscribing to daemon subjects",
		"userID", userID, "daemonID", daemonID, "count", len(subs))

	// The pending-command poller is created here, with the subscriptions,
	// and started by OnDaemonLinkReady. See pendingPoller.
	pollCtx, stopPolling := context.WithCancel(daemonCtx)
	b.cancelsMu.Lock()
	b.pollers[daemonKey(userID, daemonID)] = &pendingPoller{ctx: pollCtx, stop: stopPolling}
	b.cancelsMu.Unlock()
}

// pendingPoller is one daemon's pending-command poller. It drains any
// commands queued before the daemon was online, then keeps polling for as
// long as the daemon stays connected: the control plane publishes to
// daemon.pending.{daemonID} via JetStream whether or not the daemon is online
// AT THAT MOMENT, so a one-shot drain at connect would strand anything
// enqueued later until the daemon's next reconnect (see pollPendingCommands).
//
// It is created when the daemon's subscriptions go live but started only when
// its link is ready (OnDaemonLinkReady). Started at registration, it fired
// every queued command into a stream that had not answered anything yet — a
// laptop re-registering while mostly asleep — where each one timed out and
// spent one of its maxPendingCommandDeliveries.
type pendingPoller struct {
	ctx     context.Context
	stop    context.CancelFunc
	started bool
}

// OnDaemonLinkReady implements DaemonLinkReadyListener: the daemon's stream
// answered a probe, so the queued commands can go. Starts the poller once.
func (b *NATSToolBridge) OnDaemonLinkReady(userID, daemonID, _, _, _, _ string) {
	b.cancelsMu.Lock()
	p := b.pollers[daemonKey(userID, daemonID)]
	start := p != nil && !p.started && p.ctx.Err() == nil
	if start {
		p.started = true
	}
	b.cancelsMu.Unlock()
	if start {
		go b.pollPendingCommands(p.ctx, userID, daemonID)
	}
}

// drainFlushTimeout bounds the flush that confirms the NATS server has
// processed a draining daemon's unsubscribes.
const drainFlushTimeout = 2 * time.Second

// OnDaemonDraining is called when this gateway replica starts draining (a
// rollout) while it holds daemonID's stream. It stops this replica being
// chosen for the daemon's NEW work, before the daemon is told to move:
//
//   - every request subject is unsubscribed, so the next request for the
//     daemon goes to the replica it moves to — or, in the moment before it
//     gets there, finds no responder and waits for it (rideOutDisconnect).
//     Both replicas subscribed at once would deliver one request to both, and
//     the daemon would run it twice;
//   - the pending-command poller stops; the next replica's takes over.
//
// tools.cancel and tools.background stay subscribed until the stream ends:
// they reach executions already running, which may have arrived on this
// stream, and are harmless to deliver twice. Output forwarders stay too, for
// output still arriving on this stream.
//
// The flush is what makes the order hold: the server has dropped this
// replica's interest before the daemon can register anywhere else.
func (b *NATSToolBridge) OnDaemonDraining(userID, daemonID string) {
	key := daemonKey(userID, daemonID)
	b.cancelsMu.Lock()
	if p, ok := b.pollers[key]; ok {
		p.stop()
		delete(b.pollers, key)
	}
	b.cancelsMu.Unlock()

	keepCancel := daemonSubject(toolCancelSubject, userID, daemonID)
	keepBackground := daemonSubject(toolBackgroundSubj, userID, daemonID)
	b.subsMu.Lock()
	var kept, dropped []*nats.Subscription
	for _, sub := range b.daemonSubs[key] {
		if sub.Subject == keepCancel || sub.Subject == keepBackground {
			kept = append(kept, sub)
			continue
		}
		dropped = append(dropped, sub)
	}
	if _, ok := b.daemonSubs[key]; ok {
		b.daemonSubs[key] = kept
	}
	b.subsMu.Unlock()

	for _, sub := range dropped {
		_ = sub.Unsubscribe()
	}
	if err := b.nc.FlushTimeout(drainFlushTimeout); err != nil {
		logging.Warn("[NATSToolBridge] Could not confirm a draining daemon's unsubscribes",
			"userID", userID, "daemonID", daemonID, "error", err)
	}
	logging.Info("[NATSToolBridge] Stopped routing new requests to a draining daemon stream",
		"userID", userID, "daemonID", daemonID, "unsubscribed", len(dropped), "kept", len(kept))
}

// OnDaemonDisconnected implements DaemonConnectionListener. It unsubscribes
// all per-daemon NATS subscriptions and stops output-forwarder goroutines.
func (b *NATSToolBridge) OnDaemonDisconnected(userID, daemonID string) {
	// Cancel per-daemon output forwarder goroutines.
	b.cancelsMu.Lock()
	key := daemonKey(userID, daemonID)
	if cancel, ok := b.daemonCancels[key]; ok {
		cancel()
		delete(b.daemonCancels, key)
	}
	delete(b.pollers, key) // ended with daemonCtx above
	b.cancelsMu.Unlock()

	// Unsubscribe all NATS subscriptions for this daemon.
	b.subsMu.Lock()
	subs := b.daemonSubs[key]
	delete(b.daemonSubs, key)
	b.subsMu.Unlock()

	if len(subs) > 0 {
		for _, sub := range subs {
			_ = sub.Unsubscribe()
		}
		logging.Info("[NATSToolBridge] Unsubscribed daemon subjects",
			"userID", userID, "daemonID", daemonID, "count", len(subs))
	}
}

// startTerminalOutputForwarder subscribes to local terminal output for the
// given session and publishes events to NATS on
// daemon.terminal.output.{userID}.{daemonID}.{sessionID}.
//
// This is driven by a terminal-output-subscribe request (not the terminal.create
// hook): b.mgr.SubscribeTerminalOutput sends the terminal-output-subscribe
// message down to the daemon, which is what starts the daemon's PTY output pump.
// Deferring the pump until a subscriber's interest chain is fully established is
// the whole point of the terminal-output race fix — it mirrors the
// process-output subscribe flow.
//
// traceCtx is the subscribe request's span. It goes to the daemon with the
// subscribe, and on the FIRST output message published, never on the rest:
// the subscriber links that one message to it (recordStreamOpened), and a
// trace context on every keystroke echo would be header bytes nobody reads.
//
// A session this stream already forwards needs nothing more, whoever asks
// again (terminalForwarders).
func (b *NATSToolBridge) startTerminalOutputForwarder(userCtx, traceCtx context.Context, forwarders *terminalForwarders, userID, daemonID, sessionID string) error {
	if sessionID == "" {
		logging.WarnContext(userCtx, "[NATSToolBridge] Empty sessionID for terminal output forwarder", "userID", userID)
		return errors.New("terminal subscribe names no session")
	}
	if err := userCtx.Err(); err != nil {
		return fmt.Errorf("this daemon stream has ended: %w", err)
	}
	if !forwarders.claim(sessionID) {
		return nil
	}

	outputCh, unsub, err := b.subscribeTerminalOutput(traceCtx, userID, daemonID, sessionID)
	if err != nil {
		logging.WarnContext(userCtx, "[NATSToolBridge] Failed to subscribe to terminal output for forwarding",
			"error", err, "userID", userID, "sessionID", sessionID)
		forwarders.release(sessionID)
		return err
	}

	subject := daemonSubject(terminalOutputSubject, userID, daemonID) + "." + sessionID
	logging.DebugContext(userCtx, "[NATSToolBridge] Starting terminal output forwarder",
		"userID", userID, "sessionID", sessionID, "subject", subject)

	started := b.goTracked(func() {
		defer forwarders.release(sessionID)
		defer unsub()
		first := true
		for {
			select {
			case <-userCtx.Done():
				return
			case evt, ok := <-outputCh:
				if !ok {
					// Channel closed — daemon disconnected or session ended.
					return
				}
				data, err := json.Marshal(evt)
				if err != nil {
					logging.ErrorContext(userCtx, "[NATSToolBridge] Failed to marshal terminal output event", "error", err)
					continue
				}
				out := &nats.Msg{Subject: subject, Data: data}
				if first {
					injectTraceHeaders(traceCtx, out)
					first = false
				}
				if err := b.nc.PublishMsg(out); err != nil {
					logging.WarnContext(userCtx, "[NATSToolBridge] Failed to publish terminal output to NATS",
						"error", err, "subject", subject)
					return
				}
				observability.NATSPublishTotal.WithLabelValues("daemon.terminal.output").Inc()
				if evt.Closed || evt.Error != "" {
					return // it ends the session for every subscriber
				}
			}
		}
	})
	if !started {
		unsub() // the bridge is closing
		forwarders.release(sessionID)
		return errors.New("the gateway is shutting down")
	}
	return nil
}

// startProcessOutputForwarder subscribes to local process output and publishes
// events to NATS on daemon.process.output.{userID}.{processID}.
// Note: process output subjects are NOT per-daemon — a processID is already unique.
// traceCtx is the subscribe request's span, carried as startTerminalOutputForwarder's.
func (b *NATSToolBridge) startProcessOutputForwarder(userCtx, traceCtx context.Context, userID, daemonID, processID string, newOnly bool) {
	outputCh, unsub, err := b.subscribeProcessOutput(traceCtx, userID, daemonID, processID, newOnly)
	if err != nil {
		logging.WarnContext(userCtx, "[NATSToolBridge] Failed to subscribe to process output for forwarding",
			"error", err, "userID", userID, "processID", processID)
		return
	}

	subject := processOutputSubject + "." + userID + "." + processID
	logging.DebugContext(userCtx, "[NATSToolBridge] Starting process output forwarder",
		"userID", userID, "processID", processID, "subject", subject)

	started := b.goTracked(func() {
		defer unsub()
		first := true
		for {
			select {
			case <-userCtx.Done():
				return
			case evt, ok := <-outputCh:
				if !ok {
					// Channel closed — daemon disconnected or process ended.
					return
				}
				data, err := json.Marshal(evt)
				if err != nil {
					logging.ErrorContext(userCtx, "[NATSToolBridge] Failed to marshal process output event", "error", err)
					continue
				}
				out := &nats.Msg{Subject: subject, Data: data}
				if first {
					injectTraceHeaders(traceCtx, out)
					first = false
				}
				if err := b.nc.PublishMsg(out); err != nil {
					logging.WarnContext(userCtx, "[NATSToolBridge] Failed to publish process output to NATS",
						"error", err, "subject", subject)
					return
				}
				observability.NATSPublishTotal.WithLabelValues("daemon.process.output").Inc()
			}
		}
	})
	if !started {
		unsub() // the bridge is closing
	}
}

// sendTerminalInput forwards terminal input to the daemon, with ctx's trace
// context when the manager can carry it (DaemonStreamTraceSender).
func (b *NATSToolBridge) sendTerminalInput(ctx context.Context, userID, daemonID, sessionID string, data []byte) error {
	if t, ok := b.mgr.(DaemonStreamTraceSender); ok {
		return t.SendTerminalInputContext(ctx, userID, daemonID, sessionID, data)
	}
	return b.mgr.SendTerminalInput(userID, daemonID, sessionID, data)
}

// sendTerminalResize is sendTerminalInput for a resize.
func (b *NATSToolBridge) sendTerminalResize(ctx context.Context, userID, daemonID, sessionID string, cols, rows uint32) error {
	if t, ok := b.mgr.(DaemonStreamTraceSender); ok {
		return t.SendTerminalResizeContext(ctx, userID, daemonID, sessionID, cols, rows)
	}
	return b.mgr.SendTerminalResize(userID, daemonID, sessionID, cols, rows)
}

// subscribeTerminalOutput is sendTerminalInput for a terminal output subscribe.
func (b *NATSToolBridge) subscribeTerminalOutput(ctx context.Context, userID, daemonID, sessionID string) (<-chan *TerminalOutputEvent, func(), error) {
	if t, ok := b.mgr.(DaemonStreamTraceSender); ok {
		return t.SubscribeTerminalOutputContext(ctx, userID, daemonID, sessionID)
	}
	return b.mgr.SubscribeTerminalOutput(userID, daemonID, sessionID)
}

// subscribeProcessOutput is sendTerminalInput for a process output subscribe.
func (b *NATSToolBridge) subscribeProcessOutput(ctx context.Context, userID, daemonID, processID string, newOnly bool) (<-chan *ProcessOutputEvent, func(), error) {
	if t, ok := b.mgr.(DaemonStreamTraceSender); ok {
		return t.SubscribeProcessOutputContext(ctx, userID, daemonID, processID, newOnly)
	}
	return b.mgr.SubscribeProcessOutput(userID, daemonID, processID, newOnly)
}

// sanitizePendingSubjectToken mirrors control-plane's
// natsio.SanitizeSubject (control-plane/internal/natsio/publisher.go). It
// MUST stay byte-for-byte identical: the daemon.pending.{daemonID} subject
// is the invariant that the enqueue side (control-plane's
// PublishPendingDaemonCommand AND our own NATSDaemonRouter.EnqueueDaemonCommand)
// and the drain side (drainPendingCommands' FilterSubject) have to agree on.
// If the two diverge for any daemonID containing '.', '>', '*' or ' ', the
// published subject never matches the consumer filter and the queued command
// (e.g. a git.clone) is silently never delivered.
func sanitizePendingSubjectToken(s string) string {
	return strings.NewReplacer(".", "_", ">", "_", "*", "_", " ", "_").Replace(s)
}

// pendingEnvelopeOwnerMatches reports whether a queued command may be
// dispatched on a connection owned by connUserID.
//
// The envelope's user_id is compared with the draining connection's userID,
// which is the token's introspected ActingUserID — the user's EXTERNAL id
// (control-plane's access_token_internal Introspect converts it). Every
// enqueuer must therefore stamp the external id: NATSDaemonRouter's own
// enqueue does (it routes on the same userID), and control-plane's CloneRepo
// stamps auth.GetExternalUserID, never its internal daemon.OwnerID.
//
// A missing user_id never matches. The daemon id in the subject is not an
// owner: ids are client-chosen, so the subject alone cannot say whose command
// this is, and a git.clone payload carries its owner's git token.
func pendingEnvelopeOwnerMatches(envelopeUserID, connUserID string) bool {
	return envelopeUserID != "" && envelopeUserID == connUserID
}

const (
	// maxPendingCommandDeliveries bounds redelivery of a pending command that
	// keeps failing to dispatch, so a poison message can't loop forever.
	// NumDelivered is 1 on the first delivery.
	maxPendingCommandDeliveries = 5
	// pendingCommandRedeliveryDelay spaces out redeliveries of a command whose
	// dispatch failed transiently (e.g. daemon momentarily busy right after
	// reconnect). It also guarantees a Nak'd message is not immediately
	// re-fetched within the same drain's fetch window.
	pendingCommandRedeliveryDelay = 5 * time.Second

	// pendingCommandDispatchDefaultTimeout bounds a dispatched command whose
	// envelope carries no TimeoutMs (zero/unset). This is a real case, not a
	// hypothetical: EnqueueDaemonCommand honors whatever the caller passes,
	// and the wire envelope's TimeoutMs field is only ever set by callers
	// that explicitly populate it.
	pendingCommandDispatchDefaultTimeout = 60 * time.Second
	// pendingCommandDispatchMaxTimeout caps a declared TimeoutMs so a
	// misconfigured enqueue can't pin a drain goroutine (and the daemon
	// connection's context) open indefinitely.
	pendingCommandDispatchMaxTimeout = 5 * time.Minute
)

// linkLostBeforeAnswer reports whether a pending command's dispatch failed
// because the daemon's connection went away rather than because of the
// command: the gateway held it for a stream that never answered and released
// it unsent (ErrDaemonReconnecting), the stream ended while it was in flight
// (ErrDaemonConnectionInterrupted), or the poller's own connection context
// ended. A timeout is not one of these: a command that wedges its daemon
// times out on a live link too, and that is what the delivery bound is for.
func linkLostBeforeAnswer(err error) bool {
	return errors.Is(err, ErrDaemonReconnecting) ||
		errors.Is(err, ErrDaemonConnectionInterrupted) ||
		errors.Is(err, context.Canceled)
}

// maxExcusedDeliveryRecords bounds excusedDelivery's memory. Past it the map
// is dropped whole: forgetting an excuse only costs a command one strike.
const maxExcusedDeliveryRecords = 10_000

// excusedDeliveryKey names one queued message: its daemon and its bytes,
// which carry its unique request id and are the same on every redelivery.
func excusedDeliveryKey(daemonID string, msg jetstream.Msg) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(daemonID))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(msg.Data())
	return h.Sum64()
}

// excuseDelivery records that this delivery of msg failed through no fault
// of the command (linkLostBeforeAnswer, or never dispatched at all), so it
// does not count toward maxPendingCommandDeliveries. JetStream's NumDelivered
// counts every delivery and cannot be told otherwise; the excuses are
// subtracted from it (excusedDeliveries). Per replica and in memory: another
// replica, or a restart, sees the raw count, which at worst costs a command a
// strike.
func (b *NATSToolBridge) excuseDelivery(daemonID string, msg jetstream.Msg) {
	key := excusedDeliveryKey(daemonID, msg)
	b.excusedMu.Lock()
	defer b.excusedMu.Unlock()
	if b.excused == nil || len(b.excused) >= maxExcusedDeliveryRecords {
		b.excused = make(map[uint64]uint64)
	}
	b.excused[key]++
}

// excusedDeliveries is how many of msg's numDelivered deliveries were excused,
// never more than numDelivered.
func (b *NATSToolBridge) excusedDeliveries(daemonID string, msg jetstream.Msg, numDelivered uint64) uint64 {
	b.excusedMu.Lock()
	defer b.excusedMu.Unlock()
	return min(b.excused[excusedDeliveryKey(daemonID, msg)], numDelivered)
}

// forgetDelivery drops msg's excuses once it leaves the queue.
func (b *NATSToolBridge) forgetDelivery(daemonID string, msg jetstream.Msg) {
	b.excusedMu.Lock()
	defer b.excusedMu.Unlock()
	delete(b.excused, excusedDeliveryKey(daemonID, msg))
}

// pendingDrainFetchBudget bounds how long drainPendingCommands spends
// pulling ALREADY-QUEUED messages off DAEMON_PENDING_COMMANDS on daemon
// connect — it must NOT bound how long a dispatched command is allowed to
// run. Those two were previously the same context, which cut off a
// mid-flight git.clone (a 10-60s NATS round trip, see
// filesystemMutatingCommands in daemonruntime/runtime.go) after exactly 5s
// even though the daemon went on to finish the clone successfully — the
// caller had already given up and NAK'd it for redelivery. Var (not const)
// so tests can shrink it instead of running real-time against a 5s budget.
var pendingDrainFetchBudget = 5 * time.Second

// pendingFetchUnreachableFirstWait and pendingFetchUnreachableMaxWait bound
// the backoff between fetches that found no consumer leader to answer them
// (see fetchFoundNoConsumerLeader). Short: the gap they wait out is one
// subscription propagating across a route, milliseconds on a healthy cluster.
const (
	pendingFetchUnreachableFirstWait = 25 * time.Millisecond
	pendingFetchUnreachableMaxWait   = 500 * time.Millisecond
)

// fetchFoundNoConsumerLeader reports whether a pull came back "no responders":
// no member the client reaches yet knows where the consumer's leader takes
// pull requests. On a replicated stream that is the normal state of a consumer
// for a moment after it is created, and after its leader moves.
//
// The create response is not proof the consumer can be pulled from. Its
// leader sends that response in the system account, over the route reserved
// for it, while its subscription to $JS.API.CONSUMER.MSG.NEXT.<stream>.<name>
// is announced in the user's account, over another route. Nothing orders the
// two, so the client can hear "created" and pull before the member it is
// connected to has heard of the subscription; that member answers 503. A
// pending command was then left queued until the next poll, 10s later — and
// with InactiveThreshold reaping an idle consumer after a minute, the first
// command after any quiet minute takes this path. On a 3-node cluster under
// -race, eight runs at a time on four cores, about 1 first drain in 70 met it
// (TestDrainPendingCommands_Cluster_ExactlyOnceInOrderWithExistingConsumer,
// which failed the release gate on 95415470b this way).
//
// It is retried like nats.go retries a publish that meets the same 503 right
// after a stream leader change (jetstream.WithRetryWait).
func fetchFoundNoConsumerLeader(err error) bool {
	return errors.Is(err, nats.ErrNoResponders)
}

// waitBeforeRefetch waits out one backoff step before the next fetch, and
// reports false when ctx (the drain's fetch budget) ends first.
func waitBeforeRefetch(ctx context.Context, wait *time.Duration) bool {
	timer := time.NewTimer(*wait)
	defer timer.Stop()
	*wait = min(*wait*2, pendingFetchUnreachableMaxWait)
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// pendingCommandPollInterval controls how often pollPendingCommands re-runs
// drainPendingCommands for a daemon that stays connected. A genuinely
// fire-and-forget enqueue (control-plane's Clone, which never sends a live
// NATS request at all — see gitcredential.svc.Clone) can land on
// DAEMON_PENDING_COMMANDS at any point during a long-lived connection, not
// just before it. A connect-time-only drain would strand that command until
// the daemon's next reconnect, which may be hours away. Var so tests don't
// pay real wall-clock time for it.
var pendingCommandPollInterval = 10 * time.Second

// pollPendingCommands runs drainPendingCommands once immediately (covering
// anything queued while the daemon was offline) and then repeats on
// pendingCommandPollInterval for as long as ctx (the per-daemon connection
// context) is alive, so commands enqueued at any point during a long-lived
// connection still get picked up without waiting for a reconnect.
func (b *NATSToolBridge) pollPendingCommands(ctx context.Context, userID, daemonID string) {
	b.drainPendingCommands(ctx, userID, daemonID)

	ticker := time.NewTicker(pendingCommandPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			b.drainPendingCommands(ctx, userID, daemonID)
		}
	}
}

// hasPendingCommands reports whether DAEMON_PENDING_COMMANDS holds anything
// for subject, from the stream's per-subject message count. It is a read
// answered by the stream leader: no raft proposal, no consumer.
//
// Unknown is treated as "yes": if the stream info can't be read, the caller
// falls through to the consumer path, so a flaky info lookup can delay
// nothing and never wedge delivery. An unacked in-flight message still counts
// (a WorkQueue stream removes a message only on ack), so a command being
// redelivered keeps the poll draining.
func hasPendingCommands(ctx context.Context, stream jetstream.Stream, subject string) bool {
	info, err := stream.Info(ctx, jetstream.WithSubjectFilter(subject))
	if err != nil || info == nil {
		return true
	}
	// The server applied the subject filter, so every entry is this daemon's.
	for _, n := range info.State.Subjects {
		if n > 0 {
			return true
		}
	}
	return false
}

// pendingDrainConsumer returns the daemon's long-lived durable pull consumer,
// creating it only if it does not exist.
//
// Why get-before-create: on an R3 stream every consumer is its own raft group,
// and CreateOrUpdateConsumer on an EXISTING durable still proposes to the
// meta leader. Creating and deleting one per poll per connected daemon kept
// followers perpetually "not current", which fails nats /healthz and, with
// enough daemons, empties the nats Service. A lookup is a read; a create
// happens only when a command is actually waiting and the previous consumer
// was reaped (InactiveThreshold) or never existed.
//
// The consumer is NOT deleted after a drain. Deleting resets NumDelivered
// (the poison-message guard) and would just be the same meta churn on the way
// out; the server reaps it once polls stop pulling.
func pendingDrainConsumer(ctx context.Context, stream jetstream.Stream, name, subject string) (jetstream.Consumer, error) {
	consumer, err := stream.Consumer(ctx, name)
	if err == nil {
		return consumer, nil
	}
	if !errors.Is(err, jetstream.ErrConsumerNotFound) {
		// Not "missing" — still try to create/attach; CreateOrUpdate is
		// idempotent and the create below surfaces a real outage.
		logging.DebugContext(ctx, "[NATSToolBridge] Pending commands consumer lookup failed; attaching via create",
			"consumer", name, "error", err)
	}
	// DAEMON_PENDING_COMMANDS is WorkQueue retention: one consumer per filter
	// subject, explicit ack required (ordered consumers force AckNone), and the
	// consumer's replica count must equal the stream's — NATS rejects a
	// lower-replica consumer on a WorkQueue/Interest stream, so the consumer
	// cannot be made R1. A deterministic durable name is re-attached on
	// reconnect, which also preserves per-message NumDelivered across them.
	return stream.CreateOrUpdateConsumer(ctx, jetstream.ConsumerConfig{
		Name:              name,
		Durable:           name,
		FilterSubject:     subject,
		AckPolicy:         jetstream.AckExplicitPolicy,
		DeliverPolicy:     jetstream.DeliverAllPolicy,
		AckWait:           30 * time.Second,
		InactiveThreshold: 1 * time.Minute,
	})
}

// drainPendingCommands drains any commands queued on DAEMON_PENDING_COMMANDS
// for this daemon and dispatches them. Called once at connect (what queued
// while offline) and then by pollPendingCommands for as long as the daemon
// stays connected.
//
// An idle poll — the overwhelmingly common case — is one read-only stream
// info request and touches no consumer.
func (b *NATSToolBridge) drainPendingCommands(ctx context.Context, userID, daemonID string) {
	if b.js == nil {
		return
	}

	// Sanitize to match the enqueue side (see sanitizePendingSubjectToken).
	subject := pendingSubjectPrefix + sanitizePendingSubjectToken(daemonID)

	// Look up the stream — if it doesn't exist yet, skip gracefully.
	stream, err := b.js.Stream(ctx, "DAEMON_PENDING_COMMANDS")
	if err != nil {
		if errors.Is(err, jetstream.ErrStreamNotFound) {
			logging.DebugContext(ctx, "[NATSToolBridge] DAEMON_PENDING_COMMANDS stream not found, skipping drain",
				"daemonID", daemonID)
			return
		}
		logging.WarnContext(ctx, "[NATSToolBridge] Failed to look up DAEMON_PENDING_COMMANDS stream",
			"daemonID", daemonID, "error", err)
		return
	}

	if !hasPendingCommands(ctx, stream, subject) {
		return
	}

	consumerName := "pending-drain-" + sanitizePendingSubjectToken(daemonID)
	consumer, err := pendingDrainConsumer(ctx, stream, consumerName, subject)
	if err != nil {
		logging.WarnContext(ctx, "[NATSToolBridge] Failed to create pending commands consumer",
			"daemonID", daemonID, "consumer", consumerName, "error", err)
		return
	}

	// fetchCtx bounds ONLY the loop below that pulls already-queued messages
	// off the stream — we want to drain what's queued, not block waiting for
	// new arrivals. It must never be handed to SendDaemonCommand: dispatching
	// a command is a separate, longer-lived operation with its own timeout
	// derived from the envelope below (see pendingCommandDispatchTimeout).
	fetchCtx, fetchCancel := context.WithTimeout(ctx, pendingDrainFetchBudget)
	defer fetchCancel()

	var dispatched int
	// unreachable is set while the last fetch found no consumer leader, and
	// refetchWait is the backoff before the next try (see
	// fetchFoundNoConsumerLeader).
	unreachable, refetchWait := false, pendingFetchUnreachableFirstWait
	// stopped is set when a dispatch met a transport failure: the rest of
	// this pass goes back on the queue unsent rather than into the same
	// dead link one timeout at a time. The next poll drains it.
	var stopped error
	for fetchCtx.Err() == nil && stopped == nil {
		// Bound total time spent looping over fetch batches to the drain
		// budget, independent of how long any individual dispatch below
		// takes (dispatch now runs on its own context — see
		// pendingCommandDispatchTimeout).

		// Each individual Fetch call is capped at 2s so a slow/empty stream
		// doesn't stall past the fetchCtx budget by more than one poll.
		msgs, err := consumer.Fetch(100, jetstream.FetchMaxWait(2*time.Second))
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				break
			}
			if fetchFoundNoConsumerLeader(err) {
				unreachable = true
				if waitBeforeRefetch(fetchCtx, &refetchWait) {
					continue
				}
				break
			}
			logging.WarnContext(ctx, "[NATSToolBridge] Error fetching pending commands",
				"daemonID", daemonID, "error", err)
			break
		}

		gotMessages := false
		for msg := range msgs.Messages() {
			gotMessages = true

			if stopped != nil {
				// Fetched with the batch but never dispatched: back on
				// the queue, and this delivery is not the command's fault.
				b.excuseDelivery(daemonID, msg)
				_ = msg.NakWithDelay(pendingCommandRedeliveryDelay)
				continue
			}

			var envelope struct {
				RequestID   string                   `json:"request_id"`
				CommandType string                   `json:"command_type"`
				Payload     json.RawMessage          `json:"payload"`
				TimeoutMs   int32                    `json:"timeout_ms"`
				Policy      *daemonpolicy.WirePolicy `json:"policy,omitempty"`
				// UserID is the user the command was enqueued for
				// (envelope field "user_id"). See pendingEnvelopeOwnerMatches.
				UserID string `json:"user_id"`
			}
			if err := json.Unmarshal(msg.Data(), &envelope); err != nil {
				logging.WarnContext(ctx, "[NATSToolBridge] Failed to unmarshal pending command",
					"daemonID", daemonID, "error", err)
				_ = msg.Ack()
				continue
			}

			if !pendingEnvelopeOwnerMatches(envelope.UserID, userID) {
				// envelopeUserID "" means the enqueuer never stamped an owner.
				logging.WarnContext(ctx, "[NATSToolBridge] Terminating pending command not queued for this connection's user",
					"daemonID", daemonID, "connectionUserID", userID, "envelopeUserID", envelope.UserID,
					"commandType", envelope.CommandType, "requestID", envelope.RequestID)
				_ = msg.Term()
				continue
			}

			protoReq := &reliantv1.DaemonCommandRequest{
				RequestId:   envelope.RequestID,
				CommandType: envelope.CommandType,
				Payload:     envelope.Payload,
				TimeoutMs:   envelope.TimeoutMs,
				// A replayed command must carry the same confinement it was
				// issued under; a queued request that woke up unrestricted
				// would be a policy bypass with a delay fuse.
				Policy: daemonpolicy.WireToProto(envelope.Policy),
			}

			// Dispatch runs on ITS OWN context, bounded by the command's
			// declared TimeoutMs (default/cap below), never by fetchCtx.
			// fetchCtx expires after pendingDrainFetchBudget purely to stop
			// the drain LOOP from polling for new batches — reusing it here
			// cancelled a still-running command (e.g. a 10-60s git.clone)
			// out from under the daemon after 5s even though the daemon
			// went on to finish it. Root cause of the prod clone failures;
			// see the drainPendingCommands doc comment.
			dispatchTimeout := pendingCommandDispatchDefaultTimeout
			if envelope.TimeoutMs > 0 {
				dispatchTimeout = time.Duration(envelope.TimeoutMs) * time.Millisecond
				if dispatchTimeout > pendingCommandDispatchMaxTimeout {
					dispatchTimeout = pendingCommandDispatchMaxTimeout
				}
			}
			dispatchCtx, dispatchCancel := context.WithTimeout(ctx, dispatchTimeout)
			// One trace per delivery, linked to the enqueue (whose context
			// the message headers carry, when the enqueuer set it): a queued
			// command runs long after, and maybe far from, the request that
			// queued it, so it is not that request's child.
			dispatchCtx, dispatchSpan := startLinkedConsumerSpan(trace.ContextWithSpanContext(dispatchCtx, trace.SpanContext{}),
				msg.Subject(), msg.Headers(), "nats.handle daemon.pending")
			dispatchSpan.SetAttributes(
				attribute.String("reliant.daemon.id", daemonID),
				attribute.String("reliant.daemon.command.type", envelope.CommandType),
				attribute.String("reliant.daemon.command.request_id", envelope.RequestID),
			)
			// Pinned to the daemon whose queue this is. Dispatching by user
			// would run it on the user's DEFAULT daemon, which prefers a
			// local machine over a cloud one — so a clone queued for the
			// cloud machine landed on the user's laptop.
			_, err = b.mgr.SendDaemonCommandToDaemon(dispatchCtx, userID, daemonID, protoReq)
			natsotel.RecordError(dispatchSpan, err)
			dispatchSpan.End()
			dispatchCancel()
			if err != nil {
				// Dispatch failed. This is often transient — the daemon may be
				// momentarily busy or the stream just healed on reconnect.
				// DAEMON_PENDING_COMMANDS is WorkQueue retention, so the ONLY
				// way to retry is to NOT ack and let JetStream redeliver; the
				// daemon's own command idempotency absorbs any double-delivery.
				// Acking here (the previous behavior) permanently dropped the
				// command — the exact bug where an enqueued git.clone never ran
				// after reconnect. Bound the retries so a genuinely poison
				// command can't loop forever.
				//
				// Either way the pass stops: what failed this command is the
				// link, as likely as not, and the next would meet it too.
				stopped = err
				if linkLostBeforeAnswer(err) {
					// The connection, not the command: it was never sent,
					// or its stream ended under it. Not a strike against
					// it — a laptop that reconnects and drops again must
					// not burn its queued commands' budget.
					b.excuseDelivery(daemonID, msg)
					logging.InfoContext(ctx, "[NATSToolBridge] Pending command not delivered: the daemon's link went away; leaving it queued",
						"daemonID", daemonID, "commandType", envelope.CommandType,
						"requestID", envelope.RequestID, "error", err)
					_ = msg.NakWithDelay(pendingCommandRedeliveryDelay)
					continue
				}
				numDelivered := uint64(0)
				if md, mdErr := msg.Metadata(); mdErr == nil && md != nil {
					numDelivered = md.NumDelivered
				}
				numDelivered -= b.excusedDeliveries(daemonID, msg, numDelivered)
				if numDelivered >= maxPendingCommandDeliveries {
					logging.ErrorContext(ctx, "[NATSToolBridge] Dropping pending command after max delivery attempts",
						"daemonID", daemonID, "commandType", envelope.CommandType,
						"requestID", envelope.RequestID, "numDelivered", numDelivered, "error", err)
					b.forgetDelivery(daemonID, msg)
					_ = msg.Ack()
					continue
				}
				logging.WarnContext(ctx, "[NATSToolBridge] Failed to dispatch pending command; leaving un-acked for redelivery",
					"daemonID", daemonID, "commandType", envelope.CommandType,
					"requestID", envelope.RequestID, "numDelivered", numDelivered, "error", err)
				_ = msg.NakWithDelay(pendingCommandRedeliveryDelay)
				continue
			}
			b.forgetDelivery(daemonID, msg)
			_ = msg.Ack()
			dispatched++
		}

		if err := msgs.Error(); err != nil {
			if fetchFoundNoConsumerLeader(err) {
				unreachable = true
				if waitBeforeRefetch(fetchCtx, &refetchWait) {
					continue
				}
				break
			}
			// ErrMsgIteratorClosed or timeout — we're done draining.
			break
		}
		unreachable, refetchWait = false, pendingFetchUnreachableFirstWait
		if !gotMessages {
			break
		}
	}

	if stopped != nil {
		logging.InfoContext(ctx, "[NATSToolBridge] Stopped draining pending commands after a transport failure; the rest stay queued for the next poll",
			"daemonID", daemonID, "dispatched", dispatched, "error", stopped)
	}
	if unreachable {
		// Nothing is lost: the commands stay on the WorkQueue stream and the
		// next poll drains them. But a consumer leader nobody can reach for a
		// whole fetch budget is an unhealthy cluster, not a propagation gap.
		logging.WarnContext(ctx, "[NATSToolBridge] Pending commands consumer unreachable for the whole drain budget; leaving its commands queued for the next poll",
			"daemonID", daemonID, "consumer", consumerName, "budget", pendingDrainFetchBudget)
	}
	if dispatched > 0 {
		logging.InfoContext(ctx, "[NATSToolBridge] Drained pending commands",
			"daemonID", daemonID, "count", dispatched)
	}
}

// Close cancels the bridge context, waits for goroutines, and unsubscribes everything.
func (b *NATSToolBridge) Close() error {
	// No goroutine starts after this (goTracked), so the Wait below cannot
	// race an Add from a subscription callback still running.
	b.trackMu.Lock()
	b.closed = true
	b.trackMu.Unlock()

	// Cancel all goroutines (bridge-level context).
	b.cancel()
	b.wg.Wait()

	// Unsubscribe all remaining per-daemon subscriptions.
	b.subsMu.Lock()
	for key, subs := range b.daemonSubs {
		for _, sub := range subs {
			_ = sub.Unsubscribe()
		}
		delete(b.daemonSubs, key)
	}
	b.subsMu.Unlock()

	return nil
}
