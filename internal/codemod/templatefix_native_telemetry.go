package codemod

import (
	"bytes"

	"github.com/reliant-labs/forge/internal/releasekey"
	"github.com/reliant-labs/forge/internal/templates"
)

func init() {
	registerTemplateFix(templateFix{
		name:       "native-telemetry-opt-in",
		version:    releasekey.Next,
		short:      "Show existing Expo apps how to opt into session and JavaScript error telemetry",
		long:       "Advise only. Installing a global error handler and choosing a destination are app decisions. This fix never overwrites the root layout or turns on collection. Follow observability/instrument/react-native to adopt the runtime.",
		candidates: frontendFileCandidates([]string{"react-native"}, "app/_layout.tsx"),
		ready:      templateContains(templates.FrontendTemplates(), "react-native/app/_layout.tsx.tmpl", "initNativeTelemetry"),
		rewrite: func(_ string, src []byte) ([]byte, string, string) {
			if bytes.Contains(src, []byte("initNativeTelemetry")) || bytes.Contains(src, []byte("forge-web-runtime/native-telemetry")) {
				return nil, "", ""
			}
			return nil, "", "To opt into mobile sessions and JavaScript error telemetry, follow `forge skill load observability/instrument/react-native`. Keep your existing layout and error handlers; no endpoint is configured by this fix."
		},
	})
}
