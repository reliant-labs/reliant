package adminaction

import (
	"context"
	"errors"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	"github.com/reliant-labs/forge/pkg/svcerr"
)

// NewInterceptorV1 is [NewInterceptor] for a connect-go v1 chain: the same
// decision for every call, the same refusals, and the handler never runs on
// one.
//
// One difference: a v1 interceptor cannot rebuild the typed response, so the
// redacted fields are cleared on the message the handler returned, after it
// returned it, rather than on a copy. A handler that keeps a response message
// to reuse should return a copy of it.
//
// An admin action is one request and one response, so a streaming call is
// refused.
func NewInterceptorV1(cfg InterceptorConfig) (connect.Interceptor, error) {
	if cfg.Actions == nil {
		return nil, errors.New("adminaction: NewInterceptorV1 needs an Actions table")
	}
	return &interceptorV1{cfg: cfg}, nil
}

type interceptorV1 struct{ cfg InterceptorConfig }

func (i *interceptorV1) WrapUnary(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		if req.Spec().IsClient {
			return next(ctx, req)
		}
		ctx, err := admit(ctx, i.cfg, req.Spec().Procedure)
		if err != nil {
			return nil, svcerr.ToConnect(err)
		}
		resp, err := next(ctx, req)
		if err == nil && resp != nil {
			if m, ok := resp.Any().(proto.Message); ok && m != nil {
				Redact(m, i.cfg.Redact)
			}
		}
		return resp, err
	}
}

func (i *interceptorV1) WrapStreamingClient(next connect.StreamingClientFunc) connect.StreamingClientFunc {
	return next
}

func (i *interceptorV1) WrapStreamingHandler(connect.StreamingHandlerFunc) connect.StreamingHandlerFunc {
	return func(_ context.Context, conn connect.StreamingHandlerConn) error {
		return svcerr.ToConnect(permissionDenied(RefusalNotAdmin, "%s is a stream, and an admin action is one request and one response", conn.Spec().Procedure))
	}
}
