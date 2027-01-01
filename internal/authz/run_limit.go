// Copyright (c) 2025 Reliant Labs
package authz

import (
	"context"
	"errors"
)

// RunLimit is whether what a chat's runs may do is limited as an end user's,
// and for which end user. It decides what a run may do, never whom it is
// billed or attributed to (ChatEndUser).
type RunLimit struct {
	Limited bool
	// EndUserID is "" when the limit names none: a run started from the runs
	// of more than one, or of one that was not recorded.
	EndUserID string
}

// LaunchLimit reads the limit the launch of one chat's run put on it: the
// event that started a run from an end user's run marks it
// (runevents.LaunchEndUserMark).
type LaunchLimit func(context.Context) (RunLimit, error)

type launchLimitKey struct{}

// noLaunch is why a context's calls have no launch to read.
type noLaunch string

// ErrLimitNotSaid is what asking for the launch limit answers on a context that
// says nothing of one. A path that runs a tool states it: how to read it
// (WithLaunchLimit), or that there is no launch to read (WithNoLaunch). One
// that states neither is not known to be unlimited, so a caller treats it as a
// limit that cannot be read.
var ErrLimitNotSaid = errors.New("authz: nothing says how this run was launched")

// WithLaunchLimit returns ctx saying how to read the launch limit of the chat
// the calls on it are made for. It is read only when something asks.
func WithLaunchLimit(ctx context.Context, read LaunchLimit) context.Context {
	return context.WithValue(ctx, launchLimitKey{}, read)
}

// WithNoLaunch returns ctx saying no launch limits its calls, and why.
func WithNoLaunch(ctx context.Context, why string) context.Context {
	return context.WithValue(ctx, launchLimitKey{}, noLaunch(why))
}

// ContextLimit is the launch limit of the chat ctx's calls are made for, and
// ErrLimitNotSaid when ctx says nothing of one. LimitOf is the whole answer;
// this is for a caller that already knows its chat has no end user of its own.
func ContextLimit(ctx context.Context) (RunLimit, error) {
	switch said := ctx.Value(launchLimitKey{}).(type) {
	case LaunchLimit:
		return said(ctx)
	case noLaunch:
		return RunLimit{}, nil
	}
	return RunLimit{}, ErrLimitNotSaid
}

// LimitOf is the limit on what chat's runs may do: the end user it was started
// for, else what its launch marked (WithLaunchLimit, for this chat). A limit
// that cannot be read, or that nothing states, is an error, which a caller
// never takes for no limit.
func LimitOf[C chatRecord](ctx context.Context, chat C) (RunLimit, error) {
	if endUser := ChatEndUser(chat); endUser != "" {
		return RunLimit{Limited: true, EndUserID: endUser}, nil
	}
	return ContextLimit(ctx)
}
