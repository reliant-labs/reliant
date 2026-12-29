package validation

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Parsing CEL was a third of a workflow's validation. A string that cannot
// read `secrets` is not parsed to say so, and an expression is parsed once
// however often its reads are analysed.
func TestValidationDoesNotParseAgain(t *testing.T) {
	const expr = "has(nodes.build.output) && nodes.build.output.ok == true && inputs.name != ''"
	result := NewResult()
	require.Zero(t, testing.AllocsPerRun(10, func() {
		checkSecretsString("{{ "+expr+" }}", false, nil, result)
	}), "a string without the word secrets is parsed")

	noRisk := func([]string) []accessRisk { return nil }
	first, _, err := guardParser.Parse(expr)
	require.NoError(t, err)
	parse := testing.AllocsPerRun(10, func() {
		env, _ := guardParseEnv()
		_, _ = env.Parse(expr)
	})
	require.Less(t, testing.AllocsPerRun(10, func() { analyzeGuardedAccess(expr, newFactSet(), noRisk) }), parse/2,
		"an expression already parsed is parsed again")
	again, _, err := guardParser.Parse(expr)
	require.NoError(t, err)
	require.Same(t, first, again)
}

// The shortcut never hides a read of a secret.
func TestCheckSecretsStringStillFindsEveryRead(t *testing.T) {
	for _, tc := range []struct {
		s      string
		rawCEL bool
		reads  bool
	}{
		{s: "Bearer {{ secrets.TOKEN }}", reads: true},
		{s: "{{ inputs.a + secrets['TOKEN'] }}", reads: true},
		{s: "secrets.TOKEN != ''", rawCEL: true, reads: true},
		{s: "secrets.TOKEN is only text here"},
		{s: "{{ 'the word secrets' }}"},
		{s: "{{ inputs.secrets }}"},
	} {
		result := NewResult()
		checkSecretsString(tc.s, tc.rawCEL, nil, result)
		require.Equal(t, tc.reads, result.HasErrors(), tc.s)
	}
}
