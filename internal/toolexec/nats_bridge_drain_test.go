package toolexec

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ---------------------------------------------------------------------------
// Stubs for DaemonConnectionManager
// ---------------------------------------------------------------------------

type recordingDaemonMgr struct {
	mu       sync.Mutex
	commands []*reliantv1.DaemonCommandRequest
	// targets records, per command, which daemon it was addressed to; ""
	// means it went through the user-default SendDaemonCommand.
	targets []string
	err     error
}

func (m *recordingDaemonMgr) SendDaemonCommand(_ context.Context, _ string, req *reliantv1.DaemonCommandRequest) (*reliantv1.DaemonCommandResponse, error) {
	return m.record("", req)
}

func (m *recordingDaemonMgr) SendDaemonCommandToDaemon(_ context.Context, _, daemonID string, req *reliantv1.DaemonCommandRequest) (*reliantv1.DaemonCommandResponse, error) {
	return m.record(daemonID, req)
}

func (m *recordingDaemonMgr) record(daemonID string, req *reliantv1.DaemonCommandRequest) (*reliantv1.DaemonCommandResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.commands = append(m.commands, req)
	m.targets = append(m.targets, daemonID)
	if m.err != nil {
		return nil, m.err
	}
	return &reliantv1.DaemonCommandResponse{Success: true}, nil
}

// slowDaemonMgr simulates a command whose EXECUTION takes longer than the
// drain's fetch budget (e.g. a real git.clone on a cold cloud pod, per the
// prod incident this reproduces). SendDaemonCommand blocks for `delay`,
// racing the passed-in ctx: if ctx is cancelled before `delay` elapses, that
// is exactly the bug — the drain's fetch-budget context must never be handed
// to the dispatch call.
type slowDaemonMgr struct {
	recordingDaemonMgr
	delay time.Duration
}

func (m *slowDaemonMgr) SendDaemonCommand(ctx context.Context, userID string, req *reliantv1.DaemonCommandRequest) (*reliantv1.DaemonCommandResponse, error) {
	return m.SendDaemonCommandToDaemon(ctx, userID, "", req)
}

func (m *slowDaemonMgr) SendDaemonCommandToDaemon(ctx context.Context, userID, daemonID string, req *reliantv1.DaemonCommandRequest) (*reliantv1.DaemonCommandResponse, error) {
	select {
	case <-time.After(m.delay):
		return m.recordingDaemonMgr.SendDaemonCommandToDaemon(ctx, userID, daemonID, req)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *recordingDaemonMgr) IsDaemonOnline(context.Context, string) bool { return true }
func (m *recordingDaemonMgr) ListConnectedDaemons(string) []DaemonInfo    { return nil }
func (m *recordingDaemonMgr) SendToolRequest(context.Context, string, string, *ToolExecutionRequest) error {
	return nil
}
func (m *recordingDaemonMgr) SendToolRequestSync(context.Context, string, string, *ToolExecutionRequest) (*ToolExecutionResponse, error) {
	return nil, nil
}
func (m *recordingDaemonMgr) SendToolExecutionBackground(context.Context, string, string, string, string) error {
	return nil
}

func (m *recordingDaemonMgr) SendToolExecutionCancel(context.Context, string, string, string, string) error {
	return nil
}
func (m *recordingDaemonMgr) SendKillProcess(string, string, string) error { return nil }
func (m *recordingDaemonMgr) SendLoadProjectConfigs(context.Context, string, string, string, string) error {
	return nil
}
func (m *recordingDaemonMgr) SendWatchProjectConfigs(context.Context, string, string, string, bool) error {
	return nil
}
func (m *recordingDaemonMgr) SendTerminalInput(string, string, string, []byte) error { return nil }
func (m *recordingDaemonMgr) SendTerminalResize(string, string, string, uint32, uint32) error {
	return nil
}
func (m *recordingDaemonMgr) SubscribeTerminalOutput(string, string, string) (<-chan *TerminalOutputEvent, func(), error) {
	return nil, func() {}, nil
}
func (m *recordingDaemonMgr) SubscribeProcessOutput(string, string, string, bool) (<-chan *ProcessOutputEvent, func(), error) {
	return nil, func() {}, nil
}

// ---------------------------------------------------------------------------
// Minimal JetStream stubs — only the methods used by drainPendingCommands
// are implemented; the rest panic.
// ---------------------------------------------------------------------------

// stubMsg implements jetstream.Msg.
type stubMsg struct {
	data []byte
	// headers is what Headers() reports: the enqueuer's trace context, when
	// a test sets one.
	headers nats.Header
	// numDelivered is what Metadata() reports (1 == first delivery). Set by
	// tests that exercise the bounded-retry guard.
	numDelivered uint64
	mu           sync.Mutex
	acked        bool
	naked        bool
	termed       bool
}

func (m *stubMsg) Data() []byte    { return m.data }
func (m *stubMsg) Subject() string { return "" }
func (m *stubMsg) Reply() string   { return "" }
func (m *stubMsg) Headers() nats.Header {
	if m.headers != nil {
		return m.headers
	}
	return nats.Header{}
}
func (m *stubMsg) Ack() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.acked = true
	return nil
}
func (m *stubMsg) DoubleAck(context.Context) error { return nil }
func (m *stubMsg) Nak() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.naked = true
	return nil
}
func (m *stubMsg) NakWithDelay(time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.naked = true
	return nil
}
func (m *stubMsg) InProgress() error { return nil }
func (m *stubMsg) Term() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.termed = true
	return nil
}
func (m *stubMsg) TermWithReason(string) error { return nil }
func (m *stubMsg) Metadata() (*jetstream.MsgMetadata, error) {
	nd := m.numDelivered
	if nd == 0 {
		nd = 1 // JetStream reports 1 on the first delivery.
	}
	return &jetstream.MsgMetadata{NumDelivered: nd}, nil
}

