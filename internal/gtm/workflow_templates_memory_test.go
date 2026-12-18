// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/gtm"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// Every seed that runs a model files and reads its memory in the gtm
// namespace (then general); the ones that run no model and keep no memory
// stay on general, where a namespace of their own would hold nothing.
func TestDefaultWorkflowTemplatesMemoryNamespace(t *testing.T) {
	general := map[string]bool{
		"ads-results": true, "blog-publisher": true, "crm-sync": true, "event-calendar": true,
		"follow-up-sender": true, "reply-watcher": true, "signal-watch": true,
	}
	for _, d := range gtm.DefaultWorkflowTemplates() {
		t.Run(d.Key, func(t *testing.T) {
			wf, err := wfyaml.ParseWorkflow([]byte(d.Definition))
			require.NoError(t, err)
			want := "gtm"
			if general[d.Key] {
				want = ""
			}
			assert.Equal(t, want, wf.GetMemory().GetNamespace())
		})
	}
}
