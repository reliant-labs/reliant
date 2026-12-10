package hosteduse

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/reliant-labs/reliant/internal/db/core"
	"github.com/reliant-labs/reliant/internal/stepsecrets"
)

var testDigest = "wfc1:" + strings.Repeat("ab", 32)

func redeemWith(t *testing.T, p *core.RunDefinitionProvenance, provErr error) (*Metadata, error) {
	t.Helper()
	store := &memoryStore{provenance: p, provenanceErr: provErr}
	digest := stepsecrets.RefsDigest([]stepsecrets.Ref{traderRef})
	var (
		meta *Metadata
		err  error
	)
	actionTest(t, "Action", func(ctx context.Context) error {
		ok, cerr := store.CreateHostedHTTPActionTicket(ctx, ticketFor(ctx, "t", "", digest))
		require.NoError(t, cerr)
		require.True(t, ok)
		meta, err = Redeem(ctx, store, RedeemRequest{"t", "", digest})
		return nil
	})
	return meta, err
}

func wire(t *testing.T, m *Metadata) map[string]any {
	t.Helper()
	raw, err := json.Marshal(m)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

// A resolve ticket redeems to the run's own record of what it is running, read
// server-side: the root's source and ref, the digest of its closure, and the
// shadow marks.
func TestRedeemCarriesTheRunsRootIdentity(t *testing.T) {
	cases := []struct {
		name string
		prov core.RunDefinitionProvenance
		want map[string]any
	}{
		{"account root", core.RunDefinitionProvenance{Recorded: true, Ref: "trader-bot", Source: "user", ShadowKnown: true, DraftID: "draft-1", ClosureDigest: testDigest},
			map[string]any{"root_source": "account", "root_ref": "draft-1", "closure_digest": testDigest, "shadowed": false, "children_shadowed": false}},
		{"project root", core.RunDefinitionProvenance{Recorded: true, Ref: "trader-bot", Source: "project", ShadowKnown: true, Path: ".reliant/workflows/trader-bot.yaml", ClosureDigest: testDigest},
			map[string]any{"root_source": "project", "root_ref": ".reliant/workflows/trader-bot.yaml", "root_path": ".reliant/workflows/trader-bot.yaml", "closure_digest": testDigest, "shadowed": false, "children_shadowed": false}},
		{"nested repo project root, path cleaned", core.RunDefinitionProvenance{Recorded: true, Source: "project", ShadowKnown: true, Path: "svc//api/./.reliant/workflows/x.yaml"},
			map[string]any{"root_source": "project", "root_ref": "svc/api/.reliant/workflows/x.yaml", "root_path": "svc/api/.reliant/workflows/x.yaml", "shadowed": false, "children_shadowed": false}},
		{"builtin root has no source to bind", core.RunDefinitionProvenance{Recorded: true, Ref: "builtin://agent", Source: "builtin", ShadowKnown: true, ClosureDigest: testDigest},
			map[string]any{"shadowed": false, "children_shadowed": false}},
		{"account root, digest not computed: omitted", core.RunDefinitionProvenance{Recorded: true, Source: "user", ShadowKnown: true, DraftID: "draft-1"},
			map[string]any{"root_source": "account", "root_ref": "draft-1", "shadowed": false, "children_shadowed": false}},
		{"account root, malformed digest: omitted", core.RunDefinitionProvenance{Recorded: true, Source: "user", ShadowKnown: true, DraftID: "draft-1", ClosureDigest: "wfc1:XYZ"},
			map[string]any{"root_source": "account", "root_ref": "draft-1", "shadowed": false, "children_shadowed": false}},
		{"account root that cannot be pinned to a saved workflow: no source", core.RunDefinitionProvenance{Recorded: true, Source: "user", ShadowKnown: true, ClosureDigest: testDigest},
			map[string]any{"shadowed": false, "children_shadowed": false}},
		{"project root with an unusable path: no source", core.RunDefinitionProvenance{Recorded: true, Source: "project", ShadowKnown: true, Path: "../x.yaml", ClosureDigest: testDigest},
			map[string]any{"shadowed": false, "children_shadowed": false}},
		{"project root shadowing an account workflow", core.RunDefinitionProvenance{Recorded: true, Ref: "trader-bot", Source: "project", ShadowKnown: true, Shadowed: `your account workflow "trader-bot"`, Path: "w/a.yaml"},
			map[string]any{"root_source": "project", "root_ref": "w/a.yaml", "root_path": "w/a.yaml", "shadowed": true, "children_shadowed": false}},
		{"account root that passed over a project file is not shadowed", core.RunDefinitionProvenance{Recorded: true, Source: "user", ShadowKnown: true, Shadowed: "the project file", DraftID: "d"},
			map[string]any{"root_source": "account", "root_ref": "d", "shadowed": false, "children_shadowed": false}},
		{"a child loaded in a shadowing project file", core.RunDefinitionProvenance{Recorded: true, Source: "user", ShadowKnown: true, DraftID: "d", ShadowedChildren: true, ClosureDigest: testDigest},
			map[string]any{"root_source": "account", "root_ref": "d", "closure_digest": testDigest, "shadowed": true, "children_shadowed": true}},
		{"a child shadowed under a builtin root", core.RunDefinitionProvenance{Recorded: true, Source: "builtin", ShadowKnown: true, ShadowedChildren: true},
			map[string]any{"shadowed": true, "children_shadowed": true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prov := tc.prov
			meta, err := redeemWith(t, &prov, nil)
			require.NoError(t, err)
			got := wire(t, meta)
			for _, k := range []string{"owner_user_id", "project_id", "workflow_id", "workflow_name", "node_id", "run_id", "expires_at"} {
				assert.Contains(t, got, k)
				delete(got, k)
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

// A run that recorded no source, one recorded before the shadow marks existed
// and an unreadable record all refuse the redemption: the controller could
// otherwise match an entry it should not.
func TestRedeemRefusesARunWithoutAUsableSourceRecord(t *testing.T) {
	for name, tc := range map[string]struct {
		prov *core.RunDefinitionProvenance
		err  error
	}{
		"no source recorded":        {&core.RunDefinitionProvenance{}, nil},
		"recorded before shadowing": {&core.RunDefinitionProvenance{Recorded: true, Source: "user"}, nil},
		"unreadable":                {nil, errors.New("db down")},
	} {
		t.Run(name, func(t *testing.T) {
			meta, err := redeemWith(t, tc.prov, tc.err)
			require.Error(t, err)
			assert.Nil(t, meta)
			assert.NotContains(t, err.Error(), "db down")
		})
	}
}

// The grant path never reads the run's source: it is the hosted-use path, not
// a secret's.
func TestRedeemWithAGrantCarriesNoSourceFields(t *testing.T) {
	store := &memoryStore{provenanceErr: errors.New("must not be read")}
	digest := stepsecrets.RefsDigest([]stepsecrets.Ref{traderRef})
	actionTest(t, "Action", func(ctx context.Context) error {
		ok, err := store.CreateHostedHTTPActionTicket(ctx, ticketFor(ctx, "g", "approved-grant", digest))
		require.NoError(t, err)
		require.True(t, ok)
		meta, err := Redeem(ctx, store, RedeemRequest{"g", "approved-grant", digest})
		require.NoError(t, err)
		assert.Nil(t, meta.Shadowed)
		assert.Empty(t, meta.RootSource)
		return nil
	})
}
