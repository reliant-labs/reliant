package buildinfo

import (
	"runtime/debug"
	"strings"
	"testing"
)

// A verdict shared across machines names forge by its source only: a clean
// revision or an exact module version. A dirty or revision-less build, or a
// host binary compiling forge from a local replace, refuses with a reason.
func TestSharedIdentity(t *testing.T) {
	clean := func() *debug.BuildInfo {
		info := standaloneInfo()
		info.GoVersion = "go1.27.4"
		info.Main.Version = "(devel)"
		info.Settings = []debug.BuildSetting{{Key: "vcs.revision", Value: "912a7b2c850ea203cc7827d69ed004a59827aa31"}, {Key: "vcs.modified", Value: "false"}}
		return info
	}
	installed := &debug.BuildInfo{GoVersion: "go1.27.4", Main: debug.Module{Path: forgeModulePath, Version: "v1.40.0"}}
	embeddedTagged := embeddedInfo()
	embeddedTagged.GoVersion = "go1.27.4"
	for _, d := range embeddedTagged.Deps {
		d.Replace = nil
	}
	for _, tc := range []struct {
		name     string
		info     *debug.BuildInfo
		want     string
		refusing string
	}{
		{"clean revision", clean(), "forge@912a7b2c850ea203cc7827d69ed004a59827aa31 go=go1.27.4", ""},
		{"dirty", standaloneInfo(), "", "modified working tree"},
		{"no revision, no release", &debug.BuildInfo{Main: debug.Module{Path: forgeModulePath, Version: "(devel)"}}, "", "no vcs revision"},
		{"go install @version", installed, "forge v1.40.0 go=go1.27.4", ""},
		{"embedded from a local replace", embeddedInfo(), "", "local replace (../forge)"},
		{"embedded at a tag", embeddedTagged, "forge github.com/reliant-labs/forge/pkg@v0.0.3 github.com/reliant-labs/forge@v0.0.3 go=go1.27.4", ""},
		{"no build info", nil, "", "no build info"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, why := sharedIdentityFrom(tc.info, "", "")
			if got != tc.want {
				t.Fatalf("identity = %q, want %q (why %q)", got, tc.want, why)
			}
			if (why == "") != (tc.refusing == "") || !strings.Contains(why, tc.refusing) {
				t.Fatalf("why = %q, want it to mention %q", why, tc.refusing)
			}
		})
	}
}
