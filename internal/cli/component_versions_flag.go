package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/pflag"

	"github.com/reliant-labs/forge/pkg/release"
)

// componentVersionFlag is the --component-version flag's name, on `forge env
// build <env> --release <v>` and `forge release record`.
const componentVersionFlag = "component-version"

// componentVersionsFlag is --component-version NAME=VERSION, repeatable: the
// versions of the separately versioned products a release ships, recorded on
// it as evidence (release.Release.ComponentVersions). A control plane whose
// train ships reliant v1.60.0 in its own v1.59.1-rc.1 passes
// --component-version reliant=v1.60.0, and every reader of the release shows
// the pair.
//
// Each value is checked as it is parsed, by the rule the release itself
// validates with, so a malformed one is a usage error before anything builds.
type componentVersionsFlag map[string]string

var _ pflag.Value = (*componentVersionsFlag)(nil)

func (f *componentVersionsFlag) String() string {
	if f == nil || len(*f) == 0 {
		return ""
	}
	parts := make([]string, 0, len(*f))
	for name, v := range *f {
		parts = append(parts, name+"="+v)
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

func (f *componentVersionsFlag) Type() string { return "NAME=VERSION" }

// Set parses one NAME=VERSION. Naming a component twice with two versions is
// refused: a release ships one version of each.
func (f *componentVersionsFlag) Set(s string) error {
	name, version, ok := strings.Cut(s, "=")
	if !ok {
		return fmt.Errorf("want NAME=VERSION (e.g. reliant=v1.60.0), got %q", s)
	}
	one := map[string]string{name: version}
	if err := release.ValidateComponentVersions(one); err != nil {
		return err
	}
	if *f == nil {
		*f = componentVersionsFlag{}
	}
	if prev, seen := (*f)[name]; seen && prev != version {
		return fmt.Errorf("component %q is given twice, as %s and %s: a release ships one version of each", name, prev, version)
	}
	(*f)[name] = version
	if len(*f) > release.MaxComponentVersions {
		return fmt.Errorf("at most %d component versions", release.MaxComponentVersions)
	}
	return nil
}

// versions is the release's ComponentVersions: nil when none were given.
func (f componentVersionsFlag) versions() map[string]string {
	if len(f) == 0 {
		return nil
	}
	out := make(map[string]string, len(f))
	for k, v := range f {
		out[k] = v
	}
	return out
}

// registerComponentVersionFlag declares --component-version on flags.
func registerComponentVersionFlag(flags *pflag.FlagSet, f *componentVersionsFlag, usage string) {
	flags.Var(f, componentVersionFlag, usage)
}
