// Copyright (c) 2026 Reliant Labs

// Package pushchannel is the push notification channel (notify.ChannelPush):
// it sends a message to every browser and phone its person turned
// notifications on in, and drops the ones whose subscription has ended.
//
// What leaves is the message's id, title and path. Not its lines: a lock
// screen is read by whoever holds the phone.
package pushchannel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/webpush"
)

const (
	// ttl is how long a push service keeps a message for a device that is off:
	// a day, after which what it was about is old news. A test is about now.
	ttl     = 24 * time.Hour
	testTTL = 5 * time.Minute
	// maxParallel is how many of a person's devices are sent to at once.
	maxParallel = 5
	// recordTimeout bounds writing down what became of a send, which outlives
	// a caller that gave up: an ended device must still be dropped.
	recordTimeout = 5 * time.Second
)

// Deps holds the channel's collaborators.
type Deps struct {
	Logger  *slog.Logger
	Devices Devices
	Sender  Sender
	// Now is the clock; nil is time.Now.
	//
	// forge:optional-dep
	Now func() time.Time
}

// payload is what the service worker reads
// (frontends/web/public/push-notifications/sw.js). A worker already installed
// in a browser reads what a newer server sends, so fields are only added.
type payload struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Path  string `json:"path"`
}

//forge:contract
type service struct {
	logger  *slog.Logger
	devices Devices
	sender  Sender
	now     func() time.Time
}

// The dispatcher sends through the contract every channel implements.
var _ notify.Channel = (*service)(nil)

// New builds the channel.
//
// forge:constructor
func New(deps Deps) (Service, error) {
	if deps.Logger == nil || deps.Devices == nil || deps.Sender == nil {
		return nil, errors.New("pushchannel: Logger, Devices and Sender are required")
	}
	s := &service{logger: deps.Logger, devices: deps.Devices, sender: deps.Sender, now: time.Now}
	if deps.Now != nil {
		s.now = deps.Now
	}
	return s, nil
}

// Name is notify.ChannelPush.
func (s *service) Name() notify.ChannelName { return notify.ChannelPush }

// Available is whether this server has a key to send with.
func (s *service) Available() bool { return s.sender.PublicKey() != "" }

// HasDevice is whether the person has a device this server can send to.
func (s *service) HasDevice(ctx context.Context, userID string) (bool, error) {
	key := s.sender.PublicKey()
	if key == "" {
		return false, nil
	}
	devices, err := s.devices.ListPushDevices(ctx, userID, key)
	return len(devices) > 0, err
}

// Send sends m to each of the person's devices once. The error is
// notify.Channel's: nil when one device's push service accepted it, NotSent
// when certainly none did.
func (s *service) Send(ctx context.Context, to notify.Recipient, m notify.Message) error {
	key := s.sender.PublicKey()
	if key == "" {
		return &notify.NotSent{Problem: notify.ProblemUnavailable, Err: webpush.ErrUnavailable}
	}
	devices, err := s.devices.ListPushDevices(ctx, to.UserID, key)
	if err != nil {
		return &notify.NotSent{Problem: notify.ProblemUnavailable, Err: err}
	}
	results := make([]webpush.Result, len(devices))
	var wg sync.WaitGroup
	slots := make(chan struct{}, maxParallel)
	for i, d := range devices {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			results[i] = s.SendToDevice(ctx, d, m)
		})
	}
	wg.Wait()
	return outcome(results)
}

// outcome is one error for all of a person's devices. Whatever may have
// arrived outranks what certainly did not: claiming NotSent for it would have
// the message sent twice.
func outcome(results []webpush.Result) error {
	byStatus := map[webpush.Status]webpush.Result{}
	for _, r := range results {
		if prev, ok := byStatus[r.Status]; ok && prev.RetryAfter >= r.RetryAfter {
			continue
		}
		byStatus[r.Status] = r
	}
	if _, ok := byStatus[webpush.Accepted]; ok {
		return nil
	}
	if r, ok := byStatus[webpush.Uncertain]; ok {
		return fmt.Errorf("pushchannel: a device may have got it: %w", r.Err)
	}
	if r, ok := byStatus[webpush.RateLimited]; ok {
		return &notify.NotSent{Problem: notify.ProblemRateLimited, RetryAfter: r.RetryAfter, Err: r.Err}
	}
	if r, ok := byStatus[webpush.Unreached]; ok {
		return &notify.NotSent{Problem: notify.ProblemUnavailable, Err: r.Err}
	}
	if r, ok := byStatus[webpush.Rejected]; ok {
		return &notify.NotSent{Problem: notify.ProblemRejected, Err: r.Err}
	}
	// No devices, or every one of them has ended.
	return &notify.NotSent{Problem: notify.ProblemNotConnected}
}

// SendToDevice sends m to one device, records that it was accepted, and drops
// the device if its subscription has ended.
func (s *service) SendToDevice(ctx context.Context, d *core.PushDevice, m notify.Message) webpush.Result {
	body, err := json.Marshal(payload{ID: m.ID, Title: m.Title, Path: m.Path})
	if err != nil {
		return webpush.Result{Status: webpush.Rejected, Err: err}
	}
	msg := webpush.Message{Payload: body, TTL: ttl, Urgency: webpush.UrgencyHigh}
	switch m.Reason {
	case notify.ReasonDigest:
		msg.Urgency = webpush.UrgencyNormal
	case notify.ReasonTest:
		msg.TTL = testTTL
	}
	r := s.sender.Send(ctx, webpush.Subscription{Endpoint: d.Endpoint, P256dh: d.P256dh, Auth: d.Auth}, msg)

	rec, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	switch r.Status {
	case webpush.Accepted:
		err = s.devices.MarkPushDeviceSent(rec, d.ID, d.Endpoint, s.now().UTC())
	case webpush.Gone:
		s.logger.InfoContext(ctx, "push device dropped: its subscription has ended", "device_id", d.ID, "code", r.Code)
		err = s.devices.DropGonePushDevice(rec, d)
	default:
		s.logger.WarnContext(ctx, "push message not accepted", "device_id", d.ID, "message_id", m.ID, "status", r.Status, "error", r.Err)
	}
	if err != nil {
		s.logger.WarnContext(ctx, "could not record what became of a push message", "device_id", d.ID, "error", err)
	}
	return r
}
