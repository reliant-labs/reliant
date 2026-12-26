package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const appLinkTestLink = "https://links.acme.example/auth/handoff/callback"

func appLinkEnv(lifecycle, link string) (*KCLEntities, FrontendEntity) {
	return appLinkEnvSigningIn(lifecycle, link, true)
}

func appLinkEnvSigningIn(lifecycle, link string, signIn bool) (*KCLEntities, FrontendEntity) {
	fe := FrontendEntity{Name: "mobile", Type: "rn", Path: "frontends/mobile"}
	return &KCLEntities{
		Lifecycle: lifecycle,
		ClientApps: []ClientAppEntity{
			{Name: "acme-mobile", Platform: "react-native", AppID: "com.acme.mobile", Frontend: "mobile", UniversalLink: link, SignIn: signIn},
		},
		Frontends: []FrontendEntity{fe},
	}, fe
}

func TestNativeAppLinkConfig(t *testing.T) {
	e, fe := appLinkEnv("local", appLinkTestLink)
	got := nativeAppLinkConfig(e, fe)
	if got.Link != appLinkTestLink || !got.Developer {
		t.Fatalf("local = %+v", got)
	}
	if want := [][2]string{{"EXPO_PUBLIC_FORGE_UNIVERSAL_LINK", appLinkTestLink}}; !slices.Equal(got.appVars(), want) {
		t.Errorf("app vars = %v", got.appVars())
	}
	if want := [][2]string{{"FORGE_UNIVERSAL_LINK", appLinkTestLink}, {"FORGE_APP_LINK_MODE", "developer"}}; !slices.Equal(got.pluginVars(), want) {
		t.Errorf("plugin vars = %v", got.pluginVars())
	}

	// Developer mode is for a local env only: forge never emits it for a
	// deployed env, whose build must read the association from Apple's CDN.
	for _, lifecycle := range []string{"", "ephemeral", "persistent"} {
		e, fe := appLinkEnv(lifecycle, appLinkTestLink)
		c := nativeAppLinkConfig(e, fe)
		if c.Developer {
			t.Errorf("lifecycle %q got developer mode", lifecycle)
		}
		for _, kv := range c.pluginVars() {
			if kv[0] == "FORGE_APP_LINK_MODE" {
				t.Errorf("lifecycle %q emitted %v", lifecycle, kv)
			}
		}
	}

	// No link, a web frontend, another app's frontend, nil entities: nothing,
	// so the launch env is byte-identical to before.
	e, fe = appLinkEnv("local", "")
	if c := nativeAppLinkConfig(e, fe); len(c.appVars())+len(c.pluginVars()) != 0 {
		t.Errorf("no link: %+v", c)
	}
	e, _ = appLinkEnv("local", appLinkTestLink)
	if c := nativeAppLinkConfig(e, FrontendEntity{Name: "web", Type: "vite-spa"}); c.Link != "" {
		t.Errorf("a web frontend got a link: %+v", c)
	}
	if c := nativeAppLinkConfig(e, FrontendEntity{Name: "other", Type: "rn"}); c.Link != "" {
		t.Errorf("a frontend no app names got a link: %+v", c)
	}
	if c := nativeAppLinkConfig(nil, fe); c.Link != "" {
		t.Errorf("nil entities: %+v", c)
	}
	// An app declared only on the deprecated Observability.client_apps is read too.
	e, fe = appLinkEnv("local", "")
	e.Observability = &ObservabilityEntity{ClientApps: []ClientAppEntity{{Name: "legacy", Platform: "react-native", AppID: "com.acme.legacy", Frontend: "mobile", UniversalLink: appLinkTestLink}}}
	if c := nativeAppLinkConfig(e, fe); c.Link != appLinkTestLink {
		t.Errorf("the deprecated placement was not read: %+v", c)
	}
}

// The link and sign-in are independent: an app that does not sign in still
// claims its link (the association files, plain deep links), but is not
// allowlisted to return a sign-in through it, so the running app is not told to
// choose it.
func TestNativeAppLinkConfig_LinkWithoutSignIn(t *testing.T) {
	e, fe := appLinkEnvSigningIn("local", appLinkTestLink, false)
	got := nativeAppLinkConfig(e, fe)
	if got.Link != appLinkTestLink || got.SignIn {
		t.Fatalf("config = %+v", got)
	}
	if len(got.appVars()) != 0 {
		t.Errorf("an app that does not sign in was told to sign in through its link: %v", got.appVars())
	}
	if want := [][2]string{{"FORGE_UNIVERSAL_LINK", appLinkTestLink}, {"FORGE_APP_LINK_MODE", "developer"}}; !slices.Equal(got.pluginVars(), want) {
		t.Errorf("the association must not depend on sign_in; plugin vars = %v", got.pluginVars())
	}
}

func TestWithAppLinkEnv_NeverReplacesADeveloperValue(t *testing.T) {
	c := appLinkConfig{Link: appLinkTestLink, SignIn: true, Developer: true}
	env := nativeOriginEnvMap(withAppLinkEnv([]string{"FORGE_UNIVERSAL_LINK=https://mine.example/cb"}, c))
	if env["FORGE_UNIVERSAL_LINK"] != "https://mine.example/cb" || env["FORGE_APP_LINK_MODE"] != "developer" || env["EXPO_PUBLIC_FORGE_UNIVERSAL_LINK"] != appLinkTestLink {
		t.Errorf("env = %v", env)
	}
	if got := withAppLinkEnv([]string{"A=1"}, appLinkConfig{}); !slices.Equal(got, []string{"A=1"}) {
		t.Errorf("no link changed the env: %v", got)
	}
}

func TestWriteAppLinkConfig(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "mobile")
	path := filepath.Join(dir, ".forge-app-links.json")

	// No link and no file: nothing is created, not even the directory.
	if err := writeAppLinkConfig(dir, appLinkConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("a frontend with no link grew a directory")
	}

	c := appLinkConfig{Link: appLinkTestLink, Developer: true}
	if err := writeAppLinkConfig(dir, c); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"FORGE_UNIVERSAL_LINK": "` + appLinkTestLink + `"`, `"FORGE_APP_LINK_MODE": "developer"`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("config = %s, missing %s", body, want)
		}
	}
	info, _ := os.Stat(path)
	if err := writeAppLinkConfig(dir, c); err != nil {
		t.Fatal(err)
	}
	if again, _ := os.Stat(path); !again.ModTime().Equal(info.ModTime()) {
		t.Error("an unchanged config was rewritten")
	}

	// Declaring no link any more removes the stale file.
	if err := writeAppLinkConfig(dir, appLinkConfig{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Error("a stale association config survived")
	}
}
