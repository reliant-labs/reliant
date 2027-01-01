// Package refunds is a connect-go v2 handler that fails when its gateway does.
package refunds

import (
	"context"

	"github.com/reliant-labs/forge/pkg/svcerr"

	ordersv1 "example.com/shop/gen/services/orders/v1"
	"example.com/shop/internal/gateway"
)

type Deps struct {
	Gateway gateway.Service
	Vault   *Vault
}

// Vault has no constructor forge knows, so the author supplies it.
type Vault struct{}

type Service struct{ deps Deps }

func New(deps Deps) (*Service, error) { return &Service{deps: deps}, nil }

func (s *Service) Refund(ctx context.Context, req *ordersv1.PlaceOrderRequest) (*ordersv1.PlaceOrderResponse, error) {
	if _, err := s.deps.Gateway.Pay(ctx, req.GetCardId(), -req.GetAmount()); err != nil {
		return nil, svcerr.Wrap(err)
	}
	return &ordersv1.PlaceOrderResponse{}, nil
}
