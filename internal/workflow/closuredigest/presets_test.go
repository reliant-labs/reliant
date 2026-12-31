// Copyright (c) 2025 Reliant Labs
package closuredigest

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cfg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/workflow/builtin"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

func presetSet(contents map[string]string) PresetLoader {
	return func(context.Context) ([]cfg.StoredPreset, error) {
		var out []cfg.StoredPreset
		for name, content := range contents {
			out = append(out, cfg.StoredPreset{Name: name, RelativePath: ".reliant/presets/" + name + ".yaml", YAMLContent: content})
		}
		return out, nil
	}
}

func digestWith(t *testing.T, c catalog, root string, presets PresetLoader, m mode) (string, string) {
	t.Helper()
	r, err := c.resolve(t, root)
	require.NoError(t, err)
	digest, reason, err := compute(context.Background(), r, Source{Load: c.loader(t), Presets: presets}, m)
	require.NoError(t, err)
	return digest, reason
}

const (
	agentRoot   = "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: kid\n    presets: {default: impl}\n"
	spawnRoot   = "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: call_llm\n    args:\n      tools_config:\n        spawn: [\"spawn:kid(impl)\"]\n"
	routerRoot  = "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: router\n    workflows:\n      - ref: kid\n        description: d\n"
	builtinRoot = "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    ref: builtin://helper\n"
)

// Project presets override builtin ones and can change an agent's prompt,
// tools and skills, so the pinned set is part of the closure of a workflow
// that chooses presets, and of nothing else.
func TestCompute_ProjectPresets(t *testing.T) {
	t.Parallel()
	on := mode{builtinByRef: true, projectPresets: true}
	off := mode{builtinByRef: true, projectPresets: false}
	kid := user(wf("kid"))
	helper := def{yaml: wf("helper"), source: "builtin"}
	v1 := presetSet(map[string]string{"impl": "name: impl\nparams: {model: a}\n", "other": "name: other\n"})
	v2 := presetSet(map[string]string{"impl": "name: impl\nparams: {model: b}\n", "other": "name: other\n"})
	v3 := presetSet(map[string]string{"impl": "name: impl\nparams: {model: a}\n", "other": "name: other\n", "new": "name: new\n"})

	for name, root := range map[string]string{"node presets": agentRoot, "spawn": spawnRoot, "router": routerRoot, "builtin child": builtinRoot} {
		c := catalog{"project://root": user(root), "project://kid": kid, "builtin://helper": helper}
		a, reason := digestWith(t, c, "root", v1, on)
		require.Empty(t, reason, name)
		again, _ := digestWith(t, c, "root", v1, on)
		assert.Equal(t, a, again, name)
		b, _ := digestWith(t, c, "root", v2, on)
		assert.NotEqual(t, a, b, "%s: editing a project preset changes the digest", name)
		added, _ := digestWith(t, c, "root", v3, on)
		assert.NotEqual(t, a, added, "%s: adding a project preset changes the digest", name)

		// Order of the stored set is irrelevant.
		reversed := func(ctx context.Context) ([]cfg.StoredPreset, error) {
			p, _ := v1(ctx)
			p[0], p[1] = p[1], p[0]
			return p, nil
		}
		same, _ := digestWith(t, c, "root", reversed, on)
		assert.Equal(t, a, same, name)

		// The switch off leaves presets out.
		offA, _ := digestWith(t, c, "root", v1, off)
		offB, _ := digestWith(t, c, "root", v2, off)
		assert.Equal(t, offA, offB, "%s: switched off, a preset edit is not seen", name)
		assert.NotEqual(t, a, offA, name)

		// No project presets, no entry: builtin presets are by name only,
		// so nothing of theirs is in the digest.
		none, _ := digestWith(t, c, "root", presetSet(nil), on)
		assert.Equal(t, offA, none, name)

		// A caller that gave no way to read presets fails closed, rather
		// than digesting as if the project had none.
		nothing, reason := digestWith(t, c, "root", nil, on)
		assert.Empty(t, nothing, name)
		assert.Equal(t, ReasonPresetsUnreadable, reason, name)
	}

	// A workflow that chooses no preset (a plain action workflow) is
	// unaffected by the project's presets.
	plain := catalog{"project://root": user(wf("root", "kid")), "project://kid": kid}
	p1, _ := digestWith(t, plain, "root", v1, on)
	p2, _ := digestWith(t, plain, "root", v2, on)
	assert.Equal(t, p1, p2)

	// A preset site in a child counts for the closure.
	c := catalog{"project://root": user(wf("root", "mid")), "project://mid": user(agentRoot), "project://kid": kid}
	a, _ := digestWith(t, c, "root", v1, on)
	b, _ := digestWith(t, c, "root", v2, on)
	assert.NotEqual(t, a, b)

	// The switch ships on.
	assert.True(t, projectPresetsInClosure)
	r, err := catalog{"project://root": user(agentRoot), "project://kid": kid}.resolve(t, "root")
	require.NoError(t, err)
	d1, _, err := Compute(context.Background(), r, Source{Load: c.loader(t), Presets: v1})
	require.NoError(t, err)
	d2, _, err := Compute(context.Background(), r, Source{Load: c.loader(t), Presets: v2})
	require.NoError(t, err)
	assert.NotEqual(t, d1, d2)
}

