package adminaction

import (
	"context"
	"errors"
	"fmt"
	"slices"

	connectv2 "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/auth"
	"github.com/reliant-labs/forge/pkg/authn"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// InterceptorConfig configures [NewInterceptor].
type InterceptorConfig struct {
	// Actions is the app's admin procedures. Required.
	Actions Table
	// Impersonation is the env's opt-in (KCL AdminActions.impersonation).
	// A token that impersonates a user is accepted only when this AND the
	// procedure's Policy.Impersonate are both true.
	Impersonation bool
	// ImpersonatedUser, when set, builds the claims an impersonating call
	// runs with (look the user up, fill roles and org) — the job a user
	// chain's enricher does. Nil means claims holding only the user id.
	// Either way the interceptor sets Claims.ImpersonatedBy.
	ImpersonatedUser func(ctx context.Context, op *Operator) (*auth.Claims, error)
	// Redact marks response fields to clear for operators besides those
	// marked debug_redact, which are always cleared: the fields declaring
	// (forge.v1.admin_field).redact, which the manifest marks with the
	// x-forge-redact schema keyword. Nil clears debug_redact fields only.
	Redact RedactFunc
}

// NewInterceptor is the authentication slot of the admin listener's
// connect-go v2 chain, behind [NewGuard]. For every call it:
//
//   - refuses a call with no verified operator (one that did not come
//     through a guard), or one that also carries a user's credential;
//   - re-checks that the token's procedure is the one being served and that
//     it is in the admin table;
//   - enforces the procedure's [Policy]: roles, dry runs, and impersonation
//     only when both the procedure and the env allow it;
//   - on an impersonating call installs the user's claims with
//     Claims.ImpersonatedBy set, so authn.GetUser returns them; on any other
//     operator call installs no claims, so authn.GetUser returns no user;
//   - clears debug_redact (and Redact-marked) fields from every response
//     message, on a copy.
//
// Every refusal carries one of the Refusal* constants and the handler never
// runs.
func NewInterceptor(cfg InterceptorConfig) (connectv2.ServerInterceptor, error) {
	if cfg.Actions == nil {
		return nil, errors.New("adminaction: NewInterceptor needs an Actions table")
	}
	return func(next connectv2.ServerFunc) connectv2.ServerFunc {
		return func(ctx context.Context, spec connectv2.Spec, stream connectv2.ServerStream) error {
			ctx, err := admit(ctx, cfg, spec.Procedure)
			if err != nil {
				return svcerr.RejectV2(ctx, err)
			}
			return next(ctx, spec, &redactingStream{ServerStream: stream, marked: cfg.Redact})
		}
	}, nil
}

// admit decides one call and returns the context the handler runs with.
func admit(ctx context.Context, cfg InterceptorConfig, procedure string) (context.Context, error) {
	op, ok := authn.OperatorFromContext(ctx)
	if !ok {
		return ctx, unauthenticated(RefusalMissingToken, "admin calls need an operator token verified by adminaction.NewGuard")
	}
	if _, user := authn.ClaimsFromContext(ctx); user {
		return ctx, unauthenticated(RefusalUserCredential, "an admin call carries an operator token only, never a user's credential")
	}
	if op.Procedure != procedure {
		return ctx, permissionDenied(RefusalProcedure, "operator token is for %s, not %s", op.Procedure, procedure)
	}
	policy, ok := cfg.Actions.Policy(procedure)
	if !ok {
		return ctx, permissionDenied(RefusalNotAdmin, "%s is not an admin action", procedure)
	}
	if len(policy.Roles) > 0 && !slices.ContainsFunc(op.Roles, func(r string) bool { return slices.Contains(policy.Roles, r) }) {
		return ctx, permissionDenied(RefusalRole, "%s needs one of the roles %v", procedure, policy.Roles)
	}
	if op.DryRun && !policy.DryRun {
		return ctx, failedPrecondition(RefusalDryRun, "%s does not support dry runs", procedure)
	}
	if !op.Impersonating() {
		return ctx, nil
	}
	if !policy.Impersonate || !cfg.Impersonation {
		return ctx, permissionDenied(RefusalImpersonation,
			"%s may not run as a user: impersonation needs the rpc's admin.impersonate and the env's AdminActions.impersonation", procedure)
	}
	claims := &auth.Claims{UserID: op.ImpersonatedUserID}
	if cfg.ImpersonatedUser != nil {
		resolved, err := cfg.ImpersonatedUser(ctx, op)
		if err != nil {
			return ctx, err
		}
		if resolved == nil {
			return ctx, permissionDenied(RefusalImpersonation, "user %s cannot be impersonated", op.ImpersonatedUserID)
		}
		if resolved.UserID != op.ImpersonatedUserID {
			return ctx, svcerr.Internal(fmt.Sprintf("ImpersonatedUser returned user %q for %q", resolved.UserID, op.ImpersonatedUserID))
		}
		copied := *resolved
		claims = &copied
	}
	claims.ImpersonatedBy = op
	return authn.ContextWithClaims(ctx, claims), nil
}

// IsDryRun reports whether the call is an operator's dry run. A handler of
// a procedure declaring admin.dry_run checks it and makes no change; the
// interceptor refuses a dry run of any other procedure.
func IsDryRun(ctx context.Context) bool {
	op, ok := authn.OperatorFromContext(ctx)
	return ok && op.DryRun
}

// redactingStream clears redacted fields from each response, on a copy so
// the handler's own message is untouched.
type redactingStream struct {
	connectv2.ServerStream
	marked RedactFunc
}

func (s *redactingStream) Send(msg any) error {
	if m, ok := msg.(proto.Message); ok && m != nil {
		c := proto.Clone(m)
		Redact(c, s.marked)
		msg = c
	}
	return s.ServerStream.Send(msg)
}
