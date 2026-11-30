package streaming

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
)

// recheckLogs collects JSON log lines at every level. A handler may log from
// its own goroutine, so every access goes through the lock.
type recheckLogs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (c *recheckLogs) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.Write(p)
}

// levelsOf is the level of every record whose message is msg.
func (c *recheckLogs) levelsOf(msg string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var levels []string
	scanner := bufio.NewScanner(strings.NewReader(c.buf.String()))
	for scanner.Scan() {
		var record map[string]any
		if json.Unmarshal(scanner.Bytes(), &record) == nil && record["msg"] == msg {
			levels = append(levels, fmt.Sprint(record["level"]))
		}
	}
	return levels
}

// captureRecheckLogs routes the process logger into a recheckLogs for one
// test. It swaps the process-wide default, so callers must not call
// t.Parallel.
func captureRecheckLogs(t *testing.T) *recheckLogs {
	t.Helper()
	logs := &recheckLogs{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return logs
}

const (
	recheckEndedMsg  = LOG_PREFIX_STREAM_CHAT + " Stream ended during its access re-check"
	recheckFailedMsg = LOG_PREFIX_STREAM_CHAT + " Could not re-read the chat; ending its stream"
)

// A client that disconnects while the stream's access re-check is reading
// the chat ends the stream as canceled, logged at debug: prod reported each
// such race as a server Unavailable at ERROR (the read failed with "get
// chats by id: context canceled").
func TestRecheckChatRow_ClientGoneDuringReadIsCanceled(t *testing.T) {
	logs := captureRecheckLogs(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rows := &MockChatRows{GetChatRowFunc: func(ctx context.Context, _ string) (*db.ChatRow, error) {
		cancel() // the client goes away while the read is in flight
		return nil, fmt.Errorf("failed to get chat: get chats by id: %w", ctx.Err())
	}}
	svc := &Service{deps: Deps{ChatRows: rows}}

	chat, err := svc.recheckChatRow(ctx, raceTestUserID, raceTestChatID)
	require.Nil(t, chat)
	require.Equal(t, connect.CodeCanceled, svcerr.Code(err), "a client gone mid re-check is canceled: %v", err)
	require.Equal(t, []string{"DEBUG"}, logs.levelsOf(recheckEndedMsg))
	require.Empty(t, logs.levelsOf(recheckFailedMsg), "a client gone is not a failed read")
}

// A stream whose deadline passed during the re-check ends as
// DeadlineExceeded, not Unavailable.
func TestRecheckChatRow_DeadlinePassedDuringReadIsDeadlineExceeded(t *testing.T) {
	logs := captureRecheckLogs(t)
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()
	rows := &MockChatRows{GetChatRowFunc: func(ctx context.Context, _ string) (*db.ChatRow, error) {
		return nil, fmt.Errorf("read the chat's project: %w", ctx.Err())
	}}
	svc := &Service{deps: Deps{ChatRows: rows}}

	_, err := svc.recheckChatRow(ctx, raceTestUserID, raceTestChatID)
	require.Equal(t, connect.CodeDeadlineExceeded, svcerr.Code(err), "%v", err)
	require.Equal(t, []string{"DEBUG"}, logs.levelsOf(recheckEndedMsg))
	require.Empty(t, logs.levelsOf(recheckFailedMsg))
}

// A read that fails while the stream is live still fails closed, as
// Unavailable with a warning: the client reopens and the open decides.
func TestRecheckChatRow_ReadFailureOnALiveStreamIsUnavailable(t *testing.T) {
	logs := captureRecheckLogs(t)
	rows := &MockChatRows{GetChatRowFunc: func(context.Context, string) (*db.ChatRow, error) {
		return nil, errors.New("get chats by id: connection refused")
	}}
	svc := &Service{deps: Deps{ChatRows: rows}}

	_, err := svc.recheckChatRow(context.Background(), raceTestUserID, raceTestChatID)
	require.Equal(t, connect.CodeUnavailable, svcerr.Code(err), "%v", err)
	require.Equal(t, []string{"WARN"}, logs.levelsOf(recheckFailedMsg))
	require.Empty(t, logs.levelsOf(recheckEndedMsg))
}

// A live stream's re-check still ends a stream whose chat is gone as
// NotFound, and returns the row as it is now otherwise.
func TestRecheckChatRow_NotFoundAndFound(t *testing.T) {
	gone := &Service{deps: Deps{ChatRows: &MockChatRows{GetChatRowFunc: func(context.Context, string) (*db.ChatRow, error) {
		return nil, svcerr.NotFound("chat")
	}}}}
	_, err := gone.recheckChatRow(context.Background(), raceTestUserID, raceTestChatID)
	require.Equal(t, connect.CodeNotFound, svcerr.Code(err), "%v", err)

	row := &db.ChatRow{ID: raceTestChatID, UserID: raceTestUserID}
	found := &Service{deps: Deps{ChatRows: &MockChatRows{GetChatRowFunc: func(context.Context, string) (*db.ChatRow, error) {
		return row, nil
	}}}}
	chat, err := found.recheckChatRow(context.Background(), raceTestUserID, raceTestChatID)
	require.NoError(t, err)
	require.Same(t, row, chat)
}
