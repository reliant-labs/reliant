package codemod

import (
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/releasekey"
	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_eslint.go — the exemption filter_toolbar needs in a Vite
// frontend's eslint.config.mjs, for a config the project has edited (forge
// project upgrade replaces an unedited one whole).

func init() {
	registerTemplateFix(templateFix{
		name:    "vite-eslint-filter-toolbar",
		version: releasekey.Next,
		short:   "Exempt filter_toolbar.tsx from react-refresh/only-export-components in a Vite frontend's eslint config",
		long: `Exempt src/components/ui/filter_toolbar.tsx from
react-refresh/only-export-components in a Vite frontend's eslint.config.mjs.

The component exports filterChipClass beside its components, so 'npm run lint'
warned in every Vite frontend that ran 'forge component install filter_toolbar'
(released in v1.41.0). The config already exempts data_table.tsx for the same
reason; this adds filter_toolbar.tsx to that list. A frontend without the
component is left alone.`,
		candidates: frontendFileCandidates([]string{"vite-spa"}, "eslint.config.mjs"),
		ready:      templateContains(templates.FrontendTemplates(), "vite-spa/eslint.config.mjs", viteESLintExemptNew),
		tier2:      true,
		rewriteIn:  rewriteViteESLintFilterToolbar,
	})
}

const (
	viteFilterToolbar   = "src/components/ui/filter_toolbar.tsx"
	viteESLintExemptOld = `files: ["src/components/ui/data_table.tsx"],`
	viteESLintExemptNew = `files: ["src/components/ui/data_table.tsx", "src/components/ui/filter_toolbar.tsx"],`
)

func rewriteViteESLintFilterToolbar(dir, rel string, src []byte) (out []byte, note, next string) {
	s := string(src)
	if strings.Contains(s, viteFilterToolbar) || !strings.Contains(s, "react-refresh/only-export-components") {
		return nil, "", ""
	}
	if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(path.Join(path.Dir(rel), viteFilterToolbar)))); err != nil {
		return nil, "", ""
	}
	if strings.Count(s, viteESLintExemptOld) != 1 {
		return nil, "", `turn "react-refresh/only-export-components" off for ` + viteFilterToolbar + ", which exports a helper beside its components"
	}
	return []byte(strings.Replace(s, viteESLintExemptOld, viteESLintExemptNew, 1)),
		"exempts filter_toolbar.tsx from react-refresh/only-export-components", ""
}
