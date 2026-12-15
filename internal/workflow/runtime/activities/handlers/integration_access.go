// Copyright (c) 2025 Reliant Labs
package handlers

import (
	"context"
	"log/slog"
	"time"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/integrations/namedconn"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// integrationAvailabilityTimeout bounds asking whether the run's owner can use
// its integrations. For GitHub on a hosted deployment that is a control-plane
// round trip, and a slow one must cost the turn its integration tools, not
// the turn.
const integrationAvailabilityTimeout = 5 * time.Second

// usableIntegrations asks which of the connection-gated integrations a
// declaration reaches the run's owner can authenticate now. The answer is the
// capability resolver's UsableIntegrations input: an integration that needs a
// connection (GitHub, Slack, Gmail, Twilio) is offered — handed to the model
// or reachable through load_tool — only when its owner has a usable one, or a
// delegated authority serves it; one that needs none (http__request) is never
// gated. tag:integration and "*" keep their meaning: every integration tool
// this owner can use.
//
// Availability is asked of the credential source the tools execute through,
// for the run they would execute in, so "offered" and "will authenticate" are
// one answer rather than two that can drift. It fails closed — no source, an
// unknown owner, or a source that cannot answer leaves the integration out of
// the answer, and the resolver withholds every integration not in it.
//
// An integration the node names a connection for (its `connections`
// argument, named) is asked about THAT connection and nothing else
// (ToolsFactory.UsableNamedConnections): its tools are bound to it, so the
// owner's default connection or a delegated authority deciding whether they
// are offered would offer tools whose every call fails, or withhold tools an
// org connection could serve (a Reliant Engine app's service account has no
// connection of its own).
//
// A declaration that cannot reach any gated tool never asks.
func usableIntegrations(ctx context.Context, factory *tools.ToolsFactory, chat *db.Chat, thread string, access tools.ToolAccess, named map[string]string) map[string]bool {
	reached := tools.ReachedGatedIntegrations(access)
	if len(reached) == 0 || factory == nil {
		return nil
	}
	var owners []string
	pinned := map[string]string{}
	for _, id := range reached {
		if conn := named[id]; conn != "" {
			pinned[id] = conn
		} else {
			owners = append(owners, id)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, integrationAvailabilityTimeout)
	defer cancel()
	usable := map[string]bool{}
	if len(owners) > 0 {
		got, err := factory.UsableIntegrations(ctx, chat.ID, thread, owners)
		if err != nil {
			slog.WarnContext(ctx, "[CallLLM] Could not establish which integrations the run's owner can use; withholding the rest",
				"chatID", chat.ID, "thread", thread, "integrations", owners, "usable", got, "error", err)
		}
		for id, ok := range got {
			usable[id] = ok
		}
	}
	if len(pinned) > 0 {
		got, err := factory.UsableNamedConnections(ctx, chat.ID, thread, pinned)
		if err != nil {
			slog.WarnContext(ctx, "[CallLLM] Could not establish whether the connections this node names are usable; withholding their tools",
				"chatID", chat.ID, "thread", thread, "named", pinned, "usable", got, "error", err)
		}
		for id, ok := range got {
			usable[id] = ok
		}
	}
	return usable
}

// namedConnections is the connections a call_llm node names for its
// integration tools: its resolved `connections` argument, which
// EvaluateNodeConfig has already normalized to non-empty connection ids (and
// expanded into the tools' `connection` bindings). Nil when it names none.
func namedConnections(args *reliantv1.CallLLMArgs) map[string]string {
	if len(args.GetConnections()) == 0 {
		return nil
	}
	named, err := namedconn.FromValues(args.GetConnections())
	if err != nil {
		// EvaluateNodeConfig refused anything unreadable before this
		// activity was scheduled; a value it let through that this cannot
		// read names nothing here, and the binding still pins every call.
		return nil
	}
	return named
}
