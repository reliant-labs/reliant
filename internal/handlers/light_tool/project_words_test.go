package light_tool

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// projectWords is the SHA-256 of all a model is told of the tools on calls in a
// project (TestProjectCallsKeepTheirWords).
const projectWords = "c70c242e9cd59c6ad752deb5a1fe0e198e2984d69bbb6536efb47756b397f0d5"

// A model's choice of tool can turn on words that have nothing to do with the
// request, so what calls in a project are told changes only on purpose: fitting
// the tools to another kind of chat must leave it as it was, byte for byte.
// After a change that is meant, run scripts/voice-tool-eval.sh, compare it with
// a run from before, and then put the new sum here.
func TestProjectCallsKeepTheirWords(t *testing.T) {
	sum := sha256.New()
	write := json.NewEncoder(sum)
	for _, sc := range []scope{
		{},
		{chatID: "c-1", repository: "acme/web"},
		{chatID: "c-1", repository: "acme/web", forgeApp: "shop", forgeApps: []string{"shop"}},
		{chatID: "c-1", forgeApps: []string{"blog", "shop"}},
		{chatID: "c-1", repository: "acme/web", forgeApp: "shop", forgeApps: []string{"shop", "blog"}, shared: true},
	} {
		for _, apps := range [][]string{nil, {appForge}, {appGitHub}, slices.Sorted(maps.Keys(appNames))} {
			require.NoError(t, write.Encode(instructionsFor(offeredFor(apps), sc)))
		}
		for _, tl := range catalog {
			p := tl.proto(sc)
			require.NoError(t, write.Encode([]any{p.GetName(), p.GetDescription(), p.GetParametersJson(), p.GetClass(), p.GetRunner(), p.GetApp(), p.GetDisplayName(), p.GetWithheldAfterUntrusted(), tl.personal(), tl.memory}))
		}
	}
	require.NoError(t, write.Encode(untrustedNotice))
	assert.Equal(t, projectWords, hex.EncodeToString(sum.Sum(nil)))
}
