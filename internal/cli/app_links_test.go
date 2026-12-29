package cli

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const appLinkTestFP = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99"

// appLinkEntities is an env with one react-native ClientApp bound to the host
// links.acme.example, a mobile frontend and one hosted static site.
func appLinkEntities(mut func(e *KCLEntities)) *KCLEntities {
	e := &KCLEntities{
		ClientApps: []ClientAppEntity{{
			Name: "acme-mobile", Platform: "react-native", AppID: "com.acme.mobile", Frontend: "mobile",
			UniversalLink: "https://links.acme.example/auth/handoff/callback", AssociatedSite: "web",
			AppleTeamID: "23P64LQTZD", AndroidCertFingerprints: []string{"debug"},
		}},
		Frontends: []FrontendEntity{
			{Name: "mobile", Type: "rn", Path: "frontends/mobile"},
			{Name: "web", Type: "vite", Path: "frontends/web", Runtime: FrontendRuntime{Type: FrontendRuntimeHosted}},
		},
	}
	if mut != nil {
		mut(e)
	}
	return e
}

func appLinkSourceFor(env string, e *KCLEntities) appLinkSource {
	return appLinkSource{
		Env: env, ProjectDir: "/proj", Entities: e,
		DebugPrint: func(string) (string, error) { return appLinkTestFP, nil },
	}
}

func TestAttachAppLinkFiles_RendersFromTheClientAppOntoTheOnlySite(t *testing.T) {
	e := appLinkEntities(nil)
	if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil {
		t.Fatal(err)
	}
	web := e.Frontends[1]
	if len(web.WellKnown) != 2 {
		t.Fatalf("site files = %v", web.WellKnown)
	}
	aasa := web.WellKnown["apple-app-site-association"]
	// The app id is the bundle identifier, and the one path the link names is
	// the one path claimed.
	if !strings.Contains(aasa, "23P64LQTZD.com.acme.mobile") || !strings.Contains(aasa, `"/": "/auth/handoff/callback"`) || strings.Contains(aasa, "oauthredirect") {
		t.Errorf("AASA = %s", aasa)
	}
	links := web.WellKnown["assetlinks.json"]
	if !strings.Contains(links, appLinkTestFP) || !strings.Contains(links, `"package_name": "com.acme.mobile"`) {
		t.Errorf("assetlinks = %s", links)
	}
	if len(e.Frontends[0].WellKnown) != 0 {
		t.Error("the mobile frontend must not carry the overlay")
	}
}

// An env declares the certificates that sign ITS builds: another env's
// ClientApp declaration is a different list, so prod never reads the debug key.
func TestAttachAppLinkFiles_ProdListsItsOwnFingerprintsAndNeverReadsTheDebugKeystore(t *testing.T) {
	prodFP := strings.ReplaceAll(appLinkTestFP, "AA", "BB")
	e := appLinkEntities(func(e *KCLEntities) { e.ClientApps[0].AndroidCertFingerprints = []string{prodFP} })
	src := appLinkSourceFor("prod", e)
	src.DebugPrint = func(string) (string, error) { return "", errors.New("the debug keystore must not be read for prod") }
	if err := attachAppLinkFiles(context.Background(), src); err != nil {
		t.Fatal(err)
	}
	links := e.Frontends[1].WellKnown["assetlinks.json"]
	if !strings.Contains(links, prodFP) || strings.Contains(links, appLinkTestFP) {
		t.Errorf("prod assetlinks = %s", links)
	}
}

func TestAttachAppLinkFiles_NoAssociationInputsChangesNothing(t *testing.T) {
	for name, mut := range map[string]func(e *KCLEntities){
		"no link": func(e *KCLEntities) {
			e.ClientApps = []ClientAppEntity{{Name: "m", Platform: "react-native", AppID: "com.acme.mobile"}}
		},
		"a link, no identities": func(e *KCLEntities) {
			e.ClientApps[0].AppleTeamID, e.ClientApps[0].AndroidCertFingerprints, e.ClientApps[0].AssociatedSite = "", nil, ""
		},
		"no apps": func(e *KCLEntities) { e.ClientApps = nil },
	} {
		t.Run(name, func(t *testing.T) {
			e := appLinkEntities(mut)
			if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil {
				t.Fatal(err)
			}
			for _, f := range e.Frontends {
				if len(f.WellKnown) != 0 {
					t.Errorf("%s got files: %v", f.Name, f.WellKnown)
				}
			}
		})
	}
}

