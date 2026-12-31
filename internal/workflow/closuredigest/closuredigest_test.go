// Copyright (c) 2025 Reliant Labs
package closuredigest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	cfg "github.com/reliant-labs/reliant/internal/projectconfig"
	"github.com/reliant-labs/reliant/internal/workflow/workflowref"
	"github.com/reliant-labs/reliant/internal/workflow/workflowsource"
	wfyaml "github.com/reliant-labs/reliant/internal/workflow/yaml"
)

// catalog is a fake pinned catalog: ref key -> definition and where it came
// from.
type catalog map[string]def

type def struct {
	yaml, source, path string
}

func (c catalog) resolve(t *testing.T, ref string) (*workflowref.Resolved, error) {
	t.Helper()
	parsed, err := workflowref.Parse(ref)
	if err != nil {
		return nil, err
	}
	d, ok := c[parsed.Key()]
	if !ok {
		return nil, fmt.Errorf("%w: %s", workflowref.ErrNotFound, ref)
	}
	wf, err := wfyaml.ParseWorkflow([]byte(d.yaml))
	require.NoError(t, err, ref)
	return &workflowref.Resolved{Ref: parsed, Source: workflowref.Source(d.source), Path: d.path, YAML: []byte(d.yaml), Workflow: wf}, nil
}

func (c catalog) loader(t *testing.T) Loader {
	return func(_ context.Context, ref string) (*workflowref.Resolved, error) { return c.resolve(t, ref) }
}

// wf is a workflow whose nodes run each ref in turn.
func wf(name string, refs ...string) string {
	var b strings.Builder
	b.WriteString("name: " + name + "\nentry: [s]\nnodes:\n  - id: s\n    type: compact\n")
	for i, ref := range refs {
		fmt.Fprintf(&b, "  - id: r%d\n    type: workflow\n    ref: %q\n", i, ref)
	}
	return b.String()
}

func user(yaml string) def { return def{yaml: yaml, source: "user"} }

// digestOf computes the digest of the catalog's root with builtins by ref
// unless byContent.
func digestOf(t *testing.T, c catalog, root string, builtinByRef bool) (string, string) {
	t.Helper()
	r, err := c.resolve(t, root)
	require.NoError(t, err)
	digest, reason, err := compute(context.Background(), r, Source{Load: c.loader(t), Presets: noPresets}, mode{builtinByRef: builtinByRef})
	require.NoError(t, err)
	return digest, reason
}

func TestCompute_IsStableAndPrefixed(t *testing.T) {
	t.Parallel()
	c := catalog{"project://root": user(wf("root", "kid")), "project://kid": user(wf("kid"))}

	first, reason := digestOf(t, c, "root", true)
	second, _ := digestOf(t, c, "root", true)

	require.Empty(t, reason)
	assert.Equal(t, first, second)
	assert.True(t, strings.HasPrefix(first, "wfc1:"))
	assert.Len(t, first, len("wfc1:")+64)
}

func TestCompute_ChangesWhenTheRootOrAChildChanges(t *testing.T) {
	t.Parallel()
	base := func() catalog {
		return catalog{
			"project://root":     user(wf("root", "kid")),
			"project://kid":      user(wf("kid", "grandkid")),
			"project://grandkid": user(wf("grandkid")),
		}
	}
	want, _ := digestOf(t, base(), "root", true)

	for name, mutate := range map[string]func(catalog){
		"root":       func(c catalog) { c["project://root"] = user(wf("root", "kid") + "# edit\n") },
		"child":      func(c catalog) { c["project://kid"] = user(wf("kid", "grandkid") + "# edit\n") },
		"grandchild": func(c catalog) { c["project://grandkid"] = user(wf("grandkid") + "# edit\n") },
		"source": func(c catalog) {
			c["project://kid"] = def{yaml: wf("kid", "grandkid"), source: "project", path: ".reliant/workflows/kid.yaml"}
		},
		"path": func(c catalog) {
			c["project://grandkid"] = def{yaml: wf("grandkid"), source: "project", path: ".reliant/workflows/a.yaml"}
		},
	} {
		c := base()
		mutate(c)
		got, reason := digestOf(t, c, "root", true)
		require.Empty(t, reason, name)
		assert.NotEqual(t, want, got, "a changed %s must change the digest", name)
	}

	// A project child's file path is part of the identity: the same bytes at
	// another path are another workflow.
	a, b := base(), base()
	a["project://grandkid"] = def{yaml: wf("grandkid"), source: "project", path: ".reliant/workflows/a.yaml"}
	b["project://grandkid"] = def{yaml: wf("grandkid"), source: "project", path: ".reliant/workflows/b.yaml"}
	da, _ := digestOf(t, a, "root", true)
	db, _ := digestOf(t, b, "root", true)
	assert.NotEqual(t, da, db)
}

