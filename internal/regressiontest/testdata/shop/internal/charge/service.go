// Package charge is a component with a bug: it reads the receipt of a payment
// that failed.
package charge

import (
	"context"
	"log/slog"
	"time"

	ordersv1 "example.com/shop/gen/services/orders/v1"
	"example.com/shop/internal/gateway"
)

type Deps struct {
	Logger  *slog.Logger
	Gateway gateway.Service
	Now     func() time.Time
	Region  string
}

type Service interface {
	Charge(ctx context.Context, orderID string, cents int64, at time.Time, req *ordersv1.PlaceOrderRequest, retryIDs ...string) (string, error)
	Refund(ctx context.Context, orderID string) error
}

type service struct{ deps Deps }

func New(deps Deps) (Service, error) { return &service{deps: deps}, nil }

func (s *service) Charge(ctx context.Context, orderID string, cents int64, _ time.Time, _ *ordersv1.PlaceOrderRequest, _ ...string) (string, error) {
	receipt, err := s.deps.Gateway.Pay(ctx, orderID, cents)
	if err != nil {
		s.deps.Logger.WarnContext(ctx, "payment failed", "err", err)
	}
	return receipt.ID, nil
}

func (s *service) Refund(ctx context.Context, orderID string) error {
	_, err := s.deps.Gateway.Pay(ctx, orderID, -1)
	return err
}