func TestAttachAppLinkFiles_RefusesWhatItCannotBind(t *testing.T) {
	cases := []struct {
		name string
		mut  func(e *KCLEntities)
		want string
	}{
		{"a site with no link", func(e *KCLEntities) {
			e.ClientApps[0].UniversalLink, e.ClientApps[0].AssociatedSite = "", "web"
		}, "set universal_link"},
		{"a link with a port", func(e *KCLEntities) { e.ClientApps[0].UniversalLink = "https://links.acme.example:8443/cb" }, "has a port"},
		{"a link on localhost", func(e *KCLEntities) { e.ClientApps[0].UniversalLink = "https://localhost/cb" }, "bare lowercase hostname"},
		{"no declared site", func(e *KCLEntities) { e.Frontends = e.Frontends[:1] }, "is not a frontend of this env"},
		{"no signing identities", func(e *KCLEntities) {
			e.ClientApps[0].AppleTeamID, e.ClientApps[0].AndroidCertFingerprints = "", nil
		}, "nothing binds the app"},
		{"associated_site names the native app", func(e *KCLEntities) { e.ClientApps[0].AssociatedSite = "mobile" }, "is a native frontend"},
		{"associated_site names nothing", func(e *KCLEntities) { e.ClientApps[0].AssociatedSite = "nope" }, "is not a frontend of this env"},
		{"associated_site serves nothing", func(e *KCLEntities) {
			e.Frontends = append(e.Frontends, FrontendEntity{Name: "dev", Type: "vite", Runtime: FrontendRuntime{Type: FrontendRuntimeHost}})
			e.ClientApps[0].AssociatedSite = "dev"
		}, "not bound to a runtime that serves a site"},
		{"debug with no frontend", func(e *KCLEntities) { e.ClientApps[0].Frontend = "" }, "names no frontend"},
		{"debug with an undeclared frontend", func(e *KCLEntities) { e.ClientApps[0].Frontend = "nope" }, "is not a frontend of this env"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", appLinkEntities(tc.mut)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want one containing %q", err, tc.want)
			}
		})
	}
}

// Signing identities remain accepted on any platform without managed
// publication: associated_site, not universal_link, enables it.
func TestAttachAppLinkFiles_SigningIdentitiesWithNoLinkAreInactive(t *testing.T) {
	e := appLinkEntities(func(e *KCLEntities) {
		linked := e.ClientApps[0]
		legacy := linked
		legacy.Name, legacy.UniversalLink, legacy.Frontend, legacy.AssociatedSite = "legacy", "", "", ""
		e.ClientApps = append(e.ClientApps, legacy)
	})
	if err := checkAppLinks("dev", e); err != nil {
		t.Fatalf("beside a linked app: %v", err)
	}
	e.ClientApps = e.ClientApps[1:]
	if err := checkAppLinks("dev", e); err != nil {
		t.Fatalf("alone: %v", err)
	}
	if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil {
		t.Fatal(err)
	}
	for _, fe := range e.Frontends {
		if len(fe.WellKnown) != 0 {
			t.Errorf("%s serves %v for an app with no link", fe.Name, fe.WellKnown)
		}
	}
}

func TestAttachAppLinkFiles_AssociatedSiteSelectsAmongSeveral(t *testing.T) {
	e := appLinkEntities(func(e *KCLEntities) {
		e.Frontends = append(e.Frontends, FrontendEntity{Name: "docs", Type: "vite", Runtime: FrontendRuntime{Type: FrontendRuntimeBucket}})
		e.ClientApps[0].AssociatedSite = "docs"
	})
	if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil {
		t.Fatal(err)
	}
	if len(e.Frontends[2].WellKnown) != 2 || len(e.Frontends[1].WellKnown) != 0 {
		t.Errorf("web=%v docs=%v", e.Frontends[1].WellKnown, e.Frontends[2].WellKnown)
	}
}

func TestAttachAppLinkFiles_AMissingDebugKeystoreSaysHowToFixIt(t *testing.T) {
	src := appLinkSourceFor("dev", appLinkEntities(nil))
	src.DebugPrint = func(string) (string, error) { return "", errors.New("keystore not found") }
	err := attachAppLinkFiles(context.Background(), src)
	if err == nil || !strings.Contains(err.Error(), "expo prebuild") {
		t.Fatalf("err = %v", err)
	}
}

