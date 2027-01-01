// Package toolpins is the single source of truth for the non-Go tools forge
// installs as pinned upstream release binaries: syft (SBOM generation),
// grype (vulnerability scanning), kcl (the KCL CLI) and cosign (image
// signing and verification). For each one it records the name, the
// release version, where releases are published, and every release archive
// forge has a sha256 for, per GOOS/GOARCH.
//
// forge itself installs these through its tool cache (`forge tools install
// syft grype kcl cosign`; syft, grype and cosign also on first use); this package is for everything else that
// must run the SAME binary forge pins — a worker image that scans SBOMs
// forge uploaded (control-plane), a CI step, a Dockerfile generator:
//
//	g := toolpins.Grype()
//	url, _ := g.ReleaseURL("linux", "amd64")
//	sum, _ := g.SHA256("linux", "amd64")
//	bin, _ := g.BinarySHA256("linux", "amd64")
//	// download url, verify sum, extract g.Binary("linux"), verify it is bin
//
// # Compatibility
//
// This package is part of forge's public API and is held to forge's v1
// semver: changes are additive only. Fields and functions are never removed
// or renamed, and an existing field never changes meaning. Data changes are
// not API changes: a new version of a tool (with new archives and sums), a
// platform gaining or losing an archive upstream, or a new tool in All are
// routine and ship in any release. A consumer that pins a forge version
// therefore pins these tool versions with it; one that must not move pins
// forge.
//
// The values are plain data with no dependency on forge's internals. Every
// accessor returns a fresh copy, so a consumer can never change what forge,
// or another consumer in the same process, sees.
package toolpins

import "strings"

// The pinned versions, as release tags. They are also Syft().Version,
// Grype().Version, KCL().Version and Cosign().Version; KCLRuntimeVersion is
// the one that is no executable's.
const (
	SyftVersion  = "v1.57.2"
	GrypeVersion = "v0.122.1"
	// KCLVersion is the KCL CLI release (kcl-lang/cli), KCL().Version. forge
	// runs the CLI only to resolve a kcl.mod's git, OCI and registry
	// dependencies (`kcl mod metadata`); it renders nothing with it. It can
	// trail KCLRuntimeVersion: KCL cuts a runtime patch release without a
	// CLI (or kpm) release to match, as it did for v0.13.4.
	KCLVersion = "v0.13.3"
	// KCLRuntimeVersion is the KCL runtime release every forge render runs:
	// the kcl-lang.io/kcl-go and kcl-lang.io/lib modules forge links, and
	// the native library (libkcl, from kcl-lang/kcl's release) they load.
	// A consumer that evaluates KCL the way forge does pins its own
	// kcl-lang.io modules to this tag.
	KCLRuntimeVersion = "v0.13.4"
	// CosignVersion is the newest cosign v2 release. v2 still writes the
	// `sha256-<hex>.sig` / `.att` tags every v2 and v3 verifier reads (v3
	// defaults to the new bundle format, which a v2 verifier cannot).
	CosignVersion = "v2.6.6"
)

// DefaultBaseURL is where releases are published. ReleaseURL joins it with
// ReleaseURLPattern; a mirror of github.com serves the same paths under its
// own base (ReleaseURLFrom).
const DefaultBaseURL = "https://github.com"

// ReleaseURLPattern is the path of an archive under a base URL. {repo} is
// Tool.Repo, {version} is Tool.Version and {archive} is Archive.Name.
const ReleaseURLPattern = "{base}/{repo}/releases/download/{version}/{archive}"

// GoreleaserArchivePattern is the archive name goreleaser writes, and the
// one a Tool with no ArchivePattern of its own uses:
// "grype_0.122.1_linux_amd64.tar.gz".
const GoreleaserArchivePattern = "{name}_{bare_version}_{goos}_{goarch}.{format}"

// Archive formats.
const (
	FormatTarGz = "tar.gz"
	FormatZip   = "zip"
	// FormatBinary is a release asset that IS the executable, not an
	// archive holding it (cosign publishes `cosign-linux-amd64`). Its
	// SHA256 and BinarySHA256 are the same value.
	FormatBinary = "binary"
)

