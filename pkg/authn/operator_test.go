package authn

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	connectv2 "connectrpc.com/connect/v2"

	"github.com/reliant-labs/forge/pkg/auth"
)

func TestGetOperator(t *testing.T) {
	ctx := context.Background()
	if _, err := GetOperator(ctx); connect.CodeOf(err) != connect.CodeUnauthenticated {
		t.Fatalf("GetOperator without an operator = %v; want Unauthenticated", err)
	}
	if _, err := GetOperatorV2(ctx); connectv2.CodeOf(err) != connectv2.CodeUnauthenticated {
		t.Fatalf("GetOperatorV2 without an operator = %v; want Unauthenticated", err)
	}
	if _, ok := OperatorFromContext(ContextWithOperator(ctx, nil)); ok {
		t.Fatal("a nil operator reads as present")
	}
	op := &Operator{Subject: "reliant:user:1"}
	got, err := GetOperator(ContextWithOperator(ctx, op))
	if err != nil || got != op {
		t.Fatalf("GetOperator = %v, %v", got, err)
	}
}

// An operator is never a user: GetUser answers no user on an operator call,
// even when a user authenticator also put claims on the context, unless the
// call impersonates a user (Claims.ImpersonatedBy).
func TestGetUserOnOperatorCall(t *testing.T) {
	op := &Operator{Subject: "reliant:user:1"}
	opCtx := ContextWithOperator(context.Background(), op)

	for name, get := range map[string]func(context.Context) (*Claims, error){"v1": GetUser, "v2": GetUserV2} {
		t.Run(name, func(t *testing.T) {
			if c, err := get(opCtx); err == nil {
				t.Fatalf("GetUser on an operator call = %+v; want no user", c)
			}
			if c, err := get(ContextWithClaims(opCtx, &auth.Claims{UserID: "u1"})); err == nil {
				t.Fatalf("GetUser on an operator call with stray claims = %+v; want no user", c)
			}
			imp := &auth.Claims{UserID: "u1", ImpersonatedBy: op}
			if c, err := get(ContextWithClaims(opCtx, imp)); err != nil || c != imp {
				t.Fatalf("GetUser on an impersonating call = %+v, %v; want the user", c, err)
			}
			user := &auth.Claims{UserID: "u2"}
			if c, err := get(ContextWithClaims(context.Background(), user)); err != nil || c != user {
				t.Fatalf("GetUser on a user call = %+v, %v", c, err)
			}
		})
	}
}