func TestAttachAppLinkFiles_IOSOnlyAndroidOnly(t *testing.T) {
	t.Run("ios only", func(t *testing.T) {
		e := appLinkEntities(func(e *KCLEntities) { e.ClientApps[0].AndroidCertFingerprints = nil })
		if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("staging", e)); err != nil {
			t.Fatal(err)
		}
		got := e.Frontends[1].WellKnown
		if len(got) != 1 || got["apple-app-site-association"] == "" {
			t.Errorf("files = %v: an env with no Android fingerprint renders only the AASA", got)
		}
	})
	t.Run("android only", func(t *testing.T) {
		e := appLinkEntities(func(e *KCLEntities) { e.ClientApps[0].AppleTeamID = "" })
		if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil {
			t.Fatal(err)
		}
		got := e.Frontends[1].WellKnown
		if len(got) != 1 || got["assetlinks.json"] == "" {
			t.Errorf("files = %v: an env with no team renders only assetlinks", got)
		}
	})
	t.Run("a platform that has no such side", func(t *testing.T) {
		e := appLinkEntities(func(e *KCLEntities) { e.ClientApps[0].Platform = "ios" })
		if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil {
			t.Fatal(err)
		}
		if got := e.Frontends[1].WellKnown; len(got) != 1 || got["apple-app-site-association"] == "" {
			t.Errorf("files = %v: an ios app has no Android entry", got)
		}
	})
}

