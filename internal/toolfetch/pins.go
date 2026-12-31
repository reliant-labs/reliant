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

// KCL is the KCL CLI forge pins (toolpins.KCL). forge renders through the
// KCL runtime it links (LibKCL, toolpins.KCLRuntimeVersion), and runs the CLI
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
	Name: "libkcl", Version: toolpins.KCLRuntimeVersion, Repo: "kcl-lang/kcl",
	AssetPattern: "kcl-lib-{version}-{goos}-{goarch}.{format}",
	Files:        map[string]string{"linux": "libkcl.so", "darwin": "libkcl.dylib", "windows": "kcl.dll"},
	Checksums: map[string]string{
		"kcl-lib-v0.13.4-darwin-amd64.tar.gz": "c0213d48f6763c94dca72926dbe8e7ac1fb2f2fbdc9f946c3a6451f2c3d50c73",
		"kcl-lib-v0.13.4-darwin-arm64.tar.gz": "e79a41626598326d4b53663e036973fdad45f5d96ea5babed67bb34fb3dd2b02",
		"kcl-lib-v0.13.4-linux-amd64.tar.gz":  "01329149b058c0b9b154f1df743f899f856867a77386b173e089b85c72f51305",
		"kcl-lib-v0.13.4-linux-arm64.tar.gz":  "5a59af06ea3988f8f38df3e855ea49226df5f030c4978546bfb1fcbf3a86c521",
		"kcl-lib-v0.13.4-windows-amd64.zip":   "371f678f852113f68e341eab97f2411502e484b7e6e0327a6803a0b4a2ad31a8",
		"kcl-lib-v0.13.4-windows-arm64.zip":   "808f73a7aca47b749068a08be5bd35eb7ba2d674e7694f610a80cd97f1bf24b3",
	},
	BinaryChecksums: map[string]string{
		"kcl-lib-v0.13.4-darwin-amd64.tar.gz": "6fcc33d6664bff97573555ee811707dc0ca3cbffc25a1c57fb80d3ae14c5a3dd",
		"kcl-lib-v0.13.4-darwin-arm64.tar.gz": "603a0d2752ed6f47e69872442f902fd1b719592dee8a173f4878a0a6ad120d7a",
		"kcl-lib-v0.13.4-linux-amd64.tar.gz":  "067245f2b6c10f163401dee60f8bd484aeb13e18ac450a8a87a0e0c340ce19a2",
		"kcl-lib-v0.13.4-linux-arm64.tar.gz":  "adb6b44465b3e6d6ac3a05296efec6bbbb0aec890be9f9b08797c8f4233400e9",
		"kcl-lib-v0.13.4-windows-amd64.zip":   "9cb4c1d80009e8397536f4f04bf282ee2e19237ad3af76029b8e5d12e61e3bd7",
		"kcl-lib-v0.13.4-windows-arm64.zip":   "3ce8af561e74a501dbdd5fdf1e9fc5915508b688b24b7d20e3bca07c8c8938b2",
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
