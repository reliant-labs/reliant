// Copyright (c) 2026 Reliant Labs
package telemetry

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
)

func TestReleaseResourceAttributes(t *testing.T) {
	require.Equal(t,
		[]attribute.KeyValue{attribute.String("reliant.release.version", "v1.42.3")},
		ReleaseResourceAttributes(" v1.42.3 "))
	for _, unstamped := range []string{"", "  ", "unknown", "dev"} {
		require.Nil(t, ReleaseResourceAttributes(unstamped), "%q is no release", unstamped)
	}
}
