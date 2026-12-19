package model_endpoint_test

import (
	"context"

	core "github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/modelendpoints"
)

// unknownEndpointStore answers an endpoint lookup the way
// store.ModelEndpointExtStore does for an id the caller has no row for. The generated harness's stub answers (nil,
// nil) instead, which the manager reads as found. Every other method is
// unreachable from the rows that use it: the embedded nil Store makes calling
// one a panic, never a silent pass.
type unknownEndpointStore struct{ modelendpoints.Store }

func (unknownEndpointStore) GetModelEndpoint(context.Context, string, string) (*core.ModelEndpoint, error) {
	return nil, core.ErrModelEndpointNotFound
}
