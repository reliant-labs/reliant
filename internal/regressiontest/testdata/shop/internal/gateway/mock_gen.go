package gateway

import (
	"context"

	"github.com/reliant-labs/forge/pkg/contractkit"
)

type MockService struct {
	contractkit.Recorder
	PayFunc func(ctx context.Context, cardID string, cents int64) (*Receipt, error)
}

func (m *MockService) Pay(ctx context.Context, cardID string, cents int64) (*Receipt, error) {
	if m.PayFunc != nil {
		return m.PayFunc(ctx, cardID, cents)
	}
	return nil, contractkit.MockNotSet("MockService", "Pay")
}