// Tool is one pinned upstream release.
type Tool struct {
	// Name is the tool's name and its executable's base name: "grype".
	Name string `json:"name"`
	// Version is the release tag: "v0.122.1". Archive names carry it without
	// the leading "v", as goreleaser writes them.
	Version string `json:"version"`
	// Repo is the GitHub owner/repo the release is published under:
	// "anchore/grype".
	Repo string `json:"repo"`
	// GoPackage is the main package that builds the tool with
	// `go install <GoPackage>@<Version>`, for a platform with no archive.
	GoPackage string `json:"go_package"`
	// Archives is every release archive forge has a sha256 for, one per
	// platform, sorted by GOOS then GOARCH. A platform with none here has no
	// verified binary.
	Archives []Archive `json:"archives"`
	// ArchivePattern is how the release names its archives, when that is
	// not goreleaser's layout (GoreleaserArchivePattern, which "" means):
	// kcl's is "kcl-{version}-{goos}-{goarch}.{format}". {name} is Name,
	// {version} the tag as written, {bare_version} the tag without its
	// leading "v", {goos} and {goarch} the platform and {format} FormatTarGz
	// or FormatZip. Archive.Name is already the rendered name; ArchiveName
	// renders it for a platform forge pins no archive for. {exe} is ".exe"
	// on Windows and "" elsewhere, for a release that names its bare
	// executables (FormatBinary).
	ArchivePattern string `json:"archive_pattern,omitempty"`
	// ArchiveFormat is FormatBinary for a release whose assets are the
	// executables themselves; "" is the default, FormatTarGz (FormatZip on
	// Windows).
	ArchiveFormat string `json:"archive_format,omitempty"`
}

// Archive is one release archive of a Tool, for one platform.
type Archive struct {
	// GOOS and GOARCH name the platform, in Go's spelling: "linux", "amd64".
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	// Name is the release asset's file name:
	// "grype_0.122.1_linux_amd64.tar.gz", "kcl-v0.13.3-linux-amd64.tar.gz".
	Name string `json:"name"`
	// Format is FormatTarGz, FormatZip or FormatBinary.
	Format string `json:"format"`
	// SHA256 is the archive's sha256, lower-case hex, copied from the
	// release's own checksums file.
	SHA256 string `json:"sha256"`
	// BinarySHA256 is the sha256 of the executable inside the archive
	// (Binary), lower-case hex. Upstream publishes no such sum: forge
	// derived it by downloading the archive, verifying it against SHA256
	// and hashing the member. A consumer that caches the extracted binary
	// can check it against this value without trusting its own cache.
	BinarySHA256 string `json:"binary_sha256"`
	// Binary is the executable's file name inside the archive: the tool's
	// name, plus ".exe" on Windows.
	Binary string `json:"binary"`
}

// pinsHowTo: how the pins below were made, and how to remake them on a bump.
//
//   - Archive SHA256: copied verbatim from the release's
//     <repo>_<ver>_checksums.txt (kcl's is cli_0.13.3_checksums.txt, as its
//     repository is kcl-lang/cli), archives only. testdata/ holds that file;
//     TestPinsMatchTheUpstreamChecksumsFiles holds every pin to it.
//   - Archive BinarySHA256: every pinned archive was downloaded once from
//     its ReleaseURL, checked against its SHA256 (`sha256sum`, all matched),
//     and its executable hashed: `tar xzOf <archive> <name> | sha256sum`, or
//     `unzip -p <archive> <name>.exe | sha256sum` for a .zip. forge's
//     installer refuses an archive whose executable misses this value, and
//     internal/toolfetch's TestPinnedBinaryChecksumsMatchTheirArchives
//     (FORGE_TEST_TOOLFETCH_LIVE=1) re-derives every one from the release.
//   - A FormatBinary asset is the executable: its BinarySHA256 is its
//     SHA256, checked by `sha256sum <asset>` after the download.

