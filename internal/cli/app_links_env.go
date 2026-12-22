package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// What a native frontend needs to know about its https universal link, and how
// forge tells it. The link is the forge.ClientApp's universal_link; the app is
// the one whose frontend this is.
//
// Two consumers, two channels:
//
//   - The APP (runtime) reads EXPO_PUBLIC_FORGE_UNIVERSAL_LINK and chooses per
//     attempt between the link and its private-use scheme (src/lib/auth/redirect.ts:
//     the link on Android and iOS 17.4+, the scheme otherwise).
//   - The Expo config plugin (plugins/with-forge-links.js, prebuild time) reads
//     FORGE_UNIVERSAL_LINK and FORGE_APP_LINK_MODE. Prebuild is a command the
//     developer runs, not a child of `forge env up`, so the same two values are
//     also written to the frontend's .forge-app-links.json, which the plugin
//     falls back to. Environment variables win.
const (
	universalLinkAppEnv = "EXPO_PUBLIC_FORGE_UNIVERSAL_LINK"
	universalLinkEnv    = "FORGE_UNIVERSAL_LINK"
	appLinkModeEnv      = "FORGE_APP_LINK_MODE"
	// appLinkModeDeveloper makes the iOS entitlements `?mode=developer`, which
	// fetches the association file directly from the host instead of Apple's
	// CDN. forge sets it only for a local env; a release build ignores it, and
	// forge must never emit it for one.
	appLinkModeDeveloper = "developer"

	appLinkConfigFile = ".forge-app-links.json"
)

// appLinkConfig is what the app and the Expo config plugin are told.
type appLinkConfig struct {
	// Link is the ClientApp's universal link, "" when it declares none.
	Link string
	// SignIn is the ClientApp's sign_in. Only an app that signs in is
	// allowlisted to return sign-in through the link, so only it is told to
	// choose the link; the association (the plugin's variables) is
	// independent of it, because a link also serves plain deep links.
	SignIn bool
	// Developer is set for a local env only.
	Developer bool
}

// nativeAppLinkConfig is the link configuration of a native frontend: the
// universal_link of the ClientApp that names it. Empty for a frontend with no
// such app, which is every project today.
func nativeAppLinkConfig(e *KCLEntities, fe FrontendEntity) appLinkConfig {
	if e == nil || !isNativeFrontend(fe.Type) {
		return appLinkConfig{}
	}
	for _, a := range e.AllClientApps() {
		if a.Frontend == fe.Name && a.UniversalLink != "" {
			return appLinkConfig{Link: a.UniversalLink, SignIn: a.SignIn, Developer: e.Lifecycle == "local"}
		}
	}
	return appLinkConfig{}
}

// appVars are the variables the running app reads.
func (c appLinkConfig) appVars() [][2]string {
	if c.Link == "" || !c.SignIn {
		return nil
	}
	return [][2]string{{universalLinkAppEnv, c.Link}}
}

// pluginVars are the variables the Expo config plugin reads at prebuild.
func (c appLinkConfig) pluginVars() [][2]string {
	if c.Link == "" {
		return nil
	}
	out := [][2]string{{universalLinkEnv, c.Link}}
	if c.Developer {
		out = append(out, [2]string{appLinkModeEnv, appLinkModeDeveloper})
	}
	return out
}

// withAppLinkEnv adds the app's and the plugin's variables to a frontend launch
// env, never replacing one the developer already set.
func withAppLinkEnv(env []string, c appLinkConfig) []string {
	for _, kv := range append(c.appVars(), c.pluginVars()...) {
		if envLookupLastOr(env, kv[0]) == "" {
			env = withForcedEnv(env, kv[0], kv[1])
		}
	}
	return env
}

// writeAppLinkConfig writes (or removes) <frontend>/.forge-app-links.json, the
// file the config plugin falls back to when prebuild runs outside forge. With
// no link it REMOVES a stale file: an association nobody declares any more
// must not survive into the next prebuild. It touches the disk only when the
// bytes change, and never a frontend that has no link and no file.
func writeAppLinkConfig(frontendDir string, c appLinkConfig) error {
	path := filepath.Join(frontendDir, appLinkConfigFile)
	if c.Link == "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", path, err)
		}
		return nil
	}
	doc := map[string]string{}
	for _, kv := range c.pluginVars() {
		doc[kv[0]] = kv[1]
	}
	body, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	body = append(body, '\n')
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, body) {
		return nil
	}
	if err := os.MkdirAll(frontendDir, 0o755); err != nil {
		return err
	}
	return atomicfile.WriteFile(path, body, 0o644)
}

// frontendDirOf is a native frontend's directory on disk.
func frontendDirOf(projectDir string, fe FrontendEntity) string {
	if filepath.IsAbs(fe.Path) {
		return fe.Path
	}
	return filepath.Join(projectDir, fe.Path)
}
