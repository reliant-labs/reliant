package templates

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The React Native scaffold pins `expo` to one exact release and every
// Expo-managed package to that release's bundledNativeModules.json, so a
// scaffold is reproducible and Expo publishing a patch cannot make Expo
// Doctor flag the other pins as trailing.
//
// To bump the SDK: pick the release (`npm view expo@58 version`), download its
// tarball, copy `package/bundledNativeModules.json` over
// testdata/expo-sdk-58/bundledNativeModules.json, set `version` (and the
// babel-preset-expo dependency) in testdata/expo-sdk-58/expo.json, then run
// this test: it names every pin in react-native/package.json.tmpl to move.
// Re-run TestE2EMobileConsumerConformance before committing the bump.
//
// scripts/expo-versions.sh reads the template's pins daily and opens a
// deps:expo-outdated issue when Expo recommends newer ones.

var expoManaged = regexp.MustCompile(`^(expo($|-)|@expo/|jest-expo$|babel-preset-expo$)`)

func readExpoTestdata(t *testing.T, name string, into any) {
	t.Helper()
	b, err := os.ReadFile("testdata/expo-sdk-58/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestReactNativeManifestMatchesVendoredExpoMatrix(t *testing.T) {
	var release struct {
		Version      string
		Dependencies map[string]string
	}
	readExpoTestdata(t, "expo.json", &release)
	var matrix map[string]string
	readExpoTestdata(t, "bundledNativeModules.json", &matrix)

	for _, workspace := range []bool{false, true} {
		b, err := FrontendTemplates().Render("react-native/package.json.tmpl", FrontendTemplateData{FrontendName: "mobile", ProjectName: "demo", Workspaces: workspace, APIPackage: "@demo/api", HooksPackage: "@demo/hooks", UINativePackage: "@demo/ui-native"})
		if err != nil {
			t.Fatal(err)
		}
		var m struct{ Dependencies, DevDependencies map[string]string }
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		pins := map[string]string{}
		for _, section := range []map[string]string{m.Dependencies, m.DevDependencies} {
			for name, rng := range section {
				pins[name] = rng
			}
		}

		if got := pins["expo"]; got != release.Version {
			t.Errorf("workspace=%v: expo = %q, want the exact vendored release %q", workspace, got, release.Version)
		}
		for name, got := range pins {
			if strings.HasPrefix(got, "workspace:") {
				continue
			}
			if want, ok := matrix[name]; ok {
				if got != want {
					t.Errorf("workspace=%v: %s = %q, want %q (expo@%s bundledNativeModules.json)", workspace, name, got, want, release.Version)
				}
				continue
			}
			if want, ok := release.Dependencies[name]; ok {
				if got != strings.TrimPrefix(want, "~") {
					t.Errorf("workspace=%v: %s = %q, want exactly %q (expo@%s depends on %q)", workspace, name, got, strings.TrimPrefix(want, "~"), release.Version, want)
				}
				continue
			}
			if name != "expo" && expoManaged.MatchString(name) {
				t.Errorf("workspace=%v: %s is Expo-managed but is neither in expo@%s bundledNativeModules.json nor an expo dependency; Expo Doctor will flag it", workspace, name, release.Version)
			}
		}
		if got, want := pins["react-test-renderer"], matrix["react"]; got != want {
			t.Errorf("workspace=%v: react-test-renderer = %q, want %q (it must match the matrix's react)", workspace, got, want)
		}
		if got, want := pins["@react-native/jest-preset"], "~"+matrix["react-native"]; got != want {
			t.Errorf("workspace=%v: @react-native/jest-preset = %q, want %q (tracks react-native %s)", workspace, got, want, matrix["react-native"])
		}
	}
}
