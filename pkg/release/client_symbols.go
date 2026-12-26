package release

import (
	"fmt"
	"strings"
)

// A mobile app's debug files (forge.ClientApp: dSYMs, an R8 mapping, source
// maps; pkg/symbolicate) are filed in the platform registry per build, keyed
// so that a reader holding only (registry base, app, build) finds them with
// no lookup table, the way a frontend's source maps are (sourcemaps.go):
//
//	repository  <registry base>/<app>-symbols      ClientSymbolsRepository
//	tag         <build>                            ClientSymbolsTag
//
// <registry base> is `<registry host>/<org>/<project>`, the project's push
// base. <build> is what the app reports as app.build (else service.version),
// so a crash names the artifact its frames resolve through. The artifact's
// layer is the build's files as pkg/symbolicate lays them out
// (manifest.json first); its format is documented where it is written,
// internal/deploytarget/client_symbols_oci.go. forge writes it and the
// control plane's issue grouping reads it; both key it through these two
// functions.

// ClientSymbolsRepositorySuffix ends the repository segment an app's debug
// files live in.
const ClientSymbolsRepositorySuffix = "-symbols"

// ClientSymbolsRepository is the repository an app's debug files are pushed
// to: `<registryBase>/<encoded-app>-symbols`. Encode '-', '.' and '_' as
// '-h', '-d' and '-u': escaping the escape character keeps distinct app
// identities distinct. Writers and readers must use this same encoding.
func ClientSymbolsRepository(registryBase, app string) (string, error) {
	base := strings.TrimSuffix(strings.TrimSpace(registryBase), "/")
	if base == "" {
		return "", fmt.Errorf("debug files need a registry base (<host>/<org>/<project>) to be filed under")
	}
	label := strings.NewReplacer("-", "-h", ".", "-d", "_", "-u").Replace(app)
	segment := label + ClientSymbolsRepositorySuffix
	if !labelPattern.MatchString(label) || len(segment) > maxRepositoryLabel {
		return "", fmt.Errorf("client app %q cannot name a debug-file repository: as a registry label (%q) it must be lower-case letters, digits and '-' of at most %d characters",
			app, label, maxRepositoryLabel-len(ClientSymbolsRepositorySuffix))
	}
	return base + "/" + segment, nil
}

// ClientSymbolsTag is the registry tag a build's debug files are filed
// under: the build, with `+` read as `_` (SourcemapsTag's rule, for a build
// that is a whole service.version such as 1.4.0+412).
func ClientSymbolsTag(build string) (string, error) {
	tag, err := SourcemapsTag(build)
	if err != nil {
		return "", fmt.Errorf("build %q cannot be a registry tag (letters, digits, `_`, `.`, `-`; at most 128 characters; `+` is read as `_`)", build)
	}
	return tag, nil
}
