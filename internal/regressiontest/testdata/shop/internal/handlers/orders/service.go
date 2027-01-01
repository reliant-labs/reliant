// Package orders is a connect-go v1 handler that fails for a canceled order.
package orders

import (
	"context"

	"connectrpc.com/connect"

	"github.com/reliant-labs/forge/pkg/svcerr"

	ordersv1 "example.com/shop/gen/services/orders/v1"
	"example.com/shop/internal/gateway"
)

type Deps struct {
	Gateway gateway.Service
}

type Service struct{ deps Deps }

func New(deps Deps) (*Service, error) { return &Service{deps: deps}, nil }

func (s *Service) PlaceOrder(_ context.Context, req *connect.Request[ordersv1.PlaceOrderRequest]) (*connect.Response[ordersv1.PlaceOrderResponse], error) {
	if req.Msg.GetStatus() == ordersv1.Status_STATUS_CANCELLED {
		return nil, svcerr.Wrap(svcerr.Internal("no price for the order"))
	}
	return connect.NewResponse(&ordersv1.PlaceOrderResponse{}), nil
}
