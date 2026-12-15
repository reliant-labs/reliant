package gtm_test

import (
	"fmt"
	"testing"

	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignalDigestDelivery(t *testing.T) {
	_, nodes := seedNodes(t, "signal-watch")
	for _, count := range []int{8, 20} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			signals := make([]any, count)
			for i := range signals {
				signals[i] = map[string]any{"id": fmt.Sprintf("01AAAAAAAAAAAAAAAAAAAA%04d", i), "title": "Manual signal", "score": nil}
			}
			ctx := &wfcel.NodeResolutionContext{Inputs: map[string]any{"deliver": "inbox"}, Nodes: map[string]any{
				"pending": map[string]any{"data": map[string]any{"signals": signals}},
				"digest":  map[string]any{"items": signals, "needed": true},
				"notify":  map[string]any{"is_error": false},
			}}
			for _, format := range []string{"markdown", "slack"} {
				text := investorEval(t, nodes, "digest", format, ctx)
				assert.Contains(t, text, "unscored")
			}
			keyExpr := nodes["notify"]["params"].(map[string]any)["dedupe_key"].(string)
			key, err := wfcel.EvaluateTemplate(keyExpr, ctx)
			require.NoError(t, err)
			require.LessOrEqual(t, len(key.(string)), 200, "notify accepts the bounded key")
			again, err := wfcel.EvaluateTemplate(keyExpr, ctx)
			require.NoError(t, err)
			assert.Equal(t, key, again)
			mark, err := wfcel.EvaluateValue(nodes["mark"]["condition"].(string), ctx)
			require.NoError(t, err)
			assert.Equal(t, true, mark)
			ctx.Nodes["notify"] = map[string]any{"is_error": true}
			mark, err = wfcel.EvaluateValue(nodes["mark"]["condition"].(string), ctx)
			require.NoError(t, err)
			assert.Equal(t, false, mark)
		})
	}
}

func TestSignalSeenBatches(t *testing.T) {
	_, nodes := seedNodes(t, "signal-watch")
	items := make([]any, 1000)
	for i := range items {
		items[i] = map[string]any{"id": fmt.Sprintf("hn:%d", i)}
	}
	ctx := &wfcel.NodeResolutionContext{Nodes: map[string]any{"hn_items": map[string]any{"items": items}}}
	result, err := wfcel.EvaluateTemplate(nodes["unseen"]["items"].(string), ctx)
	require.NoError(t, err)
	batches := result.([]any)
	require.Len(t, batches, 2)
	for _, b := range batches {
		require.Len(t, b, 500)
	}
	ctx.Nodes["unseen"] = map[string]any{"_results": map[string]any{
		"0": map[string]any{"new_ids": batches[0], "is_error": false},
		"1": map[string]any{"new_ids": batches[1], "is_error": false},
	}}
	assert.Len(t, investorEval(t, nodes, "fresh", "new_ids", ctx), 1000)
	assert.Equal(t, false, investorEval(t, nodes, "fresh", "is_error", ctx))
}