func TestCompute_DoesNotDependOnTheOrderEntriesAreMet(t *testing.T) {
	t.Parallel()
	// Two catalogs with the same members, whose lookups happen in another
	// order (the same root text; the children are met in the loader's order
	// of calls, which the root's ref order sets).
	root := user(wf("root", "a", "b", "c"))
	kids := catalog{"project://a": user(wf("a")), "project://b": user(wf("b")), "project://c": user(wf("c", "a"))}
	one, two := catalog{"project://root": root}, catalog{"project://root": root}
	for k, v := range kids {
		one[k], two[k] = v, v
	}
	var order []string
	r, err := two.resolve(t, "root")
	require.NoError(t, err)
	reversed := func(_ context.Context, ref string) (*workflowref.Resolved, error) {
		order = append(order, ref)
		return two.resolve(t, ref)
	}
	got, _, err := Compute(context.Background(), r, Source{Load: reversed, Presets: noPresets})
	require.NoError(t, err)
	want, _ := digestOf(t, one, "root", true)
	assert.Equal(t, want, got)
	assert.Equal(t, []string{"a", "b", "c"}, order)

	// Entries are sorted before they are hashed, so insertion order never shows.
	e := []entry{{"a", "user", "", "1"}, {"b", "user", "", "2"}, {"c", "user", "", "3"}}
	assert.Equal(t, combine(e), combine([]entry{e[2], e[0], e[1]}))
}

func TestCompute_FieldsCannotRunTogether(t *testing.T) {
	t.Parallel()
	assert.NotEqual(t,
		combine([]entry{{"ab", "c", "", "h"}}),
		combine([]entry{{"a", "bc", "", "h"}}))
	assert.NotEqual(t,
		combine([]entry{{"a", "b", "", ""}, {"c", "d", "", ""}}),
		combine([]entry{{"a", "b", "c", "d"}}))
}

// A builtin child enters by its ref alone, so an approval survives a
// release that changes it. This is the one switch (builtinChildByRef); both
// settings are tested.
func TestCompute_BuiltinChildren(t *testing.T) {
	t.Parallel()
	build := func(builtinYAML string) catalog {
		return catalog{
			"project://root":   user(wf("root", "builtin://helper", "kid")),
			"project://kid":    user(wf("kid")),
			"builtin://helper": {yaml: builtinYAML, source: "builtin"},
		}
	}
	v1 := wf("helper")
	v2 := wf("helper") + "# a release changed it\n"
	v3 := wf("helper", "kid") // and now it runs another workflow

	byRefA, reason := digestOf(t, build(v1), "root", true)
	require.Empty(t, reason)
	byRefB, _ := digestOf(t, build(v2), "root", true)
	assert.Equal(t, byRefA, byRefB, "by ref, a changed builtin keeps the digest")

	// A builtin's own refs are walked: one that runs a user workflow is
	// refused, since an edit to that workflow would otherwise go unseen.
	got, reason := digestOf(t, build(v3), "root", true)
	assert.Empty(t, got)
	assert.Equal(t, ReasonBuiltinRefsUserWorkflow, reason)

	byContentA, _ := digestOf(t, build(v1), "root", false)
	byContentB, _ := digestOf(t, build(v2), "root", false)
	assert.NotEqual(t, byContentA, byContentB, "by content, a changed builtin changes the digest")
	assert.NotEqual(t, byRefA, byContentA)

	// The switch ships on: by ref.
	assert.True(t, builtinChildByRef)
	r, err := build(v1).resolve(t, "root")
	require.NoError(t, err)
	shipped, _, err := Compute(context.Background(), r, Source{Load: build(v1).loader(t), Presets: noPresets})
	require.NoError(t, err)
	assert.Equal(t, byRefA, shipped)

	// By ref, the builtin is still part of the closure: dropping it changes it.
	without, _ := digestOf(t, catalog{"project://root": user(wf("root", "kid")), "project://kid": user(wf("kid"))}, "root", true)
	assert.NotEqual(t, byRefA, without)

	// A builtin that runs a ref built at run time is dynamic, by ref or not.
	dynamic := wf("helper") + "  - id: d\n    type: workflow\n    ref: \"{{ inputs.x }}\"\n"
	for _, byRef := range []bool{true, false} {
		got, reason := digestOf(t, build(dynamic), "root", byRef)
		assert.Empty(t, got, byRef)
		assert.Equal(t, ReasonDynamicRef, reason, byRef)
	}

	// A builtin that runs another builtin is followed, and that one enters
	// by ref too: a release changing either leaves the digest alone.
	nested := func(inner string) catalog {
		c := build(wf("helper", "builtin://inner"))
		c["builtin://inner"] = def{yaml: inner, source: "builtin"}
		return c
	}
	n1, reason := digestOf(t, nested(wf("inner")), "root", true)
	require.Empty(t, reason)
	n2, _ := digestOf(t, nested(wf("inner")+"# release\n"), "root", true)
	assert.Equal(t, n1, n2)
	assert.NotEqual(t, byRefA, n1, "the builtin it runs is part of the closure")
	// Unresolvable inside a builtin is unresolvable.
	got, reason = digestOf(t, build(wf("helper", "builtin://gone")), "root", true)
	assert.Empty(t, got)
	assert.Equal(t, ReasonUnresolvable, reason)
}

