// Copyright (c) 2026 Reliant Labs
package pushchannel

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/testkit"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/webpush"
)

var message = notify.Message{
	ID: "msg-1", Reason: notify.ReasonNow, OrgID: "org-1",
	Title: "An agent is waiting for your answer",
	Lines: []notify.Line{{Text: "Approval needed: the private name", Path: "/o/org-1/c/chat-1"}},
	Path:  "/o/org-1/c/chat-1", URL: "https://reliant.example/o/org-1/c/chat-1",
}

// channelWith answers each device by its id: the status is the id up to "-".
func channelWith(t *testing.T, ids ...string) (Service, *MockDevices, *MockSender) {
	t.Helper()
	devices := &MockDevices{
		ListPushDevicesFunc: func(_ context.Context, userID, key string) ([]*core.PushDevice, error) {
			require.Equal(t, "user-1", userID)
			require.Equal(t, "server-key", key)
			var out []*core.PushDevice
			for _, id := range ids {
				out = append(out, &core.PushDevice{ID: id, Endpoint: "endpoint-of:" + id, P256dh: "p", Auth: "a"})
			}
			return out, nil
		},
		MarkPushDeviceSentFunc: func(context.Context, string, string, time.Time) error { return nil },
		DropGonePushDeviceFunc: func(context.Context, *core.PushDevice) error { return nil },
	}
	sender := &MockSender{
		PublicKeyFunc: func() string { return "server-key" },
		SendFunc: func(_ context.Context, sub webpush.Subscription, _ webpush.Message) webpush.Result {
			status, _, _ := strings.Cut(strings.TrimPrefix(sub.Endpoint, "endpoint-of:"), "-")
			r := webpush.Result{Status: webpush.Status(status)}
			if r.Status != webpush.Accepted {
				r.Err = errors.New("the push service said " + status)
			}
			if r.Status == webpush.RateLimited {
				r.RetryAfter = time.Minute
			}
			return r
		},
	}
	svc, err := New(Deps{Logger: testkit.Logger(t), Devices: devices, Sender: sender})
	require.NoError(t, err)
	return svc, devices, sender
}

func TestSend_OneErrorForAllDevices(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		devices []string
		accept  bool
		problem notify.Problem // "": may have been sent
	}{
		"no devices":                     {problem: notify.ProblemNotConnected},
		"one accepted":                   {devices: []string{"uncertain-1", "gone-1", "accepted-1", "rejected-1"}, accept: true},
		"one may have it":                {devices: []string{"rate_limited-1", "uncertain-1", "unreached-1"}},
		"all ended":                      {devices: []string{"gone-1", "gone-2"}, problem: notify.ProblemNotConnected},
		"ended or asked to wait":         {devices: []string{"gone-1", "rate_limited-1", "rejected-1"}, problem: notify.ProblemRateLimited},
		"could not be reached":           {devices: []string{"rejected-1", "unreached-1"}, problem: notify.ProblemUnavailable},
		"refused":                        {devices: []string{"gone-1", "rejected-1"}, problem: notify.ProblemRejected},
		"more devices than run together": {devices: []string{"gone-1", "gone-2", "gone-3", "gone-4", "gone-5", "gone-6", "accepted-1"}, accept: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			svc, _, sender := channelWith(t, tc.devices...)
			err := svc.Send(context.Background(), notify.Recipient{UserID: "user-1"}, message)
			require.Equal(t, len(tc.devices), sender.CallCount("Send"), "each device once")
			if tc.accept {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			not, ok := notify.AsNotSent(err)
			require.Equal(t, tc.problem != "", ok)
			if !ok {
				return
			}
			require.Equal(t, tc.problem, not.Problem)
			if tc.problem == notify.ProblemRateLimited {
				require.Equal(t, time.Minute, not.RetryAfter)
			}
		})
	}
}

// What leaves is the id, the title and the path; the lines name things a lock
// screen should not.
func TestSend_LeavesTheLinesOut(t *testing.T) {
	t.Parallel()
	svc, _, sender := channelWith(t, "accepted-1")
	require.NoError(t, svc.Send(context.Background(), notify.Recipient{UserID: "user-1"}, message))
	sent := sender.SendCalls()[0].M
	var fields map[string]any
	require.NoError(t, json.Unmarshal(sent.Payload, &fields))
	require.Equal(t, map[string]any{"id": "msg-1", "title": message.Title, "path": "/o/org-1/c/chat-1"}, fields)
	require.Equal(t, webpush.UrgencyHigh, sent.Urgency)
	require.Equal(t, ttl, sent.TTL)

	// A path's query arrives as it was.
	digest := message
	digest.Reason, digest.Path = notify.ReasonDigest, "/o/org-1/inbox?projects=all&focus=a"
	require.NoError(t, svc.Send(context.Background(), notify.Recipient{UserID: "user-1"}, digest))
	sent = sender.SendCalls()[1].M
	require.Equal(t, webpush.UrgencyNormal, sent.Urgency)
	require.NoError(t, json.Unmarshal(sent.Payload, &fields))
	require.Equal(t, digest.Path, fields["path"])
}

// The longest title and path a message may hold fit one push.
func TestPayloadFits(t *testing.T) {
	t.Parallel()
	body, err := json.Marshal(payload{ID: strings.Repeat("i", 64), Title: strings.Repeat("\u2028", notify.MaxTitle), Path: "/" + strings.Repeat("p", 2048)})
	require.NoError(t, err)
	require.Less(t, len(body), webpush.MaxPayload)
}

// A device that has ended is dropped, and one that accepted is marked, even
// when the caller has given up by the time its push service answers.
func TestSend_RecordsWhatBecameOfEachDevice(t *testing.T) {
	t.Parallel()
	svc, devices, _ := channelWith(t, "gone-1", "accepted-1", "uncertain-1")
	ctx, cancel := context.WithCancel(context.Background())
	devices.DropGonePushDeviceFunc = func(ctx context.Context, _ *core.PushDevice) error { return ctx.Err() }
	cancel()
	require.NoError(t, svc.Send(ctx, notify.Recipient{UserID: "user-1"}, message))
	require.Equal(t, 1, devices.CallCount("DropGonePushDevice"))
	require.Equal(t, "gone-1", devices.DropGonePushDeviceCalls()[0].D.ID)
	require.Equal(t, 1, devices.CallCount("MarkPushDeviceSent"))
	require.Equal(t, "accepted-1", devices.MarkPushDeviceSentCalls()[0].ID)
}

func TestSend_UnavailableWithoutAKey(t *testing.T) {
	t.Parallel()
	svc, devices, sender := channelWith(t, "accepted-1")
	sender.PublicKeyFunc = func() string { return "" }
	not, ok := notify.AsNotSent(svc.Send(context.Background(), notify.Recipient{UserID: "user-1"}, message))
	require.True(t, ok)
	require.Equal(t, notify.ProblemUnavailable, not.Problem)
	require.Zero(t, devices.CallCount("ListPushDevices"))
}
