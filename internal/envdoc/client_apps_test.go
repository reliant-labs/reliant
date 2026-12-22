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

// noObservability is a document with no telemetry declared: native sign-in's
// apps must not depend on it.
const noObservability = `apiVersion: forge.dev/env/v1
project: shop
env: prod
control_plane: {}
`

func TestTopLevelClientAppsDocument(t *testing.T) {
	const app = "  - {name: mobile, platform: react-native, app_id: com.example.app, sign_in: true, redirect_path: /auth/cb, " +
		"universal_link: 'https://links.example.com/auth/handoff/callback', apple_team_id: ABCDE12345}\n"
	t.Run("declared with no observability", func(t *testing.T) {
		dir := t.TempDir()
		writeDoc(t, dir, "prod.yaml", noObservability+"client_apps:\n"+app)
		got := loadOutput(t, dir, "prod")["client_apps"].([]any)[0].(map[string]any)
		if got["name"] != "mobile" || got["universal_link"] != "https://links.example.com/auth/handoff/callback" {
			t.Fatalf("app = %v", got)
		}
	})
	valid := "{name: mobile, platform: react-native, app_id: com.example.app}"
	signing := "{name: mobile, platform: react-native, sign_in: true, app_id: com.example.app}"
	for name, declaration := range map[string]string{
		"duplicate name":           "client_apps: [" + valid + ", " + valid + "]\n",
		"bad universal link":       "client_apps: [{name: mobile, platform: ios, app_id: com.a, universal_link: 'http://x.com/cb'}]\n",
		"query in link":            "client_apps: [{name: mobile, platform: ios, app_id: com.a, universal_link: 'https://x.com/cb?a=1'}]\n",
		"comma in redirect":        "client_apps: [{name: mobile, platform: ios, app_id: com.a, sign_in: true, redirect_path: '/cb,extra'}]\n",
		"comma in universal link":  "client_apps: [{name: mobile, platform: ios, app_id: com.a, sign_in: true, universal_link: 'https://x.com/cb,extra'}]\n",
		"relative path":            "client_apps: [{name: mobile, platform: ios, app_id: com.a, redirect_path: cb}]\n",
		"bad team id":              "client_apps: [{name: mobile, platform: ios, app_id: com.a, apple_team_id: team}]\n",
		"bad fingerprint":          "client_apps: [{name: mobile, platform: android, app_id: com.a, android_cert_fingerprints: [abc]}]\n",
		"undeclared frontend":      "client_apps: [{name: mobile, platform: react-native, app_id: com.a, frontend: nope}]\n",
		"shared rn app id":         "client_apps: [" + signing + ", {name: other, platform: react-native, sign_in: true, app_id: com.example.app}]\n",
		"redirect without sign_in": "client_apps: [{name: mobile, platform: react-native, app_id: com.a, redirect_path: /cb}]\n",
		"sign_in not a bool":       "client_apps: [{name: mobile, platform: react-native, app_id: com.a, sign_in: 'yes'}]\n",
		"disagrees":                "client_apps: [" + valid + "]\nobservability:\n  enabled: true\n  client_apps: [{name: mobile, platform: react-native, app_id: com.other.app}]\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeDoc(t, dir, "prod.yaml", noObservability+declaration)
			if _, _, err := Load(dir, "prod", Options{}); err == nil || !strings.Contains(err.Error(), "client_apps") {
				t.Fatalf("Load error = %v, want a client_apps refusal", err)
			}
		})
	}
}

// Telemetry-only apps never sign in, so two of them may share an app id (an
// iOS and an Android build, or two react-native builds), exactly as before
// sign_in existed.
func TestClientAppsSharingAnAppIDNeedNoUniqueness(t *testing.T) {
	dir := t.TempDir()
	writeDoc(t, dir, "prod.yaml", noObservability+"client_apps: [{name: one, platform: react-native, app_id: com.example.app}, {name: two, platform: react-native, app_id: com.example.app}]\n")
	if _, _, err := Load(dir, "prod", Options{}); err != nil {
		t.Fatalf("two telemetry-only react-native apps sharing an app_id were refused: %v", err)
	}
	dir = t.TempDir()
	writeDoc(t, dir, "prod.yaml", noObservability+"client_apps: [{name: one, platform: react-native, sign_in: true, app_id: com.example.app}, {name: two, platform: react-native, app_id: com.example.app}]\n")
	if _, _, err := Load(dir, "prod", Options{}); err != nil {
		t.Fatalf("a signing app and a telemetry-only app sharing an app_id were refused: %v", err)
	}
}