func TestCompute_PresetReadFailures(t *testing.T) {
	t.Parallel()
	on := mode{builtinByRef: true, projectPresets: true}
	c := catalog{"project://root": user(agentRoot), "project://kid": user(wf("kid"))}

	_, reason := digestWith(t, c, "root", func(context.Context) ([]cfg.StoredPreset, error) { return nil, ErrUnfrozen }, on)
	assert.Equal(t, ReasonUnfrozen, reason)
	digest, reason := digestWith(t, c, "root", func(context.Context) ([]cfg.StoredPreset, error) { return nil, errors.New("bad json") }, on)
	assert.Empty(t, digest)
	assert.Equal(t, ReasonPresetsUnreadable, reason)

	r, err := c.resolve(t, "root")
	require.NoError(t, err)
	_, reason, err = compute(context.Background(), r, Source{Load: c.loader(t), Presets: func(context.Context) ([]cfg.StoredPreset, error) {
		return nil, &workflowsource.StoreError{Err: errors.New("down")}
	}}, on)
	assert.Empty(t, reason)
	assert.Error(t, err, "a store failure is an error to retry")

	// Presets nobody asked for are never read, so no loader is needed either.
	plain := catalog{"project://root": user(wf("root")), "project://kid": user(wf("kid"))}
	digest, reason = digestWith(t, plain, "root", func(context.Context) ([]cfg.StoredPreset, error) { return nil, errors.New("never read") }, on)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)
	digest, reason = digestWith(t, plain, "root", nil, on)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)
}

// Without a catalog pin only builtin children are read, and the project's
// presets are not frozen either: the same rule for every caller.
func TestFrozenOnly(t *testing.T) {
	t.Parallel()
	c := catalog{
		"project://root":   user(agentRoot),
		"project://kid":    user(wf("kid")),
		"builtin://helper": {yaml: wf("helper"), source: "builtin"},
	}
	src := Source{Load: c.loader(t), Presets: presetSet(map[string]string{"impl": "name: impl\n"})}
	ctx := context.Background()

	pinned := FrozenOnly(src, "pin", "project")
	r, err := c.resolve(t, "root")
	require.NoError(t, err)
	digest, reason, err := Compute(ctx, r, pinned)
	require.NoError(t, err)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)

	for name, f := range map[string]Source{
		"no pin":     FrozenOnly(src, "", "project"),
		"no project": FrozenOnly(src, "pin", ""),
	} {
		digest, reason, err := Compute(ctx, r, f)
		require.NoError(t, err, name)
		assert.Empty(t, digest, name)
		assert.Equal(t, ReasonUnfrozen, reason, name)
	}

	// A builtin-only closure of a workflow with no project needs no pin.
	b := catalog{"project://root": user(builtinRoot), "builtin://helper": {yaml: wf("helper"), source: "builtin"}}
	br, err := b.resolve(t, "root")
	require.NoError(t, err)
	digest, reason, err = Compute(ctx, br, FrozenOnly(Source{Load: b.loader(t), Presets: noPresets}, "", ""))
	require.NoError(t, err)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)

	// With a project and no pin, the presets a builtin child would choose
	// are unfrozen too.
	_, reason, err = Compute(ctx, br, FrozenOnly(Source{Load: b.loader(t), Presets: src.Presets}, "", "project"))
	require.NoError(t, err)
	assert.Equal(t, ReasonUnfrozen, reason)
}

