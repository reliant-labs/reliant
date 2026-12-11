// Copyright (c) 2025 Reliant Labs
package secret_exec

import (
	"context"
	"errors"
	"strings"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/secretexec"
)

// ResolveSecretExec implements SecretExecService.
func (s *Service) ResolveSecretExec(ctx context.Context, req *connect.Request[reliantv1.ResolveSecretExecRequest]) (*connect.Response[reliantv1.ResolveSecretExecResponse], error) {
	m := req.Msg
	userID, daemonID, err := callerMachine(ctx)
	if err != nil {
		return nil, err
	}
	a, chat, cli, err := s.ownCard(ctx, userID, daemonID, m.GetApprovalId())
	if err != nil {
		return nil, err
	}
	status, err := s.status(ctx, a)
	if err != nil {
		return nil, err
	}
	switch status {
	case reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_APPROVED:
	case reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_USED:
		return nil, svcerr.FailedPrecondition("this approval was already used; approve again")
	case reliantv1.SecretExecStatus_SECRET_EXEC_STATUS_PENDING:
		return nil, svcerr.FailedPrecondition("the card is not approved yet")
	default:
		return nil, svcerr.FailedPrecondition("the card was not approved; nothing ran")
	}
	card := a.SecretUse()
	if card.DaemonID != daemonID {
		return nil, svcerr.NotFound("approval")
	}
	if m.GetArgvSha256() != card.ArgvSHA256 || m.GetScriptSha256() != card.ScriptSHA256 {
		return nil, svcerr.FailedPrecondition("the command or a file it names changed after approval; nothing ran: approve again")
	}
	if s.deps.Resolver == nil {
		return nil, errNotConfigured()
	}
	threadID := cli.ThreadID
	if threadID == "" {
		threadID = chat.MainThreadID()
	}
	if threadID == "" {
		threadID = chat.ID
	}
	refs := make([]secretexec.SecretRef, 0, len(card.Secrets))
	seen := map[secretexec.SecretRef]bool{}
	for _, sec := range card.Secrets {
		ref := secretexec.SecretRef{Environment: sec.EnvironmentID, Name: sec.Name}
		if !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	res, err := s.deps.Resolver.Resolve(secretexec.WithCLIApproval(ctx, a.ID), secretexec.TicketInput{
		ApprovalID: a.ID, ChatID: chat.ID, ThreadID: threadID, OwnerUserID: chat.UserID, DaemonID: daemonID,
		Refs: refs, ArgvSHA256: card.ArgvSHA256, ScriptSHA256: card.ScriptSHA256, RecipientPublicKey: m.GetRecipientPublicKey(),
	})
	if err != nil {
		var refusal *secretexec.RefusedError
		if errors.As(err, &refusal) && refusal.Line != "" {
			return nil, svcerr.FailedPrecondition(strings.Replace(refusal.Line, "run_with_secrets", "reliant secret exec", 1))
		}
		// Every Resolver error's text is safe to show (secretexec.Resolver).
		return nil, svcerr.Unavailable(err.Error())
	}
	values, err := sealedValues(card, res)
	if err != nil {
		return nil, svcerr.FailedPrecondition(err.Error() + "; nothing ran: approve again")
	}
	return connect.NewResponse(&reliantv1.ResolveSecretExecResponse{Values: values, ExecId: res.ExecID}), nil
}
