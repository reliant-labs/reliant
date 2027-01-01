package gateway

import "context"

type Receipt struct{ ID string }

type Service interface {
	Pay(ctx context.Context, cardID string, cents int64) (*Receipt, error)
}
