package runstart

import (
	"context"

	"google.golang.org/protobuf/proto"
)

// Options are what an in-process caller of reliant.v1's RunService.Start asks
// beyond its StartRunRequest: reliant.engine.v1's EngineRunService.StartRun
// delegates there. The zero value is RunService.StartRun's own behavior.
type Options struct {
	// Keyed is the request the idempotency key is bound to: the key's hash
	// is taken over it (RequestHash) instead of over the StartRunRequest, so
	// a caller whose own request carries more (reliant.engine.v1's end_user
	// and metadata) has a retry that differs in those refused. Nil is the
	// StartRunRequest.
	Keyed proto.Message
	// NoMachine starts the run with no machine by design
	// (StartChatRequest.no_machine).
	NoMachine bool
	// DaemonID runs the run's tools on this daemon of the caller's
	// (StartChatRequest.daemon_id).
	DaemonID string
	// EndUserID attributes the run's new chat, and so the run, to a Reliant
	// Engine end user (engine_end_users.id): the id endusers.Service.Resolve
	// returned for the caller's org, never one a request named unchecked.
	// Headless starts only (no session_id). "" attributes nothing.
	EndUserID string
	// ProjectID hosts the run's new chat. Headless starts only. "" picks the
	// caller's most recently active project they may write (RunService's
	// default); reliant.engine.v1's StartRun always names one: the app's
	// hidden app project, or the project its request names.
	ProjectID string
	// CatalogPin pins the run to a published workflow version
	// (db.PublishedCatalogPin, from workflowcatalog.Resolver.Resolve), which
	// is then its definition: admission, inputs and every load of the run
	// read that version's bundle. Headless starts only. "" resolves the
	// workflow as reliant.v1 does.
	CatalogPin string
	// EngineAppID attributes the run's new chat to the Reliant Engine app
	// (the calling service account's user id) that started it
	// (chats.engine_app_id), for metering. Headless starts only.
	EngineAppID string

	// Admit, when set, is asked once the start is known to be a NEW one —
	// after the idempotency key claims it, or at once for an unkeyed start —
	// and before anything is created. An error refuses the start as it is
	// (the key is released, so a retry asks again). A replay of a run the
	// key is already bound to never asks it: that run was admitted when it
	// started. reliant.engine.v1's StartRun admits the run's org here
	// (internal/engineadmission).
	Admit func(ctx context.Context) error

	// Prepare resolves mutable launch state only for a new start, after keyed
	// replay/conflict resolution. It returns the launch options and workflow.
	Prepare func(context.Context, Options) (Options, string, error)
}
