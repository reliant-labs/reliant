// Copyright (c) 2026 Reliant Labs
package app

import (
	"context"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/reliant-labs/forge/pkg/svcerr"
	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/gen/reliant/v1/reliantv1connect"
)

// Every GtmService procedure is behind the api listener's user chain: through
// the real listener, a call without a credential is refused Unauthenticated
// by the auth interceptor (so the route exists and auth runs first), and the
// same call with the API key gets past auth to the handler. The procedures are
// read from the service descriptor, so an RPC added to gtm.proto is covered
// without editing this test.
func TestGtmServiceAnswersBehindAuth(t *testing.T) {
	baseURL := serveUserRoutes(t, testUserRoutes(t, apiMountOptions(false)))

	svc := reliantv1.File_reliant_v1_gtm_proto.Services().ByName("GtmService")
	require.NotNil(t, svc, "gtm.proto declares GtmService")
	methods := svc.Methods()
	require.Positive(t, methods.Len())

	for i := 0; i < methods.Len(); i++ {
		procedure := "/" + reliantv1connect.GtmServiceName + "/" + string(methods.Get(i).Name())
		t.Run(string(methods.Get(i).Name()), func(t *testing.T) {
			call := connect.NewClient[emptypb.Empty, emptypb.Empty](h2c(), baseURL+procedure)

			_, err := call.CallUnary(context.Background(), connect.NewRequest(&emptypb.Empty{}))
			require.Equal(t, connect.CodeUnauthenticated, svcerr.Code(err), "without a credential: got %v", err)

			req := connect.NewRequest(&emptypb.Empty{})
			req.Header().Set("Authorization", "Bearer "+routesTestAPIKey)
			_, err = call.CallUnary(context.Background(), req)
			require.NotEqual(t, connect.CodeUnauthenticated, svcerr.Code(err), "with the API key the call passes auth: got %v", err)
		})
	}
}
