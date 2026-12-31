// Copyright (c) 2026 Reliant Labs
package launch

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db"
	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/projectconfig"
)

const (
	providesRoot   = "name: root\napiVersion: v2\nentry: [run]\nnodes:\n  - {id: run, type: workflow, ref: \"project://child\"}\n"
	providesChild  = "name: child\napiVersion: v2\nentry: [a]\nnodes:\n  - id: a\n    type: approval\n    args: {title: ok}\n"
	providesPreset = "name: root\napiVersion: v2\nentry: [run]\nnodes:\n  - id: run\n    type: workflow\n    ref: builtin://agent\n    presets: {default: house}\n"
)

// providesStore is a Store that answers only workflow and preset reads. The
// rest is embedded one level deeper, so the resolver's methods win.
type providesStore struct {
	unusedStore
	*MockWorkflowResolver
}

type unusedStore struct{ Store }

// machineStore is what every machine synced: workflows, by name, and no presets.
func machineStore(t *testing.T, workflows map[string]string) *MockWorkflowResolver {
	t.Helper()
	var stored []projectconfig.StoredWorkflow
	for slug, yaml := range workflows {
		stored = append(stored, projectconfig.StoredWorkflow{Slug: slug, Name: slug, RelativePath: ".reliant/workflows/" + slug + ".yaml", YAMLContent: yaml})
	}
	encoded, err := projectconfig.EncodeCatalogJSON(stored)
	require.NoError(t, err)
	return &MockWorkflowResolver{
		GetUsableWorkflowBySlugFunc: func(context.Context, string, string) (*db.WorkflowDraft, error) { return nil, nil },
		GetProjectMachineWorkflowsJSONFunc: func(context.Context, string, string) (*string, bool, error) {
			return encoded, true, nil
		},
		GetProjectMachinePresetsJSONFunc: func(context.Context, string, string) (*string, bool, error) { return nil, true, nil },
		WorkflowSourceDiagnosticFunc:     func(context.Context, string, string, string) (string, error) { return "", nil },
	}
}

// A machine is out only when the launch would refuse it for what it synced. A
// read that failed says nothing about the machine.
func TestProvidesWorkflow(t *testing.T) {
	unavailable := errors.New("test store unavailable")
	for name, tc := range map[string]struct {
		workflows map[string]string
		workflow  string
		presets   map[string]string
		kind      core.TriggerEventKind
		mutate    func(*MockWorkflowResolver)
		want      bool
	}{
		"has it all":              {workflows: map[string]string{"root": providesRoot, "child": providesChild}, want: true},
		"root missing":            {workflows: map[string]string{"child": providesChild}},
		"child missing":           {workflows: map[string]string{"root": providesRoot}},
		"preset missing":          {workflows: map[string]string{"root": providesPreset}},
		"a builtin":               {workflow: "builtin://agent", want: true},
		"selected preset missing": {workflow: "builtin://agent", presets: map[string]string{"": "house"}},
		"selected preset read fails": {workflow: "builtin://agent", presets: map[string]string{"": "house"}, want: true, mutate: func(m *MockWorkflowResolver) {
			m.GetProjectMachinePresetsJSONFunc = func(context.Context, string, string) (*string, bool, error) { return nil, false, unavailable }
		}},
		"catalog read fails": {want: true, mutate: func(m *MockWorkflowResolver) {
			m.GetProjectMachineWorkflowsJSONFunc = func(context.Context, string, string) (*string, bool, error) { return nil, false, unavailable }
		}},
		"child read fails": {workflows: map[string]string{"root": providesRoot}, want: true, mutate: func(m *MockWorkflowResolver) {
			// An unqualified child is looked for among the owner's own first.
			m.GetProjectMachineWorkflowsJSONFunc = func(context.Context, string, string) (*string, bool, error) {
				encoded, err := projectconfig.EncodeCatalogJSON([]projectconfig.StoredWorkflow{{Slug: "root", Name: "root", RelativePath: ".reliant/workflows/root.yaml", YAMLContent: verdictRoot}})
				return encoded, true, err
			}
			m.GetUsableWorkflowBySlugFunc = func(_ context.Context, _, slug string) (*db.WorkflowDraft, error) {
				if slug == "child" {
					return nil, unavailable
				}
				return nil, nil
			}
		}},
		"preset read fails": {workflows: map[string]string{"root": providesPreset}, want: true, mutate: func(m *MockWorkflowResolver) {
			m.GetProjectMachinePresetsJSONFunc = func(context.Context, string, string) (*string, bool, error) { return nil, false, unavailable }
		}},
		"an unfinished draft, to test it": {workflow: "mine", kind: core.TriggerEventKindBuilderTest, want: true, mutate: unfinishedDraft},
		"an unfinished draft, to chat":    {workflow: "mine", mutate: unfinishedDraft},
	} {
		t.Run(name, func(t *testing.T) {
			resolver := machineStore(t, tc.workflows)
			if tc.mutate != nil {
				tc.mutate(resolver)
			}
			if tc.workflow == "" {
				tc.workflow = "project://root"
			}
			if tc.kind == "" {
				tc.kind = core.TriggerEventKindChatStart
			}
			l := &Launcher{repo: providesStore{MockWorkflowResolver: resolver}}
			provides := l.ProvidesWorkflow(context.Background(), tc.kind, Spec{OwnerUserID: uuid.NewString(), ProjectID: "project", Workflow: tc.workflow, Presets: tc.presets})
			assert.Equal(t, tc.want, provides(context.Background(), "m"))
		})
	}
}

func unfinishedDraft(m *MockWorkflowResolver) {
	m.GetWorkflowDraftBySlugFunc = func(context.Context, string, string) (*db.WorkflowDraft, error) {
		return &db.WorkflowDraft{Definition: verdictValidChild}, nil
	}
	m.GetUsableWorkflowBySlugFunc = func(_ context.Context, _, slug string) (*db.WorkflowDraft, error) {
		return nil, &db.WorkflowDraftNotRunnableError{Slug: slug}
	}
}
