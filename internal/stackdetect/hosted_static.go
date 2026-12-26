package stackdetect

import "sort"

// hostedStatic are the static-site stacks whose fixture internal/deploytarget's
// slow lane (TestStaticStacksBuildAndPublish) builds through forge's own
// static stage — the install, build_cmd and assemble every hosted, bucket and
// Firebase deploy runs — and finds an index.html in the published tree. Add a
// stack here only with its fixture under
// internal/deploytarget/testdata/static-stacks/: the fast
// TestHostedStaticStacksHaveFixtures refuses one without.
var hostedStatic = map[string]bool{
	"astro": true, "eleventy": true, "html": true, "hugo": true, "nuxt": true,
	"react-router-spa": true, "remix-spa": true, "sveltekit": true,
}

// HostedStaticStacks lists the static-site stacks the slow lane proves.
func HostedStaticStacks() []string {
	out := make([]string, 0, len(hostedStatic))
	for id := range hostedStatic {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