// Syft returns the pinned syft release.
func Syft() Tool {
	return tool("syft", SyftVersion, "anchore/syft", "github.com/anchore/syft/cmd/syft",
		// Each row: GOOS, GOARCH, the archive's sha256 from
		// syft_1.57.2_checksums.txt (archives only, not the .deb, .rpm or
		// .sbom assets), then its executable's sha256 (see pinsHowTo).
		"darwin", "amd64", "73c6100bc43fbcc1c99aed3428d859c6289c4076be7e296dde7e427324c15908", "937b74689e65014b1f5720ded9b3bbf6a464c0e3f50f1c162cbaf3373199bd8e",
		"darwin", "arm64", "38afbcc03a9d9afac2d7572432fd2c435e051e03930582ea90f4710ffb515224", "a55d46242c69903c31c10fdceb4579a9f712280b6994001949f8ef634558a99f",
		"linux", "amd64", "ad92bd3ec1b94a3df01d4d0aec199afa9c42b72e86da436ff5f837914d32706b", "17cc40c1e40dbfdeb8c84b6d9928909bceb793f22e8a8023ef408625f1d96ec5",
		"linux", "arm64", "8efe605309c98798e1ee0cffdcf8c05ca26819b4cd44c0b03650f1e963e9bdb6", "2bbe674996bbe831dcc68fa50b0c5e68acd728c5d9da7cc68d88713a9ef6b748",
		"linux", "ppc64le", "9475031e14788f78006c63660a657671470cae841d1f221ad84d7f69c20366aa", "a3ca5d637bfbbeab5950ba329a102dae6a4b33b637fd0b66e7509556ddf0755f",
		"linux", "riscv64", "b1c5ac17db3779f91d01a0583a78c031fa971bdbb5ea3fb1665f78722debff56", "15415fcac4d1a52dbb8fe1ad3925331eb0136b58514a7578670e5407840a526a",
		"linux", "s390x", "87267ac3bcdd7c4545a5715c811cd9a96d76a06a9788b8508a17f5cf1545c280", "9442f0ba30d06d1ae9e6809e764cc595310b43bef232283a09f385c2d2914782",
		"windows", "amd64", "0a10e03ffd124c304fd7e7491262dba2e5f68eb12378b106d7525146675b2e3a", "5c9d2ba5affae29c3c5ba5796ad28fc72780189fafcb893544325902a298b17e",
		"windows", "arm64", "7f3cace29c2a7d2478de834aaa42663b8dbf82c9e8abc6a0917b437584ea54e1", "fc0dc146da865c78c3be317bbdfaa2d28e90dd80594c39cccd56ec5603c82621",
	)
}

// Grype returns the pinned grype release. grype publishes no linux/riscv64
// or windows/arm64 archive.
func Grype() Tool {
	return tool("grype", GrypeVersion, "anchore/grype", "github.com/anchore/grype/cmd/grype",
		// Each row: GOOS, GOARCH, the archive's sha256 from
		// grype_0.122.1_checksums.txt (archives only), then its executable's
		// sha256 (see pinsHowTo).
		"darwin", "amd64", "8063aef11b52e6da342068aa6980e92f40b28849eff990c8375a0a8e6b6dfbc5", "ca82c975f0788c9fa5a882c5eaa4b848e9d2c7c7d28d20519eadfe3cdc9a22f4",
		"darwin", "arm64", "8bbb3c01695d1e954875cf9f7403c5d3cdb652caf763867955fad520e3cd6c00", "df8effdd7d4069cfd8762516aa37ddc9e5bf026469f4f509daae2ef730c517f1",
		"linux", "amd64", "f1ba7e2917ee1395618de20a98da0aa7c0fb1788927797651047c50502a37538", "322a7839c1c9f6c1b6ac0aa6b61a7d94139b7f24780b82a05b63caab56d4286b",
		"linux", "arm64", "819e5be3d9516432fedb7b6b56df7306c3a16607606dfc05826eefbb00e471da", "bd313717cfe7fa6807fed57942b661b02aa1709c77faaf3079a9b217b3a3d98c",
		"linux", "ppc64le", "b85faf0e6770b39758a5803e6517d6c6d4e57a5fe8e09f33ce6e678a0ef3fba0", "ed8366874c0adad69486643d9dad9ec74e8750519c8bc56971a63517ec421d21",
		"linux", "s390x", "4aff31dc3e75fb4e46d667c3a9b4fc6ce87e57221ebbd484b8aff223e0c6c406", "24aed62d4ef97ce7cc8cb6075af3b19bf7acef6866f3bbd2eb5e32467af76317",
		"windows", "amd64", "24e19d6378782d2da343b80c632e342bcdd3bd1bf44e415a0ff81cf85ce1043a", "663d5d39c88013ef043a159f7ccc3bf6a17a1bb1346edfc2272e2b7e241daf27",
	)
}