func (m *stubMsg) wasTermed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.termed
}

func (m *stubMsg) wasAcked() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.acked
}

func (m *stubMsg) wasNaked() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.naked
}

// stubMessageBatch implements jetstream.MessageBatch.
type stubMessageBatch struct {
	msgs []jetstream.Msg
	err  error
}

func (b *stubMessageBatch) Messages() <-chan jetstream.Msg {
	ch := make(chan jetstream.Msg, len(b.msgs))
	for _, m := range b.msgs {
		ch <- m
	}
	close(ch)
	return ch
}

func (b *stubMessageBatch) Error() error { return b.err }

// stubConsumer implements jetstream.Consumer — only Fetch is used.
type stubConsumer struct {
	batches []jetstream.MessageBatch
	mu      sync.Mutex
	callIdx int
}

func (c *stubConsumer) Fetch(_ int, _ ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.callIdx >= len(c.batches) {
		return &stubMessageBatch{err: jetstream.ErrMsgIteratorClosed}, nil
	}
	b := c.batches[c.callIdx]
	c.callIdx++
	return b, nil
}

func (c *stubConsumer) FetchBytes(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
	panic("not implemented")
}
func (c *stubConsumer) FetchNoWait(int) (jetstream.MessageBatch, error) { panic("not implemented") }
func (c *stubConsumer) Consume(jetstream.MessageHandler, ...jetstream.PullConsumeOpt) (jetstream.ConsumeContext, error) {
	panic("not implemented")
}
func (c *stubConsumer) Messages(...jetstream.PullMessagesOpt) (jetstream.MessagesContext, error) {
	panic("not implemented")
}
func (c *stubConsumer) Next(...jetstream.FetchOpt) (jetstream.Msg, error) { panic("not implemented") }
func (c *stubConsumer) Info(context.Context) (*jetstream.ConsumerInfo, error) {
	return &jetstream.ConsumerInfo{Name: "stub-consumer"}, nil
}
func (c *stubConsumer) CachedInfo() *jetstream.ConsumerInfo { panic("not implemented") }

// stubStream implements jetstream.Stream — only consumer create/delete is used.
type stubStream struct {
	consumer         jetstream.Consumer
	createErr        error
	lastConsumerCfg  jetstream.ConsumerConfig
	deletedConsumers []string
	// idle makes Info report nothing queued for the subject.
	idle    bool
	infoErr error
	// consumerExists makes Consumer() find the durable instead of
	// ErrConsumerNotFound.
	consumerExists bool
	createCalls    int
}

func (s *stubStream) OrderedConsumer(_ context.Context, _ jetstream.OrderedConsumerConfig) (jetstream.Consumer, error) {
	return s.consumer, nil
}

