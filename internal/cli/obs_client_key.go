package cli

// `forge obs client-key <env> <app>` — the publishable ingest key of a mobile
// app (forge.ClientApp).
//
// An app forge does not ship (an iOS, Android or React Native build) cannot
// carry the env's ingest token: anything in a binary is public. The control
// plane's BrowserIngestService mints it a PUBLISHABLE key instead, like a
// Sentry DSN: POST <endpoint>/v1/{traces,logs,metrics}, no authorization
// header, the key in the path says which org and environment the telemetry
// belongs to. An app key is bound to the app: the platform stamps every record
// it carries with service.name = the app's name and forge.client_app,
// forge.client_app.platform and forge.client_app.id, whatever the app sent, so
// a key lifted from the binary can write only that app's telemetry into that
// one env, and never reads anything.
//
// EnsureKey is idempotent: the same app gets the same key on every run, so the
// verb is safe in CI. A key is revoked in the console; the next run then mints
// a replacement, which ships with the next build.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/reliant-labs/forge/internal/cloud"
	"github.com/reliant-labs/forge/internal/obsbackend"
)

const (
	obsClientKeySchema = "forge.obs.client_key/v1"
	// procEnsureBrowserIngestKey mints (or returns) an env's publishable key.
	procEnsureBrowserIngestKey = "controlplane.v1.BrowserIngestService/EnsureKey"
)

// clientAppPlatforms are forge.ClientApp.platform's values (kcl/schema.k).
var clientAppPlatforms = []string{"ios", "android", "react-native"}

// clientAppIDRE is forge.ClientApp.app_id's pattern (kcl/schema.k).
var clientAppIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,254}$`)

// obsClientAppsLookup reads the apps env declares (Observability.client_apps)
// from its stamped target, so an unchanged declaration is not rendered again.
// A seam: tests state them.
var obsClientAppsLookup = func(ctx context.Context, env string) ([]obsbackend.ClientApp, error) {
	t, err := resolveObsTarget(ctx, env)
	if err != nil {
		return nil, err
	}
	return t.Facts.ClientApps, nil
}

type obsClientKeyOpts struct {
	platform string
	appID    string
	jsonOut  bool
}

func newObsClientKeyCmd() *cobra.Command {
	var o obsClientKeyOpts
	cmd := &cobra.Command{
		Use:   "client-key <env> <app>",
		Short: "Mint (or show) a mobile app's publishable ingest key and the OTLP endpoint to build into it",
		Long: `Print the publishable ingest key of a mobile app (forge.ClientApp) on <env>,
minting it on first use, and the OTLP endpoint the app exports to:

  <endpoint>/v1/traces   <endpoint>/v1/logs   <endpoint>/v1/metrics

The key goes in the app, like a Sentry DSN: it is in the endpoint's path, and
the app sends no authorization header. It can only write telemetry into <env>,
and the platform stamps every record it carries with service.name = <app> and
forge.client_app = <app> (with .platform and .id), whatever the app sent. It
never reads anything. The same app gets the same key on every run, so CI can
run this before each build. Revoke a leaked key in the console; the next run
mints its replacement, which ships with the next build.

The app's platform and app id come from the env's declaration:

  observability = forge.Observability {
      client_apps = [forge.ClientApp {name = "corewake-ios", platform = "ios", app_id = "com.corewake.app"}]
  }

or, for an env with no declaration to read (a monitoring-only env), from
--platform and --app-id. Minting needs an admin of the organization (or a
machine credential with deploy:write).

  ` + Name() + ` obs client-key prod corewake-ios
  ` + Name() + ` obs client-key prod corewake-android --platform android --app-id com.corewake.app --json

