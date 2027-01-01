package codemod

import (
	"strings"
	"testing"
)

func TestNativeTelemetryOptInPreservesOwnedLayouts(t *testing.T) {
	t.Parallel()
	const fix = "native-telemetry-opt-in"
	const layoutPath = "frontends/mobile/app/_layout.tsx"
	const custom = "export default function MyLayout() { return null; }\n"
	dir := projectWithFrontend(t, "react-native", "mobile")
	tfWrite(t, dir, layoutPath, custom)
	if next := expectNoRewrite(t, dir, fix); len(next) != 1 || !strings.Contains(next[0], "observability/instrument/react-native") {
		t.Fatalf("expected one adoption note, got %v", next)
	}
	if got := tfRead(t, dir, layoutPath); got != custom {
		t.Fatalf("owned layout was changed to %q", got)
	}
	tfWrite(t, dir, layoutPath, "initNativeTelemetry();\n"+custom)
	if next := expectNoRewrite(t, dir, fix); len(next) != 0 {
		t.Fatalf("already wired: unexpected notes %v", next)
	}
}
