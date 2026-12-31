package app

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configv1 "github.com/reliant-labs/reliant/gen/reliant/config/v1"
	"github.com/reliant-labs/reliant/internal/auth"
)

func TestNewInternalServiceKeys(t *testing.T) {
	t.Parallel()
	current, second := strings.Repeat("c", 32), strings.Repeat("s", 32)
	bearer := func(secret string) string {
		token, err := auth.SignInternalServiceToken(secret)
		require.NoError(t, err)
		return "Bearer " + token
	}
	build := func(cfg *configv1.ControlPlaneConfig) (*auth.InternalServiceKeys, error) {
		return NewInternalServiceKeys(InternalServiceKeysDeps{ControlPlane: cfg})
	}

	keys, err := build(&configv1.ControlPlaneConfig{InternalServiceSecret: current})
	require.NoError(t, err)
	assert.True(t, keys.ValidBearer(t.Context(), bearer(current)))
	assert.False(t, keys.ValidBearer(t.Context(), bearer(second)))

	keys, err = build(&configv1.ControlPlaneConfig{InternalServiceSecret: current, InternalServiceSecretSecondary: second})
	require.NoError(t, err)
	assert.True(t, keys.ValidBearer(t.Context(), bearer(current)))
	assert.True(t, keys.ValidBearer(t.Context(), bearer(second)))

	// A pair the server cannot run with fails the boot.
	_, err = build(&configv1.ControlPlaneConfig{InternalServiceSecret: current, InternalServiceSecretSecondary: "short"})
	require.ErrorContains(t, err, "INTERNAL_SERVICE_SECRET_SECONDARY")
	_, err = build(&configv1.ControlPlaneConfig{InternalServiceSecret: current + "\n", InternalServiceSecretSecondary: second})
	require.ErrorContains(t, err, "INTERNAL_SERVICE_SECRET begins or ends with white space")

	// Alone, a padded current value is read as signers read it.
	keys, err = build(&configv1.ControlPlaneConfig{InternalServiceSecret: current + "\n"})
	require.NoError(t, err)
	assert.True(t, keys.ValidBearer(t.Context(), bearer(current)))

	keys, err = build(&configv1.ControlPlaneConfig{})
	require.NoError(t, err)
	assert.False(t, keys.Configured())
}

// What signs a call reads ControlPlaneEndpoint, which the second value must
// never reach.
func TestControlPlaneEndpointSignsWithTheCurrentValueAlone(t *testing.T) {
	t.Parallel()
	current, second := strings.Repeat("c", 32), strings.Repeat("s", 32)
	with := ControlPlaneEndpoint(&configv1.ControlPlaneConfig{Url: "http://cp", InternalServiceSecret: current, InternalServiceSecretSecondary: second})
	without := ControlPlaneEndpoint(&configv1.ControlPlaneConfig{Url: "http://cp", InternalServiceSecret: current})
	assert.Equal(t, without, with)
	assert.Equal(t, current, with.InternalServiceSecret)
}
