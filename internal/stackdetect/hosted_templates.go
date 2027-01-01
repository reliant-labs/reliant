package stackdetect

// hostedTemplates are the dockerTemplates whose fixture
// internal/stackdocker's slow lane (TestTemplatesBuildAndServe) builds with
// `docker build` and serves over HTTP on the image's declared port. Add a
// stack here only with its fixture under internal/stackdocker/testdata/: the
// fast TestHostedTemplatesHaveFixtures refuses one without.
var hostedTemplates = map[string]bool{
	"nextjs": true, "remix": true, "sveltekit": true, "nuxt": true, "astro": true,
	"node":   true,
	"django": true, "fastapi": true, "flask": true, "python": true,
	"rails": true, "ruby": true,
	"go": true, "rust": true,
}
