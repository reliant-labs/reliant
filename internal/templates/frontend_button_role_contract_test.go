package templates

import (
	"regexp"
	"testing"

	"github.com/reliant-labs/forge/pkg/components"
	"github.com/reliant-labs/forge/pkg/components/native"
)

// The filled actions share roles, not literals or interaction styles.
// Secondary is deliberately not mapped: web uses an ink overlay rather
// than the native muted fill.
func TestFilledButtonColorRoles(t *testing.T) {
	t.Parallel()

	webButton, err := components.NewLibrary().Get("button_classes")
	if err != nil {
		t.Fatal(err)
	}
	webVariants := parseButtonVariants(t, webButton)
	lib := native.NewLibrary()
	nativeButton, err := lib.Get("button")
	if err != nil {
		t.Fatal(err)
	}
	nativeTokens, err := lib.Tokens()
	if err != nil {
		t.Fatal(err)
	}

	webSchemes := map[string]*regexp.Regexp{
		"light":         themeAtBlock,
		"system dark":   regexp.MustCompile(`(?s):root:not\(\[data-theme="light"\]\)\s*\{([^}]*)\}`),
		"explicit dark": darkRootBlock,
	}
	webBlocks := make(map[string]string)
	for kind, path := range paletteFiles {
		css := renderPalette(t, kind)
		for scheme, block := range webSchemes {
			webBlocks[path+"/"+scheme] = filledButtonRoleBlock(t, css, block)
		}
	}
	nativeBlocks := make(map[string]string)
	for _, scheme := range []string{"light", "dark"} {
		nativeBlocks[scheme] = filledButtonRoleBlock(t, nativeTokens, regexp.MustCompile(`(?s)\b`+scheme+`:\s*\{([^}]*)\}`))
	}

	for _, roles := range []struct {
		variant, webFill, webText, nativeFill, nativeText string
	}{
		{"primary", "accent", "on-accent", "primary", "primaryForeground"},
		{"danger", "danger", "on-danger", "destructive", "destructiveForeground"},
	} {
		t.Run(roles.variant, func(t *testing.T) {
			rest := webVariants[roles.variant][0]
			for _, binding := range []struct {
				role, want string
				got        *paint
			}{
				{"fill", roles.webFill, rest.fill}, {"text", roles.webText, rest.text},
			} {
				if got := binding.got; got == nil || got.token != binding.want || got.alpha != 1 {
					t.Errorf("web resting %s = %+v, want solid %s", binding.role, got, binding.want)
				}
			}
			for _, binding := range []struct{ field, token string }{
				{"backgroundColor", roles.nativeFill}, {"color", roles.nativeText},
			} {
				// Match the variant and property together, not a bare token
				// reference that could belong to another variant or field.
				re := regexp.MustCompile(`(?s)\b` + roles.variant + `:\s*\{\s*(?:container:\s*\{\s*)?` + binding.field + `:\s*p\.(\w+)`)
				if got := re.FindStringSubmatch(nativeButton); len(got) != 2 || got[1] != binding.token {
					t.Errorf("native %s binding = %v, want p.%s", binding.field, got, binding.token)
				}
			}
			for _, token := range []string{roles.webFill, roles.webText} {
				re := regexp.MustCompile(`(?m)^\s*--color-` + token + `:\s*[^;{}\s][^;{}]*;`)
				for mode, block := range webBlocks {
					if count := len(re.FindAllString(block, -1)); count != 1 {
						t.Errorf("%s: %d declarations of --color-%s, want 1", mode, count, token)
					}
				}
			}
			for _, token := range []string{roles.nativeFill, roles.nativeText} {
				re := regexp.MustCompile(`(?m)^\s*` + token + `:\s*"[^"\n]+"\s*,`)
				for mode, block := range nativeBlocks {
					if count := len(re.FindAllString(block, -1)); count != 1 {
						t.Errorf("native %s: %d declarations of %s, want 1", mode, count, token)
					}
				}
			}
		})
	}
}

func filledButtonRoleBlock(t *testing.T, src string, re *regexp.Regexp) string {
	t.Helper()
	matches := re.FindAllStringSubmatch(src, -1)
	if len(matches) != 1 {
		t.Fatalf("found %d blocks matching %s, want 1", len(matches), re)
	}
	return matches[0][1]
}
