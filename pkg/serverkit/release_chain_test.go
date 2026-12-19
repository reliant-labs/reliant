package serverkit_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"connectrpc.com/connect"
	connectv2 "connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/reliant-labs/forge/pkg/mountkit"
	"github.com/reliant-labs/forge/pkg/serverkit"
)

func TestChainReleaseOnEarlyRefusal(t *testing.T) {
	t.Setenv(serverkit.EnvRelease, "r30")
	t.Setenv(serverkit.EnvReleaseSeq, "300")
	t.Setenv(serverkit.EnvMinClientRelease, "")
	t.Setenv(serverkit.EnvMinClientReleaseSeq, "")
	for _, slot := range []string{"auth", "rate-limit", "deadline", "audit"} {
		for _, v2 := range []bool{false, true} {
			name := "v1/" + slot
			if v2 {
				name = "v2/" + slot
			}
			t.Run(name, func(t *testing.T) {
				code := connect.CodeUnauthenticated
				if slot != "auth" {
					code = connect.CodeResourceExhausted
				}
				reject := connect.UnaryInterceptorFunc(func(connect.UnaryFunc) connect.UnaryFunc {
					return func(context.Context, connect.AnyRequest) (connect.AnyResponse, error) {
						return nil, connect.NewError(code, errors.New("refused"))
					}
				})
				rejectV2 := func(connectv2.ServerFunc) connectv2.ServerFunc {
					return func(context.Context, connectv2.Spec, connectv2.ServerStream) error {
						return connectv2.NewError(connectv2.Code(code), "refused")
					}
				}
				mux := http.NewServeMux()
				if v2 {
					pass := func(next connectv2.ServerFunc) connectv2.ServerFunc { return next }
					deps := serverkit.ChainDepsV2{Auth: serverkit.AuthForV2(serverkit.AudienceUser, pass), NoAudit: true, NoActivity: true}
					switch slot {
					case "auth":
						deps.Auth = serverkit.AuthForV2(serverkit.AudienceUser, rejectV2)
					case "rate-limit":
						deps.RateLimit = rejectV2
					case "deadline":
						deps.DeadlineOverride = rejectV2
					case "audit":
						deps.NoAudit = false
						deps.Audit = rejectV2
					}
					chain, err := serverkit.NewChainV2(deps)
					if err != nil {
						t.Fatal(err)
					}
					m := mountkit.NewMuxV2(mux, chain.ServerInterceptors())
					m.Register(func(server *connectv2.Server) {
						server.Register(connectv2.Method{Spec: connectv2.Spec{Procedure: releasePingProcedure, StreamType: connectv2.StreamTypeUnary}, Handler: func(context.Context, connectv2.Spec, connectv2.ServerStream) error {
							t.Error("refused request reached handler")
							return nil
						}})
					})
				} else {
					pass := connect.UnaryInterceptorFunc(func(next connect.UnaryFunc) connect.UnaryFunc { return next })
					deps := serverkit.ChainDeps{Auth: serverkit.AuthFor(serverkit.AudienceUser, pass), Audit: serverkit.NoAudit, Activity: serverkit.NoActivity}
					switch slot {
					case "auth":
						deps.Auth = serverkit.AuthFor(serverkit.AudienceUser, reject)
					case "rate-limit":
						deps.RateLimit = reject
					case "deadline":
						deps.Deadline = reject
					case "audit":
						deps.Audit = reject
					}
					chain, err := serverkit.NewChain(deps)
					if err != nil {
						t.Fatal(err)
					}
					mux.Handle(releasePingProcedure, connect.NewUnaryHandler(releasePingProcedure, func(context.Context, *connect.Request[emptypb.Empty]) (*connect.Response[emptypb.Empty], error) {
						t.Error("refused request reached handler")
						return nil, nil
					}, chain.HandlerOptions()...))
				}
				srv := httptest.NewServer(mux)
				defer srv.Close()
				client := connect.NewClient[emptypb.Empty, emptypb.Empty](srv.Client(), srv.URL+releasePingProcedure)
				_, err := client.CallUnary(context.Background(), connect.NewRequest(&emptypb.Empty{}))
				var ce *connect.Error
				if !errors.As(err, &ce) || ce.Code() != code {
					t.Fatalf("refusal = %v, want %v", err, code)
				}
				if ce.Meta().Get(serverkit.ReleaseHeader) != "r30" || ce.Meta().Get(serverkit.ReleaseSeqHeader) != "300" {
					t.Fatalf("refusal release headers = %v", ce.Meta())
				}
			})
		}
	}
}
