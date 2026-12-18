package envdoc

import (
	"strings"
	"testing"
)

func TestClientAppsDocument(t *testing.T) {
	for _, platform := range []string{"ios", "android", "react-native"} {
		t.Run(platform, func(t *testing.T) {
			dir := t.TempDir()
			writeDoc(t, dir, "prod.yaml", monitoringOnly+"  client_apps: [{name: mobile, platform: "+platform+", app_id: com.example.app}]\n")
			o := loadOutput(t, dir, "prod")["observability"].(map[string]any)
			app := o["client_apps"].([]any)[0].(map[string]any)
			if app["name"] != "mobile" || app["platform"] != platform || app["app_id"] != "com.example.app" {
				t.Fatalf("app = %v", app)
			}
		})
	}
}

func TestClientAppsDocumentRejectsInvalidDeclarations(t *testing.T) {
	valid := "{name: mobile, platform: ios, app_id: com.example.app}"
	for _, field := range []string{"name", "platform", "app_id"} {
		for _, value := range []string{"missing", "null", "''", "invalid"} {
			t.Run(field+"/"+value, func(t *testing.T) {
				app := map[string]string{"name": "mobile", "platform": "ios", "app_id": "com.example.app"}
				app[field] = value
				if value == "invalid" {
					app[field] = "'!invalid'"
				}
				parts := []string{}
				for _, k := range []string{"name", "platform", "app_id"} {
					if app[k] != "missing" {
						parts = append(parts, k+": "+app[k])
					}
				}
				rejectClientApps(t, "  client_apps: [{"+strings.Join(parts, ", ")+"}]\n")
			})
		}
	}
	for _, declaration := range []string{
		"  client_apps: [" + valid + ", " + valid + "]\n",
		"  enabled: false\n  client_apps: [" + valid + "]\n",
		"  client_apps: [{name: '" + strings.Repeat("a", 64) + "', platform: ios, app_id: com.app}]\n",
		"  client_apps: [{name: mobile, platform: ios, app_id: '" + strings.Repeat("a", 256) + "'}]\n",
	} {
		rejectClientApps(t, declaration)
	}
}

func rejectClientApps(t *testing.T, declaration string) {
	t.Helper()
	dir := t.TempDir()
	writeDoc(t, dir, "prod.yaml", monitoringOnly+declaration)
	if _, _, err := Load(dir, "prod", Options{}); err == nil || !strings.Contains(err.Error(), "client_apps") {
		t.Fatalf("Load error = %v, want client_apps refusal", err)
	}
}
