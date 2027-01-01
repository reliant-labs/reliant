package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/applinks"
	"github.com/reliant-labs/forge/pkg/release"
)

// https universal links / App Links for a mobile app (forge.ClientApp).
//
// A ClientApp that explicitly sets associated_site opts into forge-managed
// publication: its universal_link and signing identities (apple_team_id and/or
// android_cert_fingerprints) bind it to the link's host by association files. Their CONTENT is facts about
// the binary (bundle id, package, signing team and certificates), so they are
// per env, rendered at deploy and served from the project's static site on that
// host as a /.well-known/ overlay: a promoted site release stays
// byte-identical, and each env serves its own fingerprints. ClientApp is the
// ONE declaration: the app id is the bundle identifier and the package, the
// link names the host and the one callback path claimed, and nothing is read
// from app.json.
//
// Without associated_site, universal_link keeps its existing broker allowlisting
// (kcl/render.k) and native callback behavior; association files are yours to
// serve, regardless of signing metadata.

const applinksWellKnownPrefix = ".well-known/"

// appLinkSource is everything the association files of one env are rendered
// from, with the machine-dependent part (the debug keystore) injected so the
// rest is pure.
type appLinkSource struct {
	Env        string
	ProjectDir string
	Entities   *KCLEntities
	// DebugPrint is the SHA-256 fingerprint of the debug keystore a prebuild
	// of the frontend in frontendDir signs with.
	DebugPrint  func(frontendDir string) (string, error)
	Diagnostics io.Writer
}

// associatedApp is a ClientApp whose association files forge renders.
type associatedApp struct {
	App  ClientAppEntity
	Host string
	Path string
}

// associatedApps are the env's apps that explicitly opt into managed publication
// with associated_site, with the host and path of their link. Legacy link and
// signing declarations are skipped before association-specific parsing.
// associated_site with no link is refused by KCL and again here.
func (s appLinkSource) associatedApps() ([]associatedApp, error) {
	if s.Entities == nil {
		return nil, nil
	}
	var out []associatedApp
	for _, a := range s.Entities.AllClientApps() {
		if a.AssociatedSite == "" {
			continue
		}
		if a.UniversalLink == "" {
			return nil, fmt.Errorf("client app %s: associated_site serves the association files of the app's universal_link, so set universal_link", a.Name)
		}
		host, path, err := release.ParseUniversalLink(a.UniversalLink)
		if err != nil {
			return nil, fmt.Errorf("client app %s: %w", a.Name, err)
		}
		out = append(out, associatedApp{App: a, Host: host, Path: path})
	}
	return out, nil
}

// appLinkFiles renders the env's association files, grouped by the host they
// are served from (one site per host). It returns an error for a declaration
// that cannot produce a valid file, never a half-empty one:
//
//   - an iOS app needs apple_team_id, an Android app needs a fingerprint for
//     this env; an app with NEITHER is refused (the host would claim an
//     association nothing binds);
//   - the "debug" fingerprint is resolved from the keystore the build uses.
func (s appLinkSource) appLinkFiles(ctx context.Context) (map[string]applinks.Files, error) {
	apps, err := s.associatedApps()
	if err != nil {
		return nil, err
	}
	byHost := map[string][]applinks.App{}
	for _, aa := range apps {
		a := aa.App
		app := applinks.App{Name: a.Name, Path: aa.Path}
		if a.AppleTeamID != "" && a.Platform != "android" {
			app.TeamID, app.BundleID = a.AppleTeamID, a.AppID
		}
		if len(a.AndroidCertFingerprints) > 0 && a.Platform != "ios" {
			app.Package = a.AppID
			for _, fp := range a.AndroidCertFingerprints {
				if applinks.IsDebugFingerprint(fp) {
					got, err := s.debugFingerprint(a)
					if err != nil {
						return nil, err
					}
					fp = got
				}
				app.Fingerprints = append(app.Fingerprints, fp)
			}
		}
		if !app.IOS() && !app.Android() {
			return nil, fmt.Errorf("client app %s declares universal_link %s, but nothing binds the app to it in env %q. "+
				"Set apple_team_id (iOS) and/or android_cert_fingerprints (Android) on the ClientApp: the bundle identifier and package are its app_id %q",
				a.Name, a.UniversalLink, s.Env, a.AppID)
		}
		byHost[aa.Host] = append(byHost[aa.Host], app)
	}
	out := map[string]applinks.Files{}
	for host, apps := range byHost {
		applinks.SortApps(apps)
		files, err := applinks.Render(apps)
		if err != nil {
			return nil, fmt.Errorf("host %s: %w", host, err)
		}
		out[host] = files
	}
	return out, nil
}

