// Copyright (c) 2026 Reliant Labs

package app

import (
	"context"

	"github.com/reliant-labs/forge/pkg/orm"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/handlers/inbox"
	"github.com/reliant-labs/reliant/internal/notify"
	"github.com/reliant-labs/reliant/internal/notify/pushchannel"
	"github.com/reliant-labs/reliant/internal/notify/slackchannel"
	"github.com/reliant-labs/reliant/internal/orgs"
	"github.com/reliant-labs/reliant/internal/store"
)

// Notifications tells people outside the app what waits in their Inbox
// (internal/notify). Every replica runs it; they share the work in the
// database.
type Notifications struct {
	dispatcher notify.Service
}

// NotificationsDeps is the Inbox that is read, the orgs its items are in, and
// where settings and what was sent are kept.
type NotificationsDeps struct {
	DB     orm.Context
	Inbox  *inbox.Service
	Orgs   *orgs.Resolver
	Slack  slackchannel.Service
	Push   pushchannel.Service
	Config *configv1.NotificationsConfig
}

// NewNotifications is the notification loop. A person who turned no channel on
// is never read about or sent anything. Without a key to send push with there is
// no push channel: a person who has it on is then not looked at for it at all.
//
//forge:root-only api
func NewNotifications(d NotificationsDeps) (*Notifications, error) {
	channels := []notify.Channel{d.Slack}
	if d.Push.Available() {
		channels = append(channels, d.Push)
	}
	dispatcher, err := notify.NewInstrumented(notify.Deps{
		Inbox:    d.Inbox,
		Orgs:     d.Orgs,
		Settings: store.NewNotificationChannelExtStore(d.DB),
		Items:    store.NewNotificationItemExtStore(d.DB),
		Messages: store.NewNotificationMessageExtStore(d.DB),
		Config:   d.Config,
		Channels: channels,
	})
	if err != nil {
		return nil, err
	}
	return &Notifications{dispatcher: dispatcher}, nil
}

// Run sends what is due until ctx ends.
func (n *Notifications) Run(ctx context.Context) error { return n.dispatcher.Run(ctx) }
