package authn

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	connectv2 "connectrpc.com/connect/v2"

	"github.com/reliant-labs/forge/pkg/auth"
)

// Operator is the operator running an admin action: an alias for
// [auth.Operator], as [Claims] is for auth.Claims. forge/pkg/adminaction
// installs it after verifying the control plane's operator token.
type Operator = auth.Operator

type operatorContextKey struct{}

// ContextWithOperator returns a new context carrying op. forge/pkg/adminaction
// calls it once the operator token is verified; a handler never needs to.
func ContextWithOperator(ctx context.Context, op *Operator) context.Context {
	return context.WithValue(ctx, operatorContextKey{}, op)
}

// OperatorFromContext returns the operator of an admin-action call, or nil,
// false on any other call.
func OperatorFromContext(ctx context.Context) (*Operator, bool) {
	op, ok := ctx.Value(operatorContextKey{}).(*Operator)
	if !ok || op == nil {
		return nil, false
	}
	return op, true
}

// GetOperator resolves the operator of an admin-action call, or returns
// CodeUnauthenticated when the call was not made with an operator token.
// It is distinct from [GetUser] on purpose: an operator is not a user of the
// app, and row-scoping code that calls GetUser never sees one.
func GetOperator(ctx context.Context) (*Operator, error) {
	op, ok := OperatorFromContext(ctx)
	if !ok {
		return nil, connect.NewError(connect.CodeUnauthenticated, errors.New("no operator: not an admin-action call"))
	}
	return op, nil
}

// GetOperatorV2 is [GetOperator] for a connect-go v2 handler: the same
// lookup, its rejection a v2 *connect.Error.
func GetOperatorV2(ctx context.Context) (*Operator, error) {
	op, ok := OperatorFromContext(ctx)
	if !ok {
		return nil, connectv2.NewError(connectv2.CodeUnauthenticated, "no operator: not an admin-action call")
	}
	return op, nil
}

// userOf is the caller GetUser reports: the claims on ctx, unless the call
// is an operator's that impersonates no one. The admin-action interceptor
// never installs claims on such a call; this keeps an operator from reading
// as a user even when a chain also ran a user authenticator.
func userOf(ctx context.Context) (*Claims, bool) {
	claims, ok := ClaimsFromContext(ctx)
	if !ok {
		return nil, false
	}
	if _, operator := OperatorFromContext(ctx); operator && (claims == nil || claims.ImpersonatedBy == nil) {
		return nil, false
	}
	return claims, true
}