// debugFingerprint resolves the "debug" fingerprint of a: this machine's
// debug keystore in the app's frontend, which is why the app must name it.
func (s appLinkSource) debugFingerprint(a ClientAppEntity) (string, error) {
	if a.Frontend == "" {
		return "", fmt.Errorf("client app %s: android_cert_fingerprints lists \"debug\", which is the debug keystore of the app's frontend, but the app names no frontend. "+
			"Set frontend on the ClientApp, or list the SHA-256 fingerprint yourself", a.Name)
	}
	var fe *FrontendEntity
	for i := range s.Entities.Frontends {
		if s.Entities.Frontends[i].Name == a.Frontend {
			fe = &s.Entities.Frontends[i]
		}
	}
	if fe == nil {
		return "", fmt.Errorf("client app %s: frontend %q is not a frontend of this env", a.Name, a.Frontend)
	}
	dir := fe.Path
	if dir != "" && !filepath.IsAbs(dir) {
		dir = filepath.Join(s.ProjectDir, dir)
	}
	got, err := s.DebugPrint(dir)
	if err != nil {
		return "", fmt.Errorf("client app %s: android_cert_fingerprints[%q] lists \"debug\": %w. "+
			"Run `expo prebuild` once so android/app/debug.keystore exists, or list the SHA-256 fingerprint yourself", a.Name, s.Env, err)
	}
	return got, nil
}

// associatedSiteFor picks the static-site frontend that serves the app's
// host's /.well-known/: the app's declared associated_site, else the env's
// only static site. An ambiguous or absent site is an error naming the fix,
// because a guess would publish another app's host a file it never asked for.
func associatedSiteFor(e *KCLEntities, app ClientAppEntity) (FrontendEntity, error) {
	if app.AssociatedSite != "" {
		for _, f := range e.Frontends {
			if f.Name != app.AssociatedSite {
				continue
			}
			if isNativeFrontend(f.Type) {
				return FrontendEntity{}, fmt.Errorf("client app %s: associated_site %q is a native frontend; name the static site that serves the link's host", app.Name, f.Name)
			}
			if !isAssociatedSiteRuntime(f) {
				return FrontendEntity{}, fmt.Errorf("client app %s: associated_site %q is not bound to a runtime that serves a site (forge.OnHosted, OnBucket or OnFirebase)", app.Name, f.Name)
			}
			return f, nil
		}
		return FrontendEntity{}, fmt.Errorf("client app %s: associated_site %q is not a frontend of this env", app.Name, app.AssociatedSite)
	}
	var sites []FrontendEntity
	for _, f := range e.Frontends {
		if !isNativeFrontend(f.Type) && isAssociatedSiteRuntime(f) {
			sites = append(sites, f)
		}
	}
	switch len(sites) {
	case 1:
		return sites[0], nil
	case 0:
		return FrontendEntity{}, fmt.Errorf("client app %s: no static site in this env serves its link's host. "+
			"Add a site on that host (forge.OnHosted / OnBucket / OnFirebase), or serve the files yourself", app.Name)
	default:
		names := make([]string, len(sites))
		for i, f := range sites {
			names[i] = f.Name
		}
		sort.Strings(names)
		return FrontendEntity{}, fmt.Errorf("client app %s: %d static sites could serve its link's host (%s); set associated_site on the ClientApp", app.Name, len(sites), strings.Join(names, ", "))
	}
}

func isAssociatedSiteRuntime(f FrontendEntity) bool {
	switch f.Runtime.Type {
	case FrontendRuntimeHosted, FrontendRuntimeBucket, FrontendRuntimeFirebase:
		return true
	}
	return false
}