// KCL returns the pinned KCL CLI release (kcl-lang/cli). Its archives are
// not goreleaser's (ArchivePattern), and it publishes darwin, linux and
// windows on amd64 and arm64 only. It has no GoPackage: the CLI links KCL's
// native runtime, prebuilt for exactly those platforms, so no `go install`
// could build it where there is no archive.
func KCL() Tool {
	t := Tool{Name: "kcl", Version: KCLVersion, Repo: "kcl-lang/cli", ArchivePattern: "kcl-{version}-{goos}-{goarch}.{format}"}
	return t.withArchives(
		// Each row: GOOS, GOARCH, the archive's sha256 from
		// cli_0.13.3_checksums.txt, then its executable's sha256 (see
		// pinsHowTo). The release's linux-musl-amd64 archive is not in its
		// checksums file, and musl is no GOOS: forge pins it nowhere.
		"darwin", "amd64", "619e07eae8647c31e7d4187eeeacc8d76b8c10a6c37ddbcfa7d0d618abee9f43", "85e5cc937c5266a501e202f9b651ac8046f740107cdf2ec1cb675f9960f133bd",
		"darwin", "arm64", "df663e05e53d09373d6cd34fe198626565804b4c9001e0da4b7c1e55a3506d77", "44ec0b232831d7b0b04a3bf2d933e763d760091cbd42c466d37ea618721e38e0",
		"linux", "amd64", "37c8bf8e965f3f04f512a46fdb1ba471174d7d4592a831123115bcedb77d2633", "3b92dc24af189016ace046801f0558ec3dae7830f687c8eb2c87b06f19a80337",
		"linux", "arm64", "f9275285bfe7fb8e6911a7459dd4a81305ff176fac68455431c10de50aff36ff", "ac660dccd66df550c8684d1de2bd73df30e64e6e5ff11b9441e6903a768c5ddd",
		"windows", "amd64", "a88be63f2e18ca75423436d9ab6ad0bfe3f6f10708b646230976c2b677d55892", "eb7ad1eb5c3ee3ca512100b07f5c5668ab0960b6787955dc3bd87aa4a1db0cc3",
		"windows", "arm64", "eb1b3884fbb4462c78c893045c65cca957973cf3d9b72e7f3e75c578403f6cb8", "084f6b917322fa0ac082ffa8e1a91b94b523dd616900b7b4aebd398676374e36",
	)
}

// Cosign returns the pinned cosign release (sigstore/cosign). Its assets are
// the bare executables (FormatBinary, `cosign-<goos>-<goarch>[.exe]`), and it
// publishes no windows/arm64 build: there forge falls back to `go install`.
func Cosign() Tool {
	t := Tool{
		Name: "cosign", Version: CosignVersion, Repo: "sigstore/cosign", GoPackage: "github.com/sigstore/cosign/v2/cmd/cosign",
		ArchivePattern: "{name}-{goos}-{goarch}{exe}", ArchiveFormat: FormatBinary,
	}
	return t.withArchives(
		// Each row: GOOS, GOARCH, then the asset's sha256 from
		// cosign_checksums.txt twice: the asset is the executable (see
		// pinsHowTo). The pivkey-pkcs11key builds (cgo, for hardware keys)
		// and the .deb/.rpm/.apk packages are not pinned.
		"darwin", "amd64", "0e7ec41153e375c4c3a6f56d79553463ac5ddf4ba62fc43a577875e096686208", "0e7ec41153e375c4c3a6f56d79553463ac5ddf4ba62fc43a577875e096686208",
		"darwin", "arm64", "0f2d189dcedbd5da8025072ab7ba27d76687164bf5f60ea3601050cc173363e4", "0f2d189dcedbd5da8025072ab7ba27d76687164bf5f60ea3601050cc173363e4",
		"linux", "amd64", "5fa3aa8eb78b8bdb29f129ee080a7581b411fa2240e270174f8b0ce18ef78905", "5fa3aa8eb78b8bdb29f129ee080a7581b411fa2240e270174f8b0ce18ef78905",
		"linux", "arm", "90676f488b430282b0665632a7d435165b661c91d643955715ce0df6653f6c1a", "90676f488b430282b0665632a7d435165b661c91d643955715ce0df6653f6c1a",
		"linux", "arm64", "542d347f063b024a68bdf6f84927f5093b9684c843021a04b0ecdf2fef9e39d7", "542d347f063b024a68bdf6f84927f5093b9684c843021a04b0ecdf2fef9e39d7",
		"linux", "ppc64le", "8c41f8c40a077635f5783db08197bb161b678f1dbdb77461edc84a9b553c7693", "8c41f8c40a077635f5783db08197bb161b678f1dbdb77461edc84a9b553c7693",
		"linux", "riscv64", "2f11dc952f4d8dc89709c1f8740b2b12979009315397789953de9c291ed6ca22", "2f11dc952f4d8dc89709c1f8740b2b12979009315397789953de9c291ed6ca22",
		"linux", "s390x", "e5ab033cdc3ae9890699a0f5d04836c6ddfe28c7c47d75674538833a6ac7bb53", "e5ab033cdc3ae9890699a0f5d04836c6ddfe28c7c47d75674538833a6ac7bb53",
		"windows", "amd64", "6f0a35ed946e51204e695516bf5c5c16523e40cdc82845d30fbeb123dfc616ce", "6f0a35ed946e51204e695516bf5c5c16523e40cdc82845d30fbeb123dfc616ce",
	)
}