func TestCompute_DynamicRefsGiveNoDigest(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"workflow ref":     wf("root", "{{ inputs.flow }}"),
		"loop ref":         "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: loop\n    while: \"true\"\n    ref: \"{{ inputs.flow }}\"\n",
		"router candidate": "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: router\n    workflows:\n      - ref: \"{{ inputs.flow }}\"\n        description: d\n",
		"inline body":      "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    inline:\n      entry: [x]\n      nodes:\n        - id: x\n          type: workflow\n          ref: \"{{ inputs.flow }}\"\n",
		"on_failure":       wf("root") + "on_failure:\n  nodes:\n    - id: x\n      type: workflow\n      ref: \"{{ inputs.flow }}\"\n  entry: [x]\n",
		"finally":          wf("root") + "finally:\n  nodes:\n    - id: x\n      type: workflow\n      ref: \"{{ inputs.flow }}\"\n  entry: [x]\n",
	}
	for name, root := range cases {
		c := catalog{"project://root": user(root)}
		digest, reason := digestOf(t, c, "root", true)
		assert.Empty(t, digest, name)
		assert.Equal(t, ReasonDynamicRef, reason, name)
	}

	// A dynamic ref in a child, however deep, makes the root's digest "".
	c := catalog{
		"project://root": user(wf("root", "kid")),
		"project://kid":  user(wf("kid", "{{ inputs.flow }}")),
	}
	digest, reason := digestOf(t, c, "root", true)
	assert.Empty(t, digest)
	assert.Equal(t, ReasonDynamicRef, reason)
}

func TestCompute_FollowsEveryKindOfRef(t *testing.T) {
	t.Parallel()
	kid := user(wf("kid"))
	for name, root := range map[string]string{
		"workflow node":    wf("root", "kid"),
		"loop node":        "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: loop\n    while: \"true\"\n    ref: kid\n",
		"router candidate": "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: router\n    workflows:\n      - ref: kid\n        description: d\n",
		"inline body":      "name: root\nentry: [s]\nnodes:\n  - id: s\n    type: workflow\n    inline:\n      entry: [x]\n      nodes:\n        - id: x\n          type: workflow\n          ref: kid\n",
		"on_failure":       wf("root") + "on_failure:\n  nodes:\n    - id: x\n      type: workflow\n      ref: kid\n  entry: [x]\n",
		"finally":          wf("root") + "finally:\n  nodes:\n    - id: x\n      type: workflow\n      ref: kid\n  entry: [x]\n",
	} {
		c := catalog{"project://root": user(root), "project://kid": kid}
		before, reason := digestOf(t, c, "root", true)
		require.Empty(t, reason, name)
		require.NotEmpty(t, before, name)

		c["project://kid"] = user(wf("kid") + "# edit\n")
		after, _ := digestOf(t, c, "root", true)
		assert.NotEqual(t, before, after, "%s: an edit to the child it runs must change the digest", name)
	}
}

func TestCompute_UnresolvableRefGivesNoDigest(t *testing.T) {
	t.Parallel()
	c := catalog{"project://root": user(wf("root", "missing"))}
	digest, reason := digestOf(t, c, "root", true)
	assert.Empty(t, digest)
	assert.Equal(t, ReasonUnresolvable, reason)

	// A ref that does not even parse.
	c = catalog{"project://root": user(wf("root", "ftp://nope"))}
	digest, reason = digestOf(t, c, "root", true)
	assert.Empty(t, digest)
	assert.Equal(t, ReasonUnresolvable, reason)
}