Exit status: 0 printed; 1 a wrong request (an undeclared app, a bad flag, a
name that already holds a browser key); 2 could not mint (no sign-in, a control
plane that does not mint app keys yet).`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			d := defaultObsAdminDeps(cmd)
			return runObsClientKey(cmd.Context(), d, args[0], args[1], o)
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.platform, "platform", "", "ios | android | react-native (default: the env's forge.ClientApp declaration)")
	f.StringVar(&o.appID, "app-id", "", "the bundle identifier or package name (default: the env's forge.ClientApp declaration)")
	f.BoolVar(&o.jsonOut, "json", false, "print a "+obsClientKeySchema+" document")
	return cmd
}

// resolveClientApp resolves the app from the env's declaration and the flags. A flag
// that disagrees with the declaration is a mistake, not an override: the
// declaration is what the platform stamps the telemetry with.
func resolveClientApp(ctx context.Context, env, name string, o obsClientKeyOpts) (obsbackend.ClientApp, error) {
	if !checkinNameRE.MatchString(name) {
		return obsbackend.ClientApp{}, obsbackend.Wrong("app name %q must be lowercase letters, digits, '_', '.' and '-' (as forge.ClientApp.name)", name)
	}
	apps, lookupErr := obsClientAppsLookup(ctx, env)
	var declared *obsbackend.ClientApp
	for i := range apps {
		if apps[i].Name == name {
			if declared != nil {
				return obsbackend.ClientApp{}, obsbackend.Wrong("env %s declares client app %q twice", env, name)
			}
			declared = &apps[i]
		}
	}
	app := obsbackend.ClientApp{Name: name, Platform: strings.TrimSpace(o.platform), AppID: strings.TrimSpace(o.appID)}
	if declared != nil {
		if app.Platform != "" && app.Platform != declared.Platform {
			return obsbackend.ClientApp{}, obsbackend.Wrong("--platform %s disagrees with env %s's declaration of %s (platform %s): drop the flag, or change the declaration", app.Platform, env, name, declared.Platform)
		}
		if app.AppID != "" && app.AppID != declared.AppID {
			return obsbackend.ClientApp{}, obsbackend.Wrong("--app-id %s disagrees with env %s's declaration of %s (app_id %s): drop the flag, or change the declaration", app.AppID, env, name, declared.AppID)
		}
		app = *declared
	}
	if declared == nil && (app.Platform == "" || app.AppID == "") {
		msg := fmt.Sprintf("env %s declares no client app %q: declare it on Observability.client_apps (forge.ClientApp {name, platform, app_id}), or pass --platform and --app-id", env, name)
		if lookupErr != nil {
			msg += fmt.Sprintf(" (the declaration could not be read: %v)", lookupErr)
		}
		return obsbackend.ClientApp{}, obsbackend.Wrong("%s", msg)
	}
	if !clientAppPlatform(app.Platform) {
		return obsbackend.ClientApp{}, obsbackend.Wrong("--platform %q must be one of %s", app.Platform, strings.Join(clientAppPlatforms, ", "))
	}
	if !clientAppIDRE.MatchString(app.AppID) {
		return obsbackend.ClientApp{}, obsbackend.Wrong("--app-id %q must be a bundle identifier or package name (letters, digits, '.', '_' and '-', starting with a letter or digit)", app.AppID)
	}
	return app, nil
}

func clientAppPlatform(p string) bool { return slices.Contains(clientAppPlatforms, p) }

// wireClientApp is BrowserIngestService's ClientApp.
type wireClientApp struct {
	Platform string `json:"platform"`
	AppID    string `json:"appId"`
}

// wireBrowserIngestKey is BrowserIngestService's BrowserIngestKey.
type wireBrowserIngestKey struct {
	ID            string         `json:"id"`
	EnvironmentID string         `json:"environmentId"`
	Frontend      string         `json:"frontend"`
	Key           string         `json:"key"`
	Endpoint      string         `json:"endpoint"`
	App           *wireClientApp `json:"app,omitempty"`
}

// obsClientKeyDoc is the forge.obs.client_key/v1 document.
type obsClientKeyDoc struct {
	Schema   string               `json:"schema"`
	OK       bool                 `json:"ok"`
	ExitCode int                  `json:"exit_code"`
	Env      string               `json:"env"`
	App      obsbackend.ClientApp `json:"app"`
	KeyID    string               `json:"key_id"`
	Key      string               `json:"key"`
	Endpoint string               `json:"endpoint"`
	Signals  map[string]string    `json:"signals"`
	Created  bool                 `json:"created"`
}

func runObsClientKey(ctx context.Context, d obsAdminDeps, env, name string, o obsClientKeyOpts) error {
	if ctx == nil {
		ctx = context.Background()
	}
	app, err := resolveClientApp(ctx, env, name, o)
	if err != nil {
		return err
	}
	s, project, err := obsAdminSession(ctx, d)
	if err != nil {
		return err
	}
	envID, err := s.envID(ctx, project, env)
	if err != nil {
		return err
	}
	req := map[string]any{
		"orgId": s.OrgID, "environmentId": envID, "frontend": app.Name,
		"app": map[string]any{"platform": app.Platform, "appId": app.AppID},
	}
	var out struct {
		Key     wireBrowserIngestKey `json:"key"`
		Created bool                 `json:"created"`
	}
	if err := s.Caller.Call(ctx, procEnsureBrowserIngestKey, req, &out); err != nil {
		return clientKeyErr(err, env, app.Name)
	}
	// A control plane that predates app keys drops the unknown field and
	// would answer with a browser key, which the app cannot use: never print
	// one as if it were the app's.
	if out.Key.App == nil || out.Key.Endpoint == "" {
		return obsbackend.Undetermined("the control plane answered without an app key (it predates mobile app keys, forge.ClientApp): it needs a newer control plane")
	}
	doc := obsClientKeyDoc{
		Schema: obsClientKeySchema, OK: true, Env: env, App: app,
		KeyID: out.Key.ID, Key: out.Key.Key, Endpoint: out.Key.Endpoint, Created: out.Created,
		Signals: map[string]string{
			"traces":  out.Key.Endpoint + "/v1/traces",
			"logs":    out.Key.Endpoint + "/v1/logs",
			"metrics": out.Key.Endpoint + "/v1/metrics",
		},
	}
	if o.jsonOut {
		return writeJSON(d.Stdout, doc)
	}
	writeObsClientKey(d.Stdout, doc)
	return nil
}

func writeObsClientKey(w io.Writer, doc obsClientKeyDoc) {
	state := "existing key"
	if doc.Created {
		state = "key minted"
	}
	fmt.Fprintf(w, "%s (%s, %s) on %s: %s\n\n", doc.App.Name, doc.App.Platform, doc.App.AppID, doc.Env, state)
	fmt.Fprintf(w, "  endpoint  %s\n", doc.Endpoint)
	for _, s := range []string{"traces", "logs", "metrics"} {
		fmt.Fprintf(w, "  %-8s  %s\n", s, doc.Signals[s])
	}
	fmt.Fprintf(w, "\nBuild the endpoint into the app: it is publishable, and the key in its path is the\n"+
		"credential (send no authorization header). Set service.name = %s.\n", doc.App.Name)
	fmt.Fprintf(w, "Instrumenting the app: %s skill load %s\n", Name(), clientAppSkill(doc.App.Platform))
}

// clientAppSkill is the instrumentation skill of a platform.
func clientAppSkill(platform string) string {
	if platform == "ios" {
		return "observability/instrument/swift"
	}
	return "observability/instrument/" + platform
}

// clientKeyErr explains the refusals a person can act on.
func clientKeyErr(err error, env, name string) error {
	var ce *cloud.Error
	if errors.As(err, &ce) {
		switch {
		case ce.Code == cloud.CodeUnimplemented || ce.HTTPStatus == 404:
			return obsbackend.Undetermined("this control plane has no publishable ingest keys (BrowserIngestService): it needs a newer control plane").Cause(err)
		case ce.Code == cloud.CodeInvalidArgument && strings.Contains(strings.ToLower(ce.Message), "origin"):
			// The field is unknown to it, so it read the request as a browser
			// key's with no origins.
			return obsbackend.Undetermined("this control plane does not mint mobile app keys yet (forge.ClientApp): it needs a newer control plane").Cause(err)
		case ce.Code == cloud.CodeFailedPrecondition:
			return obsbackend.Wrong("env %s: %s", env, ce.Message).Cause(err)
		case ce.Code == cloud.CodePermissionDenied:
			return obsbackend.Wrong("minting app %s's ingest key needs an admin of the organization, or a machine credential with deploy:write: %v", name, err)
		}
	}
	return obsbackend.MapCloudError(err)
}