// createErr, when set, is returned by CreateOrUpdateConsumer to simulate a
// consumer-creation failure (e.g. WorkQueue overlap on fast reconnect).
func (s *stubStream) CreateOrUpdateConsumer(_ context.Context, cfg jetstream.ConsumerConfig) (jetstream.Consumer, error) {
	s.createCalls++
	s.lastConsumerCfg = cfg
	if s.createErr != nil {
		return nil, s.createErr
	}
	return s.consumer, nil
}
func (s *stubStream) CreateConsumer(_ context.Context, _ jetstream.ConsumerConfig) (jetstream.Consumer, error) {
	return s.consumer, nil
}
func (s *stubStream) UpdateConsumer(context.Context, jetstream.ConsumerConfig) (jetstream.Consumer, error) {
	panic("not implemented")
}
func (s *stubStream) Consumer(context.Context, string) (jetstream.Consumer, error) {
	if s.consumerExists {
		return s.consumer, nil
	}
	return nil, jetstream.ErrConsumerNotFound
}
func (s *stubStream) DeleteConsumer(_ context.Context, name string) error {
	s.deletedConsumers = append(s.deletedConsumers, name)
	return nil
}
func (s *stubStream) PauseConsumer(context.Context, string, time.Time) (*jetstream.ConsumerPauseResponse, error) {
	panic("not implemented")
}
func (s *stubStream) ResumeConsumer(context.Context, string) (*jetstream.ConsumerPauseResponse, error) {
	panic("not implemented")
}
func (s *stubStream) ResetConsumer(context.Context, string) (*jetstream.ConsumerResetResponse, error) {
	panic("not implemented")
}
func (s *stubStream) ResetConsumerToSequence(context.Context, string, uint64) (*jetstream.ConsumerResetResponse, error) {
	panic("not implemented")
}
func (s *stubStream) ListConsumers(context.Context) jetstream.ConsumerInfoLister {
	panic("not implemented")
}
func (s *stubStream) ConsumerNames(context.Context) jetstream.ConsumerNameLister {
	panic("not implemented")
}
func (s *stubStream) UnpinConsumer(context.Context, string, string) error { panic("not implemented") }
func (s *stubStream) CreateOrUpdatePushConsumer(context.Context, jetstream.ConsumerConfig) (jetstream.PushConsumer, error) {
	panic("not implemented")
}
func (s *stubStream) CreatePushConsumer(context.Context, jetstream.ConsumerConfig) (jetstream.PushConsumer, error) {
	panic("not implemented")
}
func (s *stubStream) UpdatePushConsumer(context.Context, jetstream.ConsumerConfig) (jetstream.PushConsumer, error) {
	panic("not implemented")
}
func (s *stubStream) PushConsumer(context.Context, string) (jetstream.PushConsumer, error) {
	panic("not implemented")
}
func (s *stubStream) Info(context.Context, ...jetstream.StreamInfoOpt) (*jetstream.StreamInfo, error) {
	if s.infoErr != nil {
		return nil, s.infoErr
	}
	n := uint64(1)
	if s.idle {
		n = 0
	}
	return &jetstream.StreamInfo{State: jetstream.StreamState{Subjects: map[string]uint64{"daemon.pending.x": n}}}, nil
}
func (s *stubStream) CachedInfo() *jetstream.StreamInfo { panic("not implemented") }
func (s *stubStream) Purge(context.Context, ...jetstream.StreamPurgeOpt) error {
	panic("not implemented")
}
func (s *stubStream) GetMsg(context.Context, uint64, ...jetstream.GetMsgOpt) (*jetstream.RawStreamMsg, error) {
	panic("not implemented")
}
func (s *stubStream) GetLastMsgForSubject(context.Context, string) (*jetstream.RawStreamMsg, error) {
	panic("not implemented")
}
func (s *stubStream) DeleteMsg(context.Context, uint64) error       { panic("not implemented") }
func (s *stubStream) SecureDeleteMsg(context.Context, uint64) error { panic("not implemented") }

// stubJetStream implements jetstream.JetStream — only Stream is used.
type stubJetStream struct {
	stream    jetstream.Stream
	streamErr error
}

func (js *stubJetStream) Stream(_ context.Context, _ string) (jetstream.Stream, error) {
	if js.streamErr != nil {
		return nil, js.streamErr
	}
	return js.stream, nil
}

