package toolfetch

import "github.com/reliant-labs/forge/pkg/toolpins"

// Syft is the SBOM generator forge pins (toolpins.Syft).
var Syft = fromPin(toolpins.Syft())

// Grype is the vulnerability scanner forge pins (toolpins.Grype). grype
// publishes no windows/arm64 or linux/riscv64 build: there forge falls back
// to `go install` (see Fetcher.Ensure).
var Grype = fromPin(toolpins.Grype())

// Cosign is the image signer forge pins (toolpins.Cosign): a cut signs and
// attests the images it pushed with it, and a promote verifies them, for an
// env whose delivery_policy.signing names a customer key or keyless Sigstore.
// cosign publishes bare executables, not archives (AssetFormat), and no
// windows/arm64 build: there forge falls back to `go install`.
var Cosign = fromPin(toolpins.Cosign())

// KCL is the KCL CLI forge pins (toolpins.KCL), the release of the KCL
// runtime forge embeds. forge renders through that runtime, and runs the CLI
// only to resolve a kcl.mod's git, OCI or registry dependencies
// (internal/kclmod), fetching it on that first use. `forge tools install kcl`
// installs it for whatever else shells out to `kcl` (a CI step, a script),
// from the verified release only: kcl has no GoPackage, so a platform it does
// not publish is MethodUnavailable.
var KCL = fromPin(toolpins.KCL())

// LibKCL is KCL's native runtime, the shared library every KCL evaluation
// loads (kcl-lang.io/lib/go/native). A plain `go build` of forge embeds it
// (kcl-lang.io/lib/go/lib, ~19 MB); forge's release builds are built with
// `-tags no_libembed` and carry none, so internal/libkcl installs it from here
// on first KCL use, or `forge tools install libkcl` does ahead of time.
//
// The archives are kcl-lang/kcl's own release assets, the ones
// kcl-lang.io/lib vendors its go/lib/<platform>/ files from
// (hack/download-libs.sh there): each library inside is byte-identical to
// the one the pinned kcl-lang.io/lib module embeds, which
// internal/libkcl's TestPinsAreTheModulesLibrary holds. kcl-lang/kcl
// publishes no checksums file for them, so both columns were derived (see
// below). It is not in pkg/toolpins: that package is the public record of
// the executables forge pins, and this is a library only forge loads.
//
// How the pins were made, and how to remake them on a kcl-lang.io/lib bump:
// download every kcl-lib-<tag>-<goos>-<goarch>.{tar.gz,zip} from
// https://github.com/kcl-lang/kcl/releases/tag/<tag>, sha256 each archive
// (Checksums), and sha256 the library inside it (BinaryChecksums), which
// must equal `sha256sum go/lib/<goos>-<goarch>/<file>` in the module
// (`go list -m -f '{{.Dir}}' kcl-lang.io/lib`).
// TestPinnedBinaryChecksumsMatchTheirArchives (FORGE_TEST_TOOLFETCH_LIVE=1)
// re-derives both from the release.
var LibKCL = Tool{
	Name: "libkcl", Version: toolpins.KCLVersion, Repo: "kcl-lang/kcl",
	AssetPattern: "kcl-lib-{version}-{goos}-{goarch}.{format}",
	Files:        map[string]string{"linux": "libkcl.so", "darwin": "libkcl.dylib", "windows": "kcl.dll"},
	Checksums: map[string]string{
		"kcl-lib-v0.13.3-darwin-amd64.tar.gz": "209c01a9eb09e5d1b1600020c4238909894ccec3c6eb6deb59d24fc7445a437a",
		"kcl-lib-v0.13.3-darwin-arm64.tar.gz": "e9dd4a83cc9f38055dccacd94703f853de92eb436b945d3fb4a48fcd556e8121",
		"kcl-lib-v0.13.3-linux-amd64.tar.gz":  "9fbcd5340d7f9cbe8142467f93fee01af9c0a76a9a1270c471da7e3ed2adbccf",
		"kcl-lib-v0.13.3-linux-arm64.tar.gz":  "66f4b82c77f52eb1ef617f9eb970cd8331615c09eee22129d77e903666e32bc7",
		"kcl-lib-v0.13.3-windows-amd64.zip":   "89a953d6c09382c844cbe08275ea4cb4944e577984fd17318d4808e7c214c407",
		"kcl-lib-v0.13.3-windows-arm64.zip":   "96a577ea97880c2b583df2eee97f86ffc0373b831860c20bcd30af9546aeff53",
	},
	BinaryChecksums: map[string]string{
		"kcl-lib-v0.13.3-darwin-amd64.tar.gz": "e15acfbea18e8c433d0dc2d2d9c50283cbe2e2df2f987a31dcf2f55d097ae359",
		"kcl-lib-v0.13.3-darwin-arm64.tar.gz": "e119e16ae102a994528cea940162b5c0c2b5394c360928f693fd1251fa9c814d",
		"kcl-lib-v0.13.3-linux-amd64.tar.gz":  "8da07c86320de50e46007ca3d829e1cba8bc4bba0ec8fe2bd26bd29a1d0a1eb8",
		"kcl-lib-v0.13.3-linux-arm64.tar.gz":  "2848752043d6ec4d71c8d62d716c54cf42bef3afbf52f5cd52dad075ec1cd755",
		"kcl-lib-v0.13.3-windows-amd64.zip":   "a1a327b6483e2fbadb75433ca6609ed541cfee3dcf1f580d5c6624d1810a5322",
		"kcl-lib-v0.13.3-windows-arm64.zip":   "0c6bbf003668503792e6eec32f7902ae845ea377294d14156fb70a8399934dc0",
	},
}

// Tools is every tool this package pins, in the order `forge tools install`
// lists them.
func Tools() []Tool { return []Tool{Syft, Grype, KCL, Cosign} }

// Libraries are the native libraries this package pins: LibKCL. They install
// like Tools (`forge tools install libkcl`), but are not executables, so
// they are not in pkg/toolpins and `forge doctor` does not list them (its
// kcl-plugin check loads the runtime instead).
func Libraries() []Tool { return []Tool{LibKCL} }

// FirstUseTools are the tools forge itself runs, and so fetches on first use:
// syft and grype. `forge doctor` reports these; kcl, which forge runs only
// for a kcl.mod with remote dependencies, has its own PATH check there.
func FirstUseTools() []Tool { return []Tool{Syft, Grype} }

// fromPin is the Tool for a public pin: pkg/toolpins is the one copy of the
// versions, the archive sums and the executable sums (and records how they
// were made); this package only installs them.
func fromPin(p toolpins.Tool) Tool {
	t := Tool{
		Name: p.Name, Version: p.Version, Repo: p.Repo, GoPackage: p.GoPackage, AssetPattern: p.ArchivePattern, AssetFormat: p.ArchiveFormat,
		Checksums: map[string]string{}, BinaryChecksums: map[string]string{},
	}
	for _, a := range p.Archives {
		t.Checksums[a.Name] = a.SHA256
		t.BinaryChecksums[a.Name] = a.BinarySHA256
	}
	return t
}
