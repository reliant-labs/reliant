// Copyright (c) 2026 Reliant Labs
package tools

import "context"

type nodeCallKey struct{}

// WithNodeCall marks ctx as an invoke_tool node's call. A tool whose
// agent-facing metadata is not the shape a graph reads (a bare list, or
// Go-named keys that agent steps already read from response_data) writes its
// NodeExposure.OutputType instead.
func WithNodeCall(ctx context.Context) context.Context {
	return context.WithValue(ctx, nodeCallKey{}, true)
}

func isNodeCall(ctx context.Context) bool {
	node, _ := ctx.Value(nodeCallKey{}).(bool)
	return node
}