func (js *stubJetStream) AccountInfo(context.Context) (*jetstream.AccountInfo, error) {
	panic("not implemented")
}
func (js *stubJetStream) Conn() *nats.Conn                    { panic("not implemented") }
func (js *stubJetStream) Options() jetstream.JetStreamOptions { panic("not implemented") }
func (js *stubJetStream) CreateStream(context.Context, jetstream.StreamConfig) (jetstream.Stream, error) {
	panic("not implemented")
}
func (js *stubJetStream) UpdateStream(context.Context, jetstream.StreamConfig) (jetstream.Stream, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreateOrUpdateStream(context.Context, jetstream.StreamConfig) (jetstream.Stream, error) {
	panic("not implemented")
}
func (js *stubJetStream) DeleteStream(context.Context, string) error { panic("not implemented") }
func (js *stubJetStream) ListStreams(context.Context, ...jetstream.StreamListOpt) jetstream.StreamInfoLister {
	panic("not implemented")
}
func (js *stubJetStream) StreamNames(context.Context, ...jetstream.StreamListOpt) jetstream.StreamNameLister {
	panic("not implemented")
}
func (js *stubJetStream) StreamNameBySubject(context.Context, string) (string, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreateOrUpdateConsumer(context.Context, string, jetstream.ConsumerConfig) (jetstream.Consumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreateConsumer(context.Context, string, jetstream.ConsumerConfig) (jetstream.Consumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) UpdateConsumer(context.Context, string, jetstream.ConsumerConfig) (jetstream.Consumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) OrderedConsumer(context.Context, string, jetstream.OrderedConsumerConfig) (jetstream.Consumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) Consumer(context.Context, string, string) (jetstream.Consumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) DeleteConsumer(context.Context, string, string) error {
	panic("not implemented")
}
func (js *stubJetStream) PauseConsumer(context.Context, string, string, time.Time) (*jetstream.ConsumerPauseResponse, error) {
	panic("not implemented")
}
func (js *stubJetStream) ResumeConsumer(context.Context, string, string) (*jetstream.ConsumerPauseResponse, error) {
	panic("not implemented")
}
func (js *stubJetStream) ResetConsumer(context.Context, string, string) (*jetstream.ConsumerResetResponse, error) {
	panic("not implemented")
}
func (js *stubJetStream) ResetConsumerToSequence(context.Context, string, string, uint64) (*jetstream.ConsumerResetResponse, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreateOrUpdatePushConsumer(context.Context, string, jetstream.ConsumerConfig) (jetstream.PushConsumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreatePushConsumer(context.Context, string, jetstream.ConsumerConfig) (jetstream.PushConsumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) UpdatePushConsumer(context.Context, string, jetstream.ConsumerConfig) (jetstream.PushConsumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) PushConsumer(context.Context, string, string) (jetstream.PushConsumer, error) {
	panic("not implemented")
}
func (js *stubJetStream) Publish(context.Context, string, []byte, ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	panic("not implemented")
}
func (js *stubJetStream) PublishMsg(context.Context, *nats.Msg, ...jetstream.PublishOpt) (*jetstream.PubAck, error) {
	panic("not implemented")
}
func (js *stubJetStream) PublishAsync(string, []byte, ...jetstream.PublishOpt) (jetstream.PubAckFuture, error) {
	panic("not implemented")
}
func (js *stubJetStream) PublishMsgAsync(*nats.Msg, ...jetstream.PublishOpt) (jetstream.PubAckFuture, error) {
	panic("not implemented")
}
func (js *stubJetStream) PublishAsyncPending() int              { return 0 }
func (js *stubJetStream) PublishAsyncComplete() <-chan struct{} { return nil }
func (js *stubJetStream) CleanupPublisher()                     {}
func (js *stubJetStream) KeyValue(context.Context, string) (jetstream.KeyValue, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreateKeyValue(context.Context, jetstream.KeyValueConfig) (jetstream.KeyValue, error) {
	panic("not implemented")
}
func (js *stubJetStream) UpdateKeyValue(context.Context, jetstream.KeyValueConfig) (jetstream.KeyValue, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreateOrUpdateKeyValue(context.Context, jetstream.KeyValueConfig) (jetstream.KeyValue, error) {
	panic("not implemented")
}
func (js *stubJetStream) DeleteKeyValue(context.Context, string) error { panic("not implemented") }
func (js *stubJetStream) KeyValueStoreNames(context.Context) jetstream.KeyValueNamesLister {
	panic("not implemented")
}
func (js *stubJetStream) KeyValueStores(context.Context) jetstream.KeyValueLister {
	panic("not implemented")
}
func (js *stubJetStream) ObjectStore(context.Context, string) (jetstream.ObjectStore, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreateObjectStore(context.Context, jetstream.ObjectStoreConfig) (jetstream.ObjectStore, error) {
	panic("not implemented")
}
func (js *stubJetStream) UpdateObjectStore(context.Context, jetstream.ObjectStoreConfig) (jetstream.ObjectStore, error) {
	panic("not implemented")
}
func (js *stubJetStream) CreateOrUpdateObjectStore(context.Context, jetstream.ObjectStoreConfig) (jetstream.ObjectStore, error) {
	panic("not implemented")
}
func (js *stubJetStream) DeleteObjectStore(context.Context, string) error { panic("not implemented") }
func (js *stubJetStream) ObjectStoreNames(context.Context) jetstream.ObjectStoreNamesLister {
	panic("not implemented")
}
func (js *stubJetStream) ObjectStores(context.Context) jetstream.ObjectStoresLister {
	panic("not implemented")
}

// ---------------------------------------------------------------------------
// Helper
// ---------------------------------------------------------------------------

func newTestBridge(js jetstream.JetStream, mgr DaemonConnectionManager) *NATSToolBridge {
	ctx, cancel := context.WithCancel(context.Background())
	return &NATSToolBridge{
		nc:            nil,
		js:            js,
		mgr:           mgr,
		daemonSubs:    make(map[string][]*nats.Subscription),
		daemonCancels: make(map[string]context.CancelFunc),
		pollers:       make(map[string]*pendingPoller),
		ctx:           ctx,
		cancel:        cancel,
	}
}

// pendingDrainUser is the connection user the drain tests below drain as, and
// the owner makePendingMsg stamps.
const pendingDrainUser = "user-1"

func makePendingMsg(t *testing.T, requestID, commandType string, payload json.RawMessage, timeoutMs int32) *stubMsg {
	t.Helper()
	// Stamped for pendingDrainUser, the connection every drain test in this
	// file drains as; an unstamped message is never dispatched.
	data, err := json.Marshal(struct {
		RequestID   string          `json:"request_id"`
		CommandType string          `json:"command_type"`
		Payload     json.RawMessage `json:"payload"`
		TimeoutMs   int32           `json:"timeout_ms"`
		UserID      string          `json:"user_id"`
	}{requestID, commandType, payload, timeoutMs, pendingDrainUser})
	require.NoError(t, err)
	return &stubMsg{data: data}
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------

func TestDrainPendingCommands_NilJetStream(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	bridge := newTestBridge(nil, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Empty(t, mgr.commands)
}

func TestDrainPendingCommands_StreamNotFound(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	js := &stubJetStream{streamErr: jetstream.ErrStreamNotFound}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Empty(t, mgr.commands)
}

func TestDrainPendingCommands_StreamLookupError(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	js := &stubJetStream{streamErr: errors.New("connection refused")}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Empty(t, mgr.commands)
}

func TestDrainPendingCommands_NoPendingMessages(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Empty(t, mgr.commands)
}

func TestDrainPendingCommands_DispatchesPendingMessages(t *testing.T) {
	mgr := &recordingDaemonMgr{}

	msg1 := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{"url":"https://example.com/repo"}`), 30000)
	msg2 := makePendingMsg(t, "req-2", "git.pull", json.RawMessage(`{"branch":"main"}`), 15000)

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{
				msgs: []jetstream.Msg{msg1, msg2},
				err:  jetstream.ErrMsgIteratorClosed,
			},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()

	require.Len(t, mgr.commands, 2)

	assert.Equal(t, "req-1", mgr.commands[0].RequestId)
	assert.Equal(t, "git.clone", mgr.commands[0].CommandType)
	assert.Equal(t, int32(30000), mgr.commands[0].TimeoutMs)

	assert.Equal(t, "req-2", mgr.commands[1].RequestId)
	assert.Equal(t, "git.pull", mgr.commands[1].CommandType)
	assert.Equal(t, int32(15000), mgr.commands[1].TimeoutMs)
}

// A queued command belongs to the daemon whose queue it was drained from
// (daemon.pending.<daemonID>), and must run THERE. Dispatching by user ran it
// on the user's default daemon, which prefers a local machine over a cloud
// one: with a laptop connected, a clone queued for the cloud machine landed on
// the laptop.
func TestDrainPendingCommands_DispatchesToTheQueuesOwnDaemon(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{
				msgs: []jetstream.Msg{makePendingMsg(t, "clone:p:cloud-daemon", "git.clone", json.RawMessage(`{}`), 60000)},
				err:  jetstream.ErrMsgIteratorClosed,
			},
		},
	}
	bridge := newTestBridge(&stubJetStream{stream: &stubStream{consumer: consumer}}, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "cloud-daemon")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Equal(t, []string{"cloud-daemon"}, mgr.targets,
		"a drained command must be addressed to the daemon whose queue it came from, not the user's default")
}

func TestDrainPendingCommands_MessagesAreAcked(t *testing.T) {
	mgr := &recordingDaemonMgr{}

	msg1 := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 5000)
	msg2 := makePendingMsg(t, "req-2", "git.pull", json.RawMessage(`{}`), 5000)

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{
				msgs: []jetstream.Msg{msg1, msg2},
				err:  jetstream.ErrMsgIteratorClosed,
			},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	assert.True(t, msg1.wasAcked(), "msg1 should be acked after dispatch")
	assert.True(t, msg2.wasAcked(), "msg2 should be acked after dispatch")
}

// A transient dispatch failure must NOT ack (which would permanently drop the
// command under WorkQueue retention) — it Naks for JetStream redelivery.
func TestDrainPendingCommands_DispatchErrorNaksNotAcks(t *testing.T) {
	mgr := &recordingDaemonMgr{err: errors.New("daemon busy")}

	msg1 := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 5000)

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{
				msgs: []jetstream.Msg{msg1},
				err:  jetstream.ErrMsgIteratorClosed,
			},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	assert.False(t, msg1.wasAcked(), "msg must NOT be acked on transient dispatch error")
	assert.True(t, msg1.wasNaked(), "msg must be Nak'd for redelivery on dispatch error")
	// The consumer must survive so NumDelivered accounting persists.
	assert.Empty(t, stream.deletedConsumers,
		"consumer must not be deleted while messages are pending redelivery")
}

// After maxPendingCommandDeliveries the command is a poison message: ack it
// (drop) rather than loop forever.
func TestDrainPendingCommands_PoisonMessageDroppedAfterMaxDeliveries(t *testing.T) {
	mgr := &recordingDaemonMgr{err: errors.New("daemon busy")}

	msg1 := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 5000)
	msg1.numDelivered = maxPendingCommandDeliveries // already at the cap

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{
				msgs: []jetstream.Msg{msg1},
				err:  jetstream.ErrMsgIteratorClosed,
			},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	assert.True(t, msg1.wasAcked(), "poison msg should be acked (dropped) after max deliveries")
	assert.False(t, msg1.wasNaked(), "poison msg should not be Nak'd again")
}

// The drain retries a previously-failed command on the next connect and
// succeeds — the end-to-end redelivery path.
func TestDrainPendingCommands_SucceedsOnRetryAfterTransientFailure(t *testing.T) {
	// First drain: dispatch fails -> Nak, not acked.
	failMgr := &recordingDaemonMgr{err: errors.New("daemon busy")}
	msg := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 5000)

	firstConsumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream1 := &stubStream{consumer: firstConsumer}
	bridge1 := newTestBridge(&stubJetStream{stream: stream1}, failMgr)
	defer bridge1.cancel()
	bridge1.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	require.False(t, msg.wasAcked(), "first attempt must not ack")
	require.True(t, msg.wasNaked(), "first attempt must Nak")

	// Simulate JetStream redelivery on the next connect: same message, now
	// delivered a second time, daemon healthy.
	msg.mu.Lock()
	msg.naked = false
	msg.numDelivered = 2
	msg.mu.Unlock()

	okMgr := &recordingDaemonMgr{}
	secondConsumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream2 := &stubStream{consumer: secondConsumer}
	bridge2 := newTestBridge(&stubJetStream{stream: stream2}, okMgr)
	defer bridge2.cancel()
	bridge2.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	assert.True(t, msg.wasAcked(), "retry must ack on success")
	assert.False(t, msg.wasNaked(), "retry must not Nak on success")
	okMgr.mu.Lock()
	defer okMgr.mu.Unlock()
	require.Len(t, okMgr.commands, 1)
	assert.Equal(t, "git.clone", okMgr.commands[0].CommandType)
}

// A daemonID containing characters SanitizeSubject rewrites must still be
// drained end-to-end: the consumer FilterSubject must match the sanitized
// subject the enqueue side publishes to.
func TestDrainPendingCommands_SanitizesDaemonIDInFilterSubject(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	msg := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 5000)

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	// daemonID with a '.' and a '*' — both rewritten to '_' by the sanitizer.
	const rawID = "team.alpha*1 x"
	const wantToken = "team_alpha_1_x"

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, rawID)

	// The consumer must filter on the SANITIZED subject (matching what
	// EnqueueDaemonCommand / control-plane publish to), else the message
	// would never be delivered.
	assert.Equal(t, pendingSubjectPrefix+wantToken, stream.lastConsumerCfg.FilterSubject,
		"FilterSubject must use the sanitized daemonID")
	assert.Equal(t, sanitizePendingSubjectToken(rawID), wantToken,
		"sanitizer must rewrite '.', '*' and ' ' to '_'")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Len(t, mgr.commands, 1, "command must be dispatched despite special chars in daemonID")
	assert.True(t, msg.wasAcked())
}

// The drain consumer is long-lived: a drain never deletes it. Deleting per
// poll is the R3 raft churn that failed prod nats /healthz.
func TestDrainPendingCommands_NeverDeletesConsumer(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	msg := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 5000)
	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream := &stubStream{consumer: consumer}
	bridge := newTestBridge(&stubJetStream{stream: stream}, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	assert.Empty(t, stream.deletedConsumers)
	assert.Equal(t, "pending-drain-daemon-1", stream.lastConsumerCfg.Name)
	assert.True(t, msg.wasAcked())
}

// Nothing queued: the poll must not touch consumers at all.
func TestDrainPendingCommands_IdlePollCreatesNoConsumer(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	consumer := &stubConsumer{}
	stream := &stubStream{consumer: consumer, idle: true}
	bridge := newTestBridge(&stubJetStream{stream: stream}, mgr)
	defer bridge.cancel()

	for range 20 {
		bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")
	}

	assert.Zero(t, stream.createCalls)
	assert.Empty(t, stream.deletedConsumers)
	assert.Zero(t, consumer.callIdx, "no fetch when nothing is queued")
}

// An existing durable is attached to, not re-created.
func TestDrainPendingCommands_ReusesExistingConsumer(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	msg := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 5000)
	consumer := &stubConsumer{batches: []jetstream.MessageBatch{
		&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
	}}
	stream := &stubStream{consumer: consumer, consumerExists: true}
	bridge := newTestBridge(&stubJetStream{stream: stream}, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	assert.Zero(t, stream.createCalls)
	assert.True(t, msg.wasAcked())
}

// A failing stream-info read must not wedge delivery: fall through to the
// consumer path.
func TestDrainPendingCommands_InfoErrorStillDrains(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	msg := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 5000)
	consumer := &stubConsumer{batches: []jetstream.MessageBatch{
		&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
	}}
	stream := &stubStream{consumer: consumer, infoErr: errors.New("timeout")}
	bridge := newTestBridge(&stubJetStream{stream: stream}, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Len(t, mgr.commands, 1)
}

// When CreateOrUpdateConsumer fails, the drain gives up without dispatching.
func TestDrainPendingCommands_ConsumerCreateError(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	stream := &stubStream{createErr: errors.New("overlapping filter subject")}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Empty(t, mgr.commands)
}

func TestDrainPendingCommands_InvalidPayloadAcksAndContinues(t *testing.T) {
	mgr := &recordingDaemonMgr{}

	badMsg := &stubMsg{data: []byte("not json")}
	goodMsg := makePendingMsg(t, "req-2", "git.pull", json.RawMessage(`{}`), 5000)

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{
				msgs: []jetstream.Msg{badMsg, goodMsg},
				err:  jetstream.ErrMsgIteratorClosed,
			},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	assert.True(t, badMsg.wasAcked(), "invalid msg should be acked")
	assert.True(t, goodMsg.wasAcked(), "valid msg should be acked")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Len(t, mgr.commands, 1)
	assert.Equal(t, "req-2", mgr.commands[0].RequestId)
}

func TestDrainPendingCommands_MultipleFetchBatches(t *testing.T) {
	mgr := &recordingDaemonMgr{}

	msg1 := makePendingMsg(t, "req-1", "cmd-1", json.RawMessage(`{}`), 1000)
	msg2 := makePendingMsg(t, "req-2", "cmd-2", json.RawMessage(`{}`), 2000)

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{msgs: []jetstream.Msg{msg1}},
			&stubMessageBatch{
				msgs: []jetstream.Msg{msg2},
				err:  jetstream.ErrMsgIteratorClosed,
			},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Len(t, mgr.commands, 2)
	assert.Equal(t, "req-1", mgr.commands[0].RequestId)
	assert.Equal(t, "req-2", mgr.commands[1].RequestId)
}

// Reproduces the prod bug directly: a dispatched command (e.g. git.clone)
// that takes LONGER than the drain's fetch budget must still be allowed to
// complete. Before the fix, fetchCtx (meant only to bound the fetch loop)
// was also passed to SendDaemonCommand, so a slow command was cancelled the
// instant the fetch budget elapsed — exactly the "context deadline exceeded"
// seen in the daemon-gateway logs for git.clone, even though the daemon
// itself went on to finish the command.
func TestDrainPendingCommands_SlowDispatchOutlivesFetchBudget(t *testing.T) {
	orig := pendingDrainFetchBudget
	pendingDrainFetchBudget = 30 * time.Millisecond
	defer func() { pendingDrainFetchBudget = orig }()

	// Dispatch takes 3x the fetch budget — long enough that if fetchCtx were
	// still wired to SendDaemonCommand, ctx.Done() would fire first and the
	// mock would return ctx.Err() ("context deadline exceeded") instead of
	// completing.
	mgr := &slowDaemonMgr{delay: 90 * time.Millisecond}

	msg := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{"repo":"https://example.com/r.git"}`), 0)

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Len(t, mgr.commands, 1, "the slow command must still be dispatched and recorded as completed")
	assert.Equal(t, "git.clone", mgr.commands[0].CommandType)
	assert.True(t, msg.wasAcked(), "a command that completed successfully, even slowly, must be acked, not left for redelivery")
	assert.False(t, msg.wasNaked(), "must not be treated as a dispatch failure just because it outlived the fetch budget")
}

// The reason the 5s fetch budget exists in the first place: when there is
// nothing queued, the drain loop must return promptly rather than blocking
// for the full budget. This must not regress when fetchCtx is decoupled from
// dispatch.
func TestDrainPendingCommands_EmptyDrainReturnsPromptly(t *testing.T) {
	orig := pendingDrainFetchBudget
	// Far longer than the bound below, so a drain that blocked for the budget
	// fails the test however busy the machine is.
	pendingDrainFetchBudget = time.Minute
	defer func() { pendingDrainFetchBudget = orig }()

	mgr := &recordingDaemonMgr{}
	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	start := time.Now()
	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")
	elapsed := time.Since(start)

	assert.Less(t, elapsed, 30*time.Second,
		"an empty drain must return quickly, not block for the full fetch budget (%s)", elapsed)
	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Empty(t, mgr.commands)
}

// A pull that no consumer leader answers yet (503, nats.ErrNoResponders) is
// the normal state of a replicated consumer for a moment after it is created:
// the create response and the leader's pull subscription cross the cluster on
// different routes (see fetchFoundNoConsumerLeader). The drain must pull
// again, not give up with the command still queued until the next poll —
// the release-gate failure of the cluster test on 95415470b.
func TestDrainPendingCommands_RefetchesUntilTheConsumerLeaderAnswers(t *testing.T) {
	mgr := &recordingDaemonMgr{}
	msg := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{}`), 1000)
	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			&stubMessageBatch{err: nats.ErrNoResponders},
			&stubMessageBatch{err: nats.ErrNoResponders},
			&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream := &stubStream{consumer: consumer}
	bridge := newTestBridge(&stubJetStream{stream: stream}, mgr)
	defer bridge.cancel()

	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")

	assert.Equal(t, []string{"req-1"}, requestIDs(mgr), "delivered by the drain that created the consumer")
	assert.True(t, msg.wasAcked())
	assert.Equal(t, 1, stream.createCalls, "the consumer is created once; only the pull is repeated")
}

// A consumer leader that stays unreachable is not waited on past the fetch
// budget, and nothing is lost: the command is neither acked nor dispatched, so
// it stays on the WorkQueue stream for the next poll.
func TestDrainPendingCommands_UnreachableConsumerLeaderStopsAtTheFetchBudget(t *testing.T) {
	orig := pendingDrainFetchBudget
	pendingDrainFetchBudget = 200 * time.Millisecond
	defer func() { pendingDrainFetchBudget = orig }()

	mgr := &recordingDaemonMgr{}
	consumer := &noLeaderConsumer{}
	bridge := newTestBridge(&stubJetStream{stream: &stubStream{consumer: consumer}}, mgr)
	defer bridge.cancel()

	start := time.Now()
	bridge.drainPendingCommands(context.Background(), pendingDrainUser, "daemon-1")
	elapsed := time.Since(start)

	assert.Less(t, elapsed, pendingDrainFetchBudget+time.Second, "bounded by the fetch budget")
	assert.Greater(t, consumer.fetches.Load(), int32(1), "pulled again within the budget")
	assert.Empty(t, requestIDs(mgr))
}

// noLeaderConsumer answers every pull the way a member does before it has
// heard of the consumer leader's pull subscription.
type noLeaderConsumer struct {
	stubConsumer
	fetches atomic.Int32
}

func (c *noLeaderConsumer) Fetch(int, ...jetstream.FetchOpt) (jetstream.MessageBatch, error) {
	c.fetches.Add(1)
	return &stubMessageBatch{err: nats.ErrNoResponders}, nil
}

// TestPollPendingCommands_PicksUpCommandEnqueuedWhileAlreadyConnected is the
// direct test for the fire-and-forget design: control-plane's CloneRepo
// (gitcredential.svc.Clone) never sends a live NATS request — it only ever
// publishes to DAEMON_PENDING_COMMANDS and returns immediately, whether or
// not a daemon happens to already be connected at that moment. A
// connect-time-only drain would strand that command until the daemon's next
// reconnect. pollPendingCommands must pick it up on its next poll instead.
func TestPollPendingCommands_PicksUpCommandEnqueuedWhileAlreadyConnected(t *testing.T) {
	origInterval := pendingCommandPollInterval
	pendingCommandPollInterval = 20 * time.Millisecond
	defer func() { pendingCommandPollInterval = origInterval }()

	mgr := &recordingDaemonMgr{}
	msg := makePendingMsg(t, "req-1", "git.clone", json.RawMessage(`{"repo":"https://example.com/r.git"}`), 0)

	consumer := &stubConsumer{
		batches: []jetstream.MessageBatch{
			// First drain (at "connect"): nothing queued yet — this models
			// the command being enqueued AFTER the daemon already connected.
			&stubMessageBatch{err: jetstream.ErrMsgIteratorClosed},
			// A later poll: the command has since been published.
			&stubMessageBatch{msgs: []jetstream.Msg{msg}, err: jetstream.ErrMsgIteratorClosed},
		},
	}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})
	go func() {
		bridge.pollPendingCommands(ctx, pendingDrainUser, "daemon-1")
		close(done)
	}()

	require.Eventually(t, func() bool {
		mgr.mu.Lock()
		defer mgr.mu.Unlock()
		return len(mgr.commands) == 1
	}, 30*time.Second, 10*time.Millisecond,
		"a command enqueued after connect must still be dispatched, without waiting for a reconnect")

	cancel()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("pollPendingCommands did not exit after its context was cancelled")
	}

	mgr.mu.Lock()
	defer mgr.mu.Unlock()
	require.Len(t, mgr.commands, 1)
	assert.Equal(t, "git.clone", mgr.commands[0].CommandType)
}

// TestPollPendingCommands_StopsWhenContextCancelled guards against a leaked
// polling goroutine outliving a disconnected daemon.
func TestPollPendingCommands_StopsWhenContextCancelled(t *testing.T) {
	origInterval := pendingCommandPollInterval
	pendingCommandPollInterval = 5 * time.Millisecond
	defer func() { pendingCommandPollInterval = origInterval }()

	mgr := &recordingDaemonMgr{}
	// Every Fetch call returns "nothing queued" forever — stubConsumer.Fetch
	// falls back to ErrMsgIteratorClosed once its (empty) batch list is
	// exhausted, which is immediately.
	consumer := &stubConsumer{}
	stream := &stubStream{consumer: consumer}
	js := &stubJetStream{stream: stream}
	bridge := newTestBridge(js, mgr)
	defer bridge.cancel()

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan struct{})
	go func() {
		bridge.pollPendingCommands(ctx, pendingDrainUser, "daemon-1")
		close(done)
	}()

	// Let it poll a few times, then cancel and confirm it actually exits
	// rather than looping forever on a dead context.
	time.Sleep(30 * time.Millisecond)
	cancel()

	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatal("pollPendingCommands did not exit after its context was cancelled")
	}
}
