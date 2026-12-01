// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
	v2 "github.com/reliant-labs/reliant/internal/workflow/runtime"

	// Registers the activity schemas the validator checks nodes against.
	_ "github.com/reliant-labs/reliant/internal/workflow/runtime/activities"
)

// Every seeded workflow template is a valid workflow by the validator a save
// and run start use: what an agent tailors starts from something that runs.
func TestDefaultWorkflowTemplatesValidate(t *testing.T) {
	for _, d := range gtm.DefaultWorkflowTemplates() {
		t.Run(d.Key, func(t *testing.T) {
			result, err := v2.ValidateYAMLResult([]byte(d.Definition), nil)
			require.NoError(t, err)
			for _, e := range result.Errors() {
				t.Errorf("%v: %s", e.Path, e.Message)
			}
		})
	}
}