func TestCompute_ErrorsAreNotVerdicts(t *testing.T) {
	t.Parallel()
	c := catalog{"project://root": user(wf("root", "kid"))}
	r, err := c.resolve(t, "root")
	require.NoError(t, err)

	// A store failure is an error to retry, not "this closure is bad".
	storeFailure := func(context.Context, string) (*workflowref.Resolved, error) {
		return nil, &workflowsource.StoreError{Err: errors.New("store down")}
	}
	digest, reason, err := Compute(context.Background(), r, Source{Load: storeFailure})
	assert.Empty(t, digest)
	assert.Empty(t, reason)
	assert.Error(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err = Compute(ctx, r, Source{Load: func(context.Context, string) (*workflowref.Resolved, error) {
		return nil, fmt.Errorf("read: %w", ctx.Err())
	}})
	assert.ErrorIs(t, err, context.Canceled)

	// A catalog that is not frozen is a reason, not an error.
	digest, reason, err = Compute(context.Background(), r, Source{Load: func(context.Context, string) (*workflowref.Resolved, error) {
		return nil, ErrUnfrozen
	}})
	require.NoError(t, err)
	assert.Empty(t, digest)
	assert.Equal(t, ReasonUnfrozen, reason)

	// Nothing to hash is a reason too.
	digest, reason, err = Compute(context.Background(), nil, Source{Load: c.loader(t)})
	require.NoError(t, err)
	assert.Empty(t, digest)
	assert.Equal(t, ReasonUnresolvable, reason)
}

func TestCompute_CyclesAndSelfRefsTerminate(t *testing.T) {
	t.Parallel()
	selfRef := catalog{"project://root": user(wf("root", "root"))}
	digest, reason := digestOf(t, selfRef, "root", true)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)

	// The same ref spelled another way is still the root.
	spelled := catalog{"project://root": user(wf("root", "project://Root"))}
	digest, reason = digestOf(t, spelled, "root", true)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)

	cycle := catalog{
		"project://root": user(wf("root", "a")),
		"project://a":    user(wf("a", "b")),
		"project://b":    user(wf("b", "a", "root")),
	}
	digest, reason = digestOf(t, cycle, "root", true)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)

	// An edit inside the cycle still shows.
	cycle["project://b"] = user(wf("b", "a", "root") + "# edit\n")
	edited, _ := digestOf(t, cycle, "root", true)
	assert.NotEqual(t, digest, edited)
}

func TestCompute_BoundsDepthAndWidth(t *testing.T) {
	t.Parallel()
	chain := func(n int) catalog {
		c := catalog{"project://w0": user(wf("w0", "w1"))}
		for i := 1; i <= n; i++ {
			var refs []string
			if i < n {
				refs = []string{fmt.Sprintf("w%d", i+1)}
			}
			c[fmt.Sprintf("project://w%d", i)] = user(wf(fmt.Sprintf("w%d", i), refs...))
		}
		return c
	}
	// MaxDepth levels below the root is the deepest allowed.
	digest, reason := digestOf(t, chain(MaxDepth), "w0", true)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)

	digest, reason = digestOf(t, chain(MaxDepth+1), "w0", true)
	assert.Empty(t, digest)
	assert.Equal(t, ReasonTooLarge, reason)

	wide := func(n int) catalog {
		var refs []string
		c := catalog{}
		for i := 0; i < n; i++ {
			name := fmt.Sprintf("k%d", i)
			refs = append(refs, name)
			c["project://"+name] = user(wf(name))
		}
		c["project://root"] = user(wf("root", refs...))
		return c
	}
	digest, reason = digestOf(t, wide(MaxRefs), "root", true)
	assert.NotEmpty(t, digest)
	assert.Empty(t, reason)

	digest, reason = digestOf(t, wide(MaxRefs+1), "root", true)
	assert.Empty(t, digest)
	assert.Equal(t, ReasonTooLarge, reason)
}

func TestRefSites(t *testing.T) {
	t.Parallel()
	parsed, err := wfyaml.ParseWorkflow([]byte("name: root\nentry: [s]\nnodes:\n" +
		"  - id: s\n    type: workflow\n    ref: kid\n" +
		"  - id: l\n    type: loop\n    while: \"true\"\n    ref: \"{{ inputs.x }}\"\n" +
		"  - id: r\n    type: router\n    workflows:\n      - ref: other\n        description: d\n"))
	require.NoError(t, err)
	assert.Equal(t, []Site{
		{Node: "s", Ref: "kid"},
		{Node: "l", Ref: "{{ inputs.x }}", Expr: true},
		{Node: "r", Ref: "other"},
	}, RefSites(parsed))
}

func mustParse(t *testing.T, yaml string) *reliantv1.Workflow {
	t.Helper()
	w, err := wfyaml.ParseWorkflow([]byte(yaml))
	require.NoError(t, err)
	return w
}

// noPresets is a project with no presets (or no project): a loader, never nil.
func noPresets(context.Context) ([]cfg.StoredPreset, error) { return nil, nil }