// Every builtin workflow's closure is static and builtin-only. A builtin
// enters a digest by its ref alone, so a release that gave one a ref built at
// run time, or one to a user's workflow, would let an approved workflow's
// behaviour change with no new approval. This fails the build instead.
//
// Each builtin is run from a project workflow that refs it, so the builtin is
// loaded and its own refs are judged; the test asserts the loader was asked
// for it, so it cannot pass without reading the builtin.
func TestEveryBuiltinsClosureIsStaticAndBuiltinOnly(t *testing.T) {
	t.Parallel()

	entries, err := fs.Glob(builtin.BuiltinWorkflowsFS, "*.yaml")
	require.NoError(t, err)
	names := []string{"compact"}
	for _, e := range entries {
		names = append(names, strings.TrimSuffix(e, ".yaml"))
	}
	require.Greater(t, len(names), 10, "the embedded workflows were found")

	for _, name := range names {
		var loaded []string
		load := func(_ context.Context, ref string) (*workflowref.Resolved, error) {
			parsed, err := workflowref.Parse(ref)
			if err != nil {
				return nil, err
			}
			if parsed.Kind != workflowref.Builtin {
				return nil, errors.New("not a builtin: " + ref)
			}
			loaded = append(loaded, ref)
			return workflowref.Resolve(ref, workflowref.Sources{})
		}
		def := wf("w", "builtin://"+name)
		digest, reason, err := Compute(context.Background(), &workflowref.Resolved{
			Ref:    workflowref.Ref{Raw: "w", Kind: workflowref.Project, Name: "w"},
			Source: workflowref.SourceProject, Path: ".reliant/workflows/w.yaml", YAML: []byte(def), Workflow: mustParse(t, def),
		}, Source{Load: load, Presets: noPresets})
		require.NoError(t, err, name)
		assert.Contains(t, loaded, "builtin://"+name, "the loader was asked for the builtin itself")
		assert.NotEmpty(t, digest, "builtin://%s must have a static, builtin-only closure; got reason %q", name, reason)
	}
}

// What applies presets at launch is not a preset site. The workflow's own
// `presets:`, a group input's presets, a preset-type input's default, and the
// presets a trigger or start_run assigns (on the trigger record, never in the
// workflow's YAML) all merge into the root's inputs,
// which are unbound by design: whoever starts a run chooses them, and the
// digest binds the definition, not the values it is started with. A project
// preset edit therefore changes nothing for a workflow whose only presets are
// these.
func TestLaunchTimePresetsAreInputsNotPresetSites(t *testing.T) {
	t.Parallel()
	const launch = `name: root
apiVersion: v2
presets:
  tag: agent
  default: impl
inputs:
  grp:
    type: group
    presets:
      tag: agent
      default: impl
  picked:
    type: preset
    tags: [agent]
    default: impl
entry: [s]
nodes:
  - id: s
    type: workflow
    ref: kid
`
	parsed, err := wfyaml.ParseWorkflow([]byte(launch))
	require.NoError(t, err)
	require.NotEmpty(t, parsed.GetPresets().GetDefault(), "the workflow's own presets parsed")
	require.NotNil(t, parsed.GetInputs()["grp"].GetGroupInput().GetPresets(), "the group input's presets parsed")
	require.NotNil(t, parsed.GetInputs()["picked"].GetPresetInput(), "the preset input parsed")
	assert.False(t, HasPresetSite(parsed))

	c := catalog{"project://root": user(launch), "project://kid": user(wf("kid"))}
	on := mode{builtinByRef: true, projectPresets: true}
	v1 := presetSet(map[string]string{"impl": "name: impl\nparams: {model: a}\n"})
	v2 := presetSet(map[string]string{"impl": "name: impl\nparams: {model: b}\n"})
	a, reason := digestWith(t, c, "root", v1, on)
	require.Empty(t, reason)
	b, _ := digestWith(t, c, "root", v2, on)
	assert.Equal(t, a, b)
	// Nor does it need a way to read presets.
	none, reason := digestWith(t, c, "root", nil, on)
	assert.Equal(t, a, none)
	assert.Empty(t, reason)
}
