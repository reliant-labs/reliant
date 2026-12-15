package controlplane

import (
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/reflect/protoreflect"

	deployv1 "github.com/reliant-labs/reliant/gen/controlplane/services/deploy/v1"
)

// Pin the exported client contract, not server authorization behavior. The latter
// is covered in control-plane's internal/handlers/deploy/rpc_wake_environment_test.go
// by TestWakeEnvironment_AuthorizationDenialsHaveNoSideEffects and
// TestWakeEnvironment_ForeignEnvironmentIsNotFound.
func TestWakeEnvironmentAuthorizationContract(t *testing.T) {
	service := deployv1.File_services_deploy_v1_deploy_proto.Services().ByName("DeployService")
	require.NotNil(t, service)
	method := service.Methods().ByName("WakeEnvironment")
	require.NotNil(t, method)
	// Authentication annotations are pinned by the web descriptor test; buf's
	// Go exclude_types strips forge annotations from this client descriptor.

	request := method.Input()
	require.Equal(t, protoreflect.FullName("controlplane.v1.WakeEnvironmentRequest"), request.FullName())
	for _, tc := range []struct {
		name     protoreflect.Name
		number   protoreflect.FieldNumber
		optional bool
	}{
		{"environment_id", 1, false},
		{"org_id", 2, true},
	} {
		t.Run(string(tc.name), func(t *testing.T) {
			field := request.Fields().ByName(tc.name)
			require.NotNil(t, field)
			require.Equal(t, tc.number, field.Number())
			require.Equal(t, protoreflect.StringKind, field.Kind())
			require.Equal(t, protoreflect.Optional, field.Cardinality())
			require.Equal(t, tc.optional, field.HasOptionalKeyword())
			require.Equal(t, tc.optional, field.HasPresence())
		})
	}
}