// Two apps on one host share a site and one AASA; each is listed under its own
// path only. Apps on different hosts cannot share a site, and one host cannot
// be served by two sites.
func TestAttachAppLinkFiles_HostsAndSites(t *testing.T) {
	second := func(host, path string) ClientAppEntity {
		return ClientAppEntity{
			Name: "other", Platform: "react-native", AppID: "com.acme.other", Frontend: "mobile",
			UniversalLink: "https://" + host + path, AssociatedSite: "web", AppleTeamID: "23P64LQTZD", AndroidCertFingerprints: []string{appLinkTestFP},
		}
	}
	t.Run("same host, one site, each app under its own path", func(t *testing.T) {
		e := appLinkEntities(func(e *KCLEntities) { e.ClientApps = append(e.ClientApps, second("links.acme.example", "/other/cb")) })
		if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil {
			t.Fatal(err)
		}
		aasa := e.Frontends[1].WellKnown["apple-app-site-association"]
		var doc struct {
			AppLinks struct {
				Details []struct {
					AppIDs     []string `json:"appIDs"`
					Components []struct {
						Path string `json:"/"`
					} `json:"components"`
				} `json:"details"`
			} `json:"applinks"`
		}
		if err := json.Unmarshal([]byte(aasa), &doc); err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, d := range doc.AppLinks.Details {
			got[d.Components[0].Path] = strings.Join(d.AppIDs, ",")
		}
		want := map[string]string{"/auth/handoff/callback": "23P64LQTZD.com.acme.mobile", "/other/cb": "23P64LQTZD.com.acme.other"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("AASA claims %v, want each app under its own path only: %v", got, want)
		}
		again := e.Frontends[1].WellKnown["apple-app-site-association"]
		if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil || e.Frontends[1].WellKnown["apple-app-site-association"] != again {
			t.Errorf("a second attach changed the render (err %v)", err)
		}
	})
	t.Run("different hosts, one site: refused", func(t *testing.T) {
		e := appLinkEntities(func(e *KCLEntities) { e.ClientApps = append(e.ClientApps, second("other.acme.example", "/cb")) })
		err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e))
		if err == nil || !strings.Contains(err.Error(), "would serve the association files of two hosts") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("different hosts, separate sites", func(t *testing.T) {
		e := appLinkEntities(func(e *KCLEntities) {
			o := second("other.acme.example", "/cb")
			o.AssociatedSite = "links"
			e.ClientApps[0].AssociatedSite = "web"
			e.ClientApps = append(e.ClientApps, o)
			e.Frontends = append(e.Frontends, FrontendEntity{Name: "links", Type: "vite", Runtime: FrontendRuntime{Type: FrontendRuntimeHosted}})
		})
		if err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e)); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(e.Frontends[1].WellKnown["apple-app-site-association"], "com.acme.other") {
			t.Errorf("a host's file broadened to another host's app: %v", e.Frontends[1].WellKnown)
		}
		if !strings.Contains(e.Frontends[2].WellKnown["apple-app-site-association"], "com.acme.other") {
			t.Errorf("the second site has no file: %v", e.Frontends[2].WellKnown)
		}
	})
	t.Run("one host, two sites: refused", func(t *testing.T) {
		e := appLinkEntities(func(e *KCLEntities) {
			o := second("links.acme.example", "/other/cb")
			o.AssociatedSite = "links"
			e.ClientApps[0].AssociatedSite = "web"
			e.ClientApps = append(e.ClientApps, o)
			e.Frontends = append(e.Frontends, FrontendEntity{Name: "links", Type: "vite", Runtime: FrontendRuntime{Type: FrontendRuntimeHosted}})
		})
		err := attachAppLinkFiles(context.Background(), appLinkSourceFor("dev", e))
		if err == nil || !strings.Contains(err.Error(), "is served by two sites") {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestAttachAppLinkFiles_LegacyLinkedDeclarationsAreInactive(t *testing.T) {
	for name, legacy := range map[string]ClientAppEntity{
		"android with Apple metadata": {Platform: "android", AppleTeamID: "23P64LQTZD"},
		"ios with Android metadata":   {Platform: "ios", AndroidCertFingerprints: []string{"debug"}},
		"port with signing metadata":  {Platform: "react-native", UniversalLink: "https://legacy.example:8443/cb", AppleTeamID: "23P64LQTZD", AndroidCertFingerprints: []string{"debug"}},
	} {
		t.Run(name, func(t *testing.T) {
			legacy.Name, legacy.AppID = "legacy", "com.acme.legacy"
			if legacy.UniversalLink == "" {
				legacy.UniversalLink = "https://legacy.example/cb"
			}
			for _, withSite := range []bool{false, true} {
				e := &KCLEntities{ClientApps: []ClientAppEntity{legacy}}
				if withSite {
					e.Frontends = []FrontendEntity{{Name: "unmanaged", Type: "vite", WellKnown: map[string]string{"existing": "untouched"}}}
				}
				before := e.Frontends
				if err := checkAppLinks("dev", e); err != nil {
					t.Fatal(err)
				}
				src := appLinkSourceFor("dev", e)
				src.DebugPrint = func(string) (string, error) { t.Fatal("legacy app read a keystore"); return "", nil }
				if err := attachAppLinkFiles(context.Background(), src); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(e.Frontends, before) || (withSite && e.Frontends[0].WellKnown["existing"] != "untouched") {
					t.Fatalf("legacy app changed frontends: %v", e.Frontends)
				}
			}
			// A legacy debug fingerprint without a frontend must also be skipped
			// when an opted-in app makes checkAppLinks perform validation.
			e := appLinkEntities(func(e *KCLEntities) {
				e.ClientApps[0].AndroidCertFingerprints = []string{appLinkTestFP}
				e.ClientApps = append(e.ClientApps, legacy)
			})
			if err := checkAppLinks("dev", e); err != nil {
				t.Fatal(err)
			}
			src := appLinkSourceFor("dev", e)
			src.DebugPrint = func(string) (string, error) { t.Fatal("legacy app read a keystore"); return "", nil }
			if err := attachAppLinkFiles(context.Background(), src); err != nil {
				t.Fatal(err)
			}
			if got := e.Frontends[1].WellKnown; len(got) != 2 || strings.Contains(got["apple-app-site-association"]+got["assetlinks.json"], legacy.AppID) {
				t.Fatalf("legacy app affected managed files: %v", got)
			}
			if e.ClientApps[1].UniversalLink != legacy.UniversalLink || !reflect.DeepEqual(e.ClientApps[1], legacy) {
				t.Fatal("legacy declaration changed")
			}
		})
	}
}

// checkAppLinks runs at every render: it must refuse what needs no keystore,
// site or disk, and must not read the debug keystore.
func TestCheckAppLinks(t *testing.T) {
	if err := checkAppLinks("dev", appLinkEntities(nil)); err != nil {
		t.Fatalf("a valid declaration with the debug key was refused at render: %v", err)
	}
	if err := checkAppLinks("dev", appLinkEntities(func(e *KCLEntities) { e.Frontends = e.Frontends[:1] })); err != nil {
		t.Errorf("a missing site must not refuse `forge env up`: %v", err)
	}
	for name, tc := range map[string]struct {
		mut  func(e *KCLEntities)
		want string
	}{
		"site, no link": {func(e *KCLEntities) {
			e.ClientApps[0].UniversalLink, e.ClientApps[0].AssociatedSite = "", "web"
		}, "set universal_link"},
		"debug no front": {func(e *KCLEntities) { e.ClientApps[0].Frontend = "" }, "names no frontend"},
		"port":           {func(e *KCLEntities) { e.ClientApps[0].UniversalLink = "https://links.acme.example:1/cb" }, "has a port"},
	} {
		err := checkAppLinks("dev", appLinkEntities(tc.mut))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	if err := checkAppLinks("dev", nil); err != nil {
		t.Errorf("nil entities: %v", err)
	}
}