// attachAppLinkFiles renders the env's association files and attaches them to
// the static-site frontend that serves their host, as that frontend's
// WellKnown overlay. It is a no-op for an env with no association inputs, so
// every other deploy is byte-identical, and idempotent.
//
// A site serves ONE overlay on every hostname bound to it, so two apps share a
// site only on the SAME host: apps on different hosts would each be associated
// with a host they never declared. Two sites cannot serve one host either.
func attachAppLinkFiles(ctx context.Context, s appLinkSource) error {
	apps, err := s.associatedApps()
	if err != nil || len(apps) == 0 {
		return err
	}
	files, err := s.appLinkFiles(ctx)
	if err != nil {
		return err
	}
	hostOfSite := map[string]string{}
	siteOfHost := map[string]string{}
	for _, aa := range apps {
		site, err := associatedSiteFor(s.Entities, aa.App)
		if err != nil {
			return err
		}
		if prev, ok := siteOfHost[aa.Host]; ok && prev != site.Name {
			return fmt.Errorf("link host %s is served by two sites (%s and %s); name one with associated_site", aa.Host, prev, site.Name)
		}
		siteOfHost[aa.Host] = site.Name
		if prev, ok := hostOfSite[site.Name]; ok && prev != aa.Host {
			return fmt.Errorf("site %s would serve the association files of two hosts (%s and %s): one site serves the same files on every host bound to it. "+
				"Give the apps on the other host their own site (associated_site)", site.Name, prev, aa.Host)
		}
		hostOfSite[site.Name] = aa.Host
	}
	for _, host := range slices.Sorted(maps.Keys(siteOfHost)) {
		for i := range s.Entities.Frontends {
			fe := &s.Entities.Frontends[i]
			if fe.Name != siteOfHost[host] {
				continue
			}
			if fe.WellKnown == nil {
				fe.WellKnown = map[string]string{}
			}
			for rel, body := range files[host] {
				fe.WellKnown[strings.TrimPrefix(rel, applinksWellKnownPrefix)] = string(body)
			}
		}
	}
	return nil
}

// defaultAppLinkSource wires the real keystore reader.
func defaultAppLinkSource(env, projectDir string, e *KCLEntities, w io.Writer) appLinkSource {
	return appLinkSource{
		Env: env, ProjectDir: projectDir, Entities: e, Diagnostics: w,
		DebugPrint: func(frontendDir string) (string, error) {
			return applinks.DebugKeystoreFingerprint(context.Background(), applinks.ExecRunner,
				filepath.Join(frontendDir, "android", "app", "debug.keystore"))
		},
	}
}

// checkAppLinks is the render-time half: the declaration problems that need no
// keystore, no filesystem and no site, refused where every path that could
// ship the env passes through, so the author still has the KCL in front of
// them. It does NOT read the debug keystore (that is the deploy's, where the
// files are written), so `forge env shape` and a render stay
// machine-independent, and it does not require a site: a dev env serves
// nothing itself (the loop's host is a hosted dev site declared with the
// deploy), so requiring one would refuse `forge env up`.
func checkAppLinks(env string, e *KCLEntities) error {
	src := appLinkSource{
		Env: env, Entities: e,
		DebugPrint: func(string) (string, error) { return strings.Repeat("00:", 31) + "00", nil },
	}
	if apps, err := src.associatedApps(); err != nil || len(apps) == 0 {
		return err
	}
	// "debug" needs the app's frontend: checkable without reading the disk.
	for _, a := range e.AllClientApps() {
		if a.AssociatedSite != "" && slices.ContainsFunc(a.AndroidCertFingerprints, applinks.IsDebugFingerprint) && a.Frontend == "" {
			return fmt.Errorf("client app %s: android_cert_fingerprints lists \"debug\", which is the debug keystore of the app's frontend, but the app names no frontend. "+
				"Set frontend on the ClientApp, or list the SHA-256 fingerprint yourself", a.Name)
		}
	}
	src.ProjectDir = "."
	// Frontends need a path only for the keystore, which is stubbed above.
	_, err := src.appLinkFiles(context.Background())
	return err
}
