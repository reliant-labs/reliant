// Copyright (c) 2025 Reliant Labs
package secret_exec

import (
	"context"
	"strings"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/logging"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// RequestSecretExec implements SecretExecService.
func (s *Service) RequestSecretExec(ctx context.Context, req *connect.Request[reliantv1.RequestSecretExecRequest]) (*connect.Response[reliantv1.RequestSecretExecResponse], error) {
	m := req.Msg
	userID, daemonID, err := callerMachine(ctx)
	if err != nil {
		return nil, err
	}
	chat, err := s.ownedChat(ctx, userID, m.GetChatId())
	if err != nil {
		return nil, err
	}
	if s.deps.Catalogs == nil || s.deps.Resolver == nil {
		return nil, errNotConfigured()
	}
	machine, err := s.machine(ctx, userID, daemonID)
	if err != nil {
		return nil, err
	}
	timeout := defaultTimeout
	if t := m.GetTimeoutSeconds(); t > 0 {
		timeout = min(max(time.Duration(t)*time.Second, minTimeout), maxTimeout)
	}
	threadID := strings.TrimSpace(m.GetThreadId())
	if len(threadID) > 256 {
		return nil, svcerr.InvalidArgument("thread_id is too long")
	}
	if threadID != "" {
		err := s.deps.Threads.RequireThreadInChat(ctx, chat.ID, threadID)
		if svcerr.IsNotFound(err) {
			return nil, svcerr.NotFound("thread")
		}
		if err != nil {
			return nil, svcerr.WrapOr(err, svcerr.Internal("failed to read the thread"))
		}
	}

	bearer := strings.TrimSpace(strings.TrimPrefix(req.Header().Get("Authorization"), "Bearer "))
	card, err := tools.PlanSecretUseCard(ctx, s.deps.Catalogs.ForBearer(bearer), userID, tools.RunWithSecretsParams{
		Argv: m.GetArgv(), WorkingDir: m.GetWorkingDir(), Secrets: m.GetSecrets(),
		Destinations: m.GetDestinations(), Credentials: m.GetCredentials(), Reason: m.GetReason(),
	}, machine, secretexec.PrepareFromProto(m.GetPrepare()))
	if err != nil {
		logging.InfoContext(ctx, "[SecretExec] Refused a request", "chat_id", chat.ID, "error", err)
		return nil, svcerr.FailedPrecondition(strings.Replace(tools.SecretUseRefusalLine(err), "run_with_secrets", "reliant secret exec", 1))
	}

	expires := time.Now().UTC().Add(timeout)
	approval, err := s.raise(ctx, chat.ID, threadID, card, cliCard{DaemonID: daemonID, ThreadID: threadID, ExpiresAt: expires})
	if err != nil {
		return nil, err
	}
	return connect.NewResponse(&reliantv1.RequestSecretExecResponse{
		ApprovalId: approval.ID,
		Card:       card.Card.Proto(),
		ExpiresAt:  expires.Format(time.RFC3339),
	}), nil
}