// All returns every pinned tool, sorted by name.
func All() []Tool { return []Tool{Cosign(), Grype(), KCL(), Syft()} }

// Lookup returns the pinned tool named name.
func Lookup(name string) (Tool, bool) {
	for _, t := range All() {
		if t.Name == name {
			return t, true
		}
	}
	return Tool{}, false
}

// Archive returns t's archive for goos/goarch, if forge pins one.
func (t Tool) Archive(goos, goarch string) (Archive, bool) {
	for _, a := range t.Archives {
		if a.GOOS == goos && a.GOARCH == goarch {
			return a, true
		}
	}
	return Archive{}, false
}

// SHA256 returns the sha256 of t's archive for goos/goarch.
func (t Tool) SHA256(goos, goarch string) (string, bool) {
	a, ok := t.Archive(goos, goarch)
	return a.SHA256, ok
}

// BinarySHA256 returns the sha256 of the executable inside t's archive for
// goos/goarch.
func (t Tool) BinarySHA256(goos, goarch string) (string, bool) {
	a, ok := t.Archive(goos, goarch)
	return a.BinarySHA256, ok
}

// ReleaseURL returns where t's archive for goos/goarch is published.
func (t Tool) ReleaseURL(goos, goarch string) (string, bool) {
	return t.ReleaseURLFrom(DefaultBaseURL, goos, goarch)
}

// ReleaseURLFrom is ReleaseURL under another base: a mirror of github.com
// that serves the same paths.
func (t Tool) ReleaseURLFrom(base, goos, goarch string) (string, bool) {
	a, ok := t.Archive(goos, goarch)
	if !ok {
		return "", false
	}
	return strings.NewReplacer(
		"{base}", strings.TrimRight(base, "/"),
		"{repo}", t.Repo,
		"{version}", t.Version,
		"{archive}", a.Name,
	).Replace(ReleaseURLPattern), true
}

// Binary returns the executable's file name on goos.
func (t Tool) Binary(goos string) string { return binaryName(t.Name, goos) }

// ArchiveName returns the name t's release gives its archive for
// goos/goarch, whether or not forge pins one: t.ArchivePattern rendered, by
// default goreleaser's <name>_<version without v>_<goos>_<goarch>.<tar.gz|zip>.
func (t Tool) ArchiveName(goos, goarch string) string {
	exe := ""
	if goos == "windows" {
		exe = ".exe"
	}
	pattern := t.ArchivePattern
	if pattern == "" {
		pattern = GoreleaserArchivePattern
	}
	return strings.NewReplacer(
		"{name}", t.Name,
		"{bare_version}", strings.TrimPrefix(t.Version, "v"),
		"{version}", t.Version,
		"{goos}", goos,
		"{goarch}", goarch,
		"{format}", t.formatFor(goos),
		"{exe}", exe,
	).Replace(pattern)
}

func (t Tool) formatFor(goos string) string {
	if t.ArchiveFormat == FormatBinary {
		return FormatBinary
	}
	if goos == "windows" {
		return FormatZip
	}
	return FormatTarGz
}

func binaryName(name, goos string) string {
	if goos == "windows" {
		return name + ".exe"
	}
	return name
}

// tool builds a Tool from (goos, goarch, archive sha256, executable sha256)
// quadruples, already sorted.
func tool(name, version, repo, goPackage string, quads ...string) Tool {
	t := Tool{Name: name, Version: version, Repo: repo, GoPackage: goPackage}
	return t.withArchives(quads...)
}

// withArchives is t with an Archive for each (goos, goarch, archive sha256,
// executable sha256) quadruple, already sorted, named by t.ArchiveName.
func (t Tool) withArchives(quads ...string) Tool {
	for i := 0; i+3 < len(quads); i += 4 {
		goos, goarch := quads[i], quads[i+1]
		t.Archives = append(t.Archives, Archive{
			GOOS: goos, GOARCH: goarch,
			Name:         t.ArchiveName(goos, goarch),
			Format:       t.formatFor(goos),
			SHA256:       quads[i+2],
			BinarySHA256: quads[i+3],
			Binary:       binaryName(t.Name, goos),
		})
	}
	return t
}
