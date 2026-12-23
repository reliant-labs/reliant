package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/exitcode"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

// withClientApps states the apps the env declares, or a declaration that
// cannot be read.
func withClientApps(t *testing.T, apps []obsbackend.ClientApp, err error) {
	t.Helper()
	prev := obsClientAppsLookup
	obsClientAppsLookup = func(context.Context, string) ([]obsbackend.ClientApp, error) { return apps, err }
	t.Cleanup(func() { obsClientAppsLookup = prev })
}

const appKeyReply = `{"key":{"id":"k-1","environmentId":"env-prod","frontend":"corewake-ios","key":"rbk_abcdefghijklmnopqrstuvwxyz",
	"endpoint":"https://ingest.example/k/rbk_abcdefghijklmnopqrstuvwxyz","app":{"platform":"ios","appId":"com.corewake.app"}},"created":true}`

var corewakeIOS = obsbackend.ClientApp{Name: "corewake-ios", Platform: "ios", AppID: "com.corewake.app"}

// A declared app's key is ensured with its platform and app id, and the
// endpoint and per-signal URLs are printed.
func TestObsClientKeyEnsuresTheDeclaredAppsKey(t *testing.T) {
	withClientApps(t, []obsbackend.ClientApp{corewakeIOS}, nil)
	c := covAEnvCaller(map[string]string{procEnsureBrowserIngestKey: appKeyReply})
	out, _, err := covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios", "--json")
	if err != nil {
		t.Fatalf("client-key: %v\n%s", err, out)
	}
	var req map[string]any
	if err := json.Unmarshal([]byte(covACall(t, c, procEnsureBrowserIngestKey).body), &req); err != nil {
		t.Fatal(err)
	}
	app, _ := req["app"].(map[string]any)
	if req["environmentId"] != "env-prod" || req["frontend"] != "corewake-ios" || req["orgId"] != "org-1" ||
		app["platform"] != "ios" || app["appId"] != "com.corewake.app" || req["origins"] != nil {
		t.Errorf("EnsureKey request = %v", req)
	}
	var doc obsClientKeyDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if doc.Schema != obsClientKeySchema || !doc.OK || !doc.Created || doc.App != corewakeIOS ||
		doc.Endpoint != "https://ingest.example/k/rbk_abcdefghijklmnopqrstuvwxyz" ||
		doc.Signals["logs"] != doc.Endpoint+"/v1/logs" || doc.Signals["traces"] != doc.Endpoint+"/v1/traces" || doc.Signals["metrics"] != doc.Endpoint+"/v1/metrics" {
		t.Errorf("doc = %+v", doc)
	}
}

// With no declaration to read (a monitoring-only env), the flags name the
// app; the human answer names the endpoint, service.name and the skill.
func TestObsClientKeyFromFlags(t *testing.T) {
	withClientApps(t, nil, errors.New("no KCL"))
	c := covAEnvCaller(map[string]string{procEnsureBrowserIngestKey: appKeyReply})
	out, _, err := covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios", "--platform", "ios", "--app-id", "com.corewake.app")
	if err != nil {
		t.Fatalf("client-key: %v\n%s", err, out)
	}
	for _, want := range []string{"key minted", "https://ingest.example/k/rbk_abcdefghijklmnopqrstuvwxyz/v1/traces", "service.name = corewake-ios", "observability/instrument/swift"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// What the request gets wrong is exit 1, before the control plane is asked.
func TestObsClientKeyRefusesWrongRequests(t *testing.T) {
	for name, tc := range map[string]struct {
		apps []obsbackend.ClientApp
		args []string
		want string
	}{
		"declared bad platform":   {[]obsbackend.ClientApp{{Name: corewakeIOS.Name, Platform: "flutter", AppID: corewakeIOS.AppID}}, nil, "must be one of"},
		"declared missing app id": {[]obsbackend.ClientApp{{Name: corewakeIOS.Name, Platform: "ios"}}, nil, "bundle identifier"},
		"declared duplicate":      {[]obsbackend.ClientApp{corewakeIOS, corewakeIOS}, nil, "twice"},
		"undeclared, no flags":    {nil, nil, "declares no client app"},
		"only a platform":         {nil, []string{"--platform", "ios"}, "pass --platform and --app-id"},
		"bad platform":            {nil, []string{"--platform", "flutter", "--app-id", "com.x"}, "must be one of ios, android, react-native"},
		"bad app id":              {nil, []string{"--platform", "ios", "--app-id", "com x"}, "bundle identifier"},
		"flag disagrees (plat)":   {[]obsbackend.ClientApp{corewakeIOS}, []string{"--platform", "android"}, "disagrees with env prod's declaration"},
		"flag disagrees (appid)":  {[]obsbackend.ClientApp{corewakeIOS}, []string{"--app-id", "com.other"}, "disagrees with env prod's declaration"},
	} {
		t.Run(name, func(t *testing.T) {
			withClientApps(t, tc.apps, nil)
			c := covAEnvCaller(nil)
			_, _, err := covARunObsAdmin(t, c, nil, append([]string{"client-key", "prod", "corewake-ios"}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.want) || exitcode.Of(err) != 1 {
				t.Fatalf("err = %v (exit %d), want exit 1 containing %q", err, exitcode.Of(err), tc.want)
			}
			for _, call := range c.calls {
				if call.procedure == procEnsureBrowserIngestKey {
					t.Errorf("a wrong request reached EnsureKey")
				}
			}
		})
	}
}

// A control plane that predates app keys either refuses the request as a
// browser key with no origins, or answers with a key that is not an app's:
// neither is printed as the app's key.
func TestObsClientKeyOnAControlPlaneWithoutAppKeys(t *testing.T) {
	withClientApps(t, []obsbackend.ClientApp{corewakeIOS}, nil)
	for name, c := range map[string]*fakeCloudCaller{
		"origins required": func() *fakeCloudCaller {
			c := covAEnvCaller(nil)
			c.errs = map[string]error{procEnsureBrowserIngestKey: &cloud.Error{Code: cloud.CodeInvalidArgument, Message: "validation error: origins: value must contain at least 1 item(s)"}}
			return c
		}(),
		"browser key answer": covAEnvCaller(map[string]string{procEnsureBrowserIngestKey: `{"key":{"id":"k","key":"rbk_x","endpoint":"https://ingest.example/k/rbk_x"},"created":true}`}),
		"no service": func() *fakeCloudCaller {
			c := covAEnvCaller(nil)
			c.errs = map[string]error{procEnsureBrowserIngestKey: &cloud.Error{Code: cloud.CodeUnimplemented}}
			return c
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			out, _, err := covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios")
			if err == nil || exitcode.Of(err) != 2 || !strings.Contains(err.Error(), "newer control plane") || strings.Contains(out, "rbk_") {
				t.Fatalf("err = %v (exit %d), out:\n%s", err, exitcode.Of(err), out)
			}
		})
	}
}

// A name that already holds a browser key is the person's to resolve.
func TestObsClientKeyNameTakenByABrowserKey(t *testing.T) {
	withClientApps(t, []obsbackend.ClientApp{corewakeIOS}, nil)
	c := covAEnvCaller(nil)
	c.errs = map[string]error{procEnsureBrowserIngestKey: &cloud.Error{Code: cloud.CodeFailedPrecondition, Message: "corewake-ios already has a browser key in this environment"}}
	_, _, err := covARunObsAdmin(t, c, nil, "client-key", "prod", "corewake-ios")
	if err == nil || exitcode.Of(err) != 1 || !strings.Contains(err.Error(), "already has a browser key") {
		t.Fatalf("err = %v (exit %d)", err, exitcode.Of(err))
	}
}
