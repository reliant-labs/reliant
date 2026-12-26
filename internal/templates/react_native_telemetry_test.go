package templates

import (
	"strings"
	"testing"
)

func TestNativeTelemetryTemplateRender(t *testing.T) {
	data := telemetryData("static")
	data.FrontendName = "mobile-app"
	src := renderTelemetryTmpl(t, "react-native/src/lib/telemetry.ts.tmpl", data)
	layout := renderTelemetryTmpl(t, "react-native/app/_layout.tsx.tmpl", data)
	manifest := renderTelemetryTmpl(t, "react-native/package.json.tmpl", data)
	for _, want := range []string{`|| "mobile-app"`, `EXPO_PUBLIC_FORGE_OTEL_LOGS_URL`, `EXPO_PUBLIC_ENVIRONMENT`, `expo/fetch`, `nativeBuildVersion`, `getGlobalHandler`, `previous(error, isFatal)`} {
		if !strings.Contains(src, want) {
			t.Errorf("telemetry missing %q", want)
		}
	}
	for _, secret := range []string{"OTEL_EXPORTER_OTLP_HEADERS", "EXPO_PUBLIC_FORGE_TOKEN", "Authorization"} {
		if strings.Contains(src, secret) {
			t.Errorf("client contains secret setting %q", secret)
		}
	}
	if !strings.Contains(manifest, `"expo-application": "~58.1.2"`) {
		t.Error("missing SDK-compatible expo-application")
	}
	devlog, telemetry := strings.Index(layout, `installNativeDevLogging()`), strings.Index(layout, `initNativeTelemetry();`)
	if devlog < 0 || telemetry < devlog {
		t.Error("telemetry must chain after devlog")
	}
}
