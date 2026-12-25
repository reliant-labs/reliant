package wfcel

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSettledAtDispatch(t *testing.T) {
	t.Parallel()
	for expr, want := range map[string]bool{
		`true`:                          true,
		`inputs.quiet`:                  true,
		`!inputs.quiet && iter.index>0`: true,
		`has(inputs.style) ? inputs.style : 'info'`: true,
		`inputs['mode'] in ['a', 'b']`:              true,
		`size(inputs.items) > -1`:                   true,
		`workflow.name.startsWith('x')`:             true,
		`trigger.kind == 'schedule'`:                true,
		`output.message.text != ''`:                 false,
		`has(output.tool_calls)`:                    false,
		`inputs.quiet || output.done`:               false,
		`nodes.check.status == 'ok'`:                false,
		`outputs.done`:                              false,
		`previous.done`:                             false,
		`now() > '2026'`:                            false,
		`inputs.items.exists(i, i == 'x')`:          false,
		`someLaterFunction(inputs.x)`:               false,
	} {
		got, err := SettledAtDispatch([]string{expr})
		require.NoError(t, err, expr)
		require.Equal(t, want, got, expr)
	}

	got, err := SettledAtDispatch([]string{`inputs.a`, `output.b`})
	require.NoError(t, err)
	require.False(t, got, "one unsettled expression is enough")

	got, err = SettledAtDispatch([]string{`inputs.a ==`})
	require.Error(t, err)
	require.False(t, got)
}
