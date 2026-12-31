package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/assets"
	"github.com/reliant-labs/forge/internal/checksums"
)

// vendoredImport is one annotation proto forge copies into a project the
// first time one of the project's protos imports it.
type vendoredImport struct {
	// importPath is the path a project proto imports: "forge/v1/forge.proto".
	importPath string
	// relPath is the project-relative copy buf resolves that import from.
	relPath string
	// protoPackage is the file's proto package: the name a Go plugin's
	// `exclude_types` drops it by.
	protoPackage string
	// embedded returns forge's own copy, as this binary embeds it.
	embedded func() ([]byte, error)
	// write copies forge's embedded file into the copy's directory.
	write func(destDir string) error
}

// vendoredImports is every annotation proto forge vendors on demand: the two
// files internal/assets embeds. Both are buf COMPILE inputs only — their Go
// home is forge/pkg/forgepb and the protovalidate runtime respectively, so the
// Go buf template must never generate them (checkGoTemplateSkipsVendoredProtos).
func vendoredImports() []vendoredImport {
	return []vendoredImport{
		{importPath: assets.ForgeProtoImportPath, relPath: assets.ForgeProtoVendorRelPath,
			protoPackage: "forge.v1", embedded: assets.GetForgeV1Proto, write: assets.WriteForgeV1Proto},
		{importPath: assets.ValidateProtoImportPath, relPath: assets.ValidateProtoVendorRelPath,
			protoPackage: "buf.validate", embedded: assets.GetValidateProto, write: assets.WriteValidateProto},
	}
}

// ensureVendoredProtos keeps each annotation proto a project proto imports —
// forge/v1/forge.proto, buf/validate/validate.proto — present in proto/ and
// equal to the copy embedded in the forge running it.
//
// Missing: vendored WHEN, and only when, some proto imports it. A project
// that uses `(forge.v1.config)` or `[(buf.validate.field)...]` needs the
// definitions on disk for buf to compile, and a project that does not stays
// clean. It runs before every buf invocation of `forge generate`, so it is
// demand-driven rather than stamped at birth: `forge project new` writes forge.proto into a
// greenfield tree, but a project that adopted forge in place, or one whose
// only forge-annotated protos are config protos, never got one, and buf
// failed on the import until it was copied in by hand.
//
// Stale: re-copied, and reported. The copy is forge's file, not the
// project's — nothing renders it per project — so a copy from an older forge
// silently withholds every annotation added since: a project that pinned a
// forge whose forge.proto gained `audience` could not write
// `(forge.v1.service).audience` until it hand-synced the file. Stale means
// different after assets.NormalizeVendoredProto, the comparison `forge lint
// --vendored-protos` makes, so a go_package rewrite or a CRLF checkout is not
// stale. Two copies are left alone: one the project took ownership of with
// `forge project disown <path>` (a deliberate customization), and one in the
// module that owns its go_package — forge's own repository, where
// proto/forge/v1/forge.proto is the source, not a copy.
//
// Only `forge generate` refreshes a stale copy. A reader that extracts the
// descriptor on demand (`forge project upgrade --check`, lint, project shapes,
// anything that calls codegen.LoadDescriptor) must not rewrite a tracked file
// in the project, so it runs ensureVendoredProtosMode with refreshStale false:
// a missing copy is still vendored (buf cannot compile without it), a stale
// one is left in place and returned, and `forge lint --vendored-protos`
// keeps reporting it.
func ensureVendoredProtos(projectDir string) error {
	return ensureVendoredProtosTo(projectDir, os.Stdout)
}

func ensureVendoredProtosTo(projectDir string, out io.Writer) error {
	_, err := ensureVendoredProtosMode(projectDir, out, true)
	return err
}

// ensureVendoredProtosMode is ensureVendoredProtos with the stale-copy
// behaviour chosen by refreshStale. It returns the project-relative paths of
// stale copies it left in place (always empty when refreshStale is true).
func ensureVendoredProtosMode(projectDir string, out io.Writer, refreshStale bool) ([]string, error) {
	var leftStale []string
	var missing []vendoredImport
	var cs *checksums.FileChecksums
	csLoaded := false
	for _, v := range vendoredImports() {
		path := filepath.Join(projectDir, filepath.FromSlash(v.relPath))
		got, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			missing = append(missing, v)
			continue
		}
		if err != nil {
			return nil, err
		}
		want, err := v.embedded()
		if err != nil {
			return nil, fmt.Errorf("read embedded %s: %w", v.relPath, err)
		}
		if assets.NormalizeVendoredProto(string(got)) == assets.NormalizeVendoredProto(string(want)) {
			continue
		}
		if !csLoaded {
			// Unreadable ownership state is "nothing disowned", as in the
			// lint: the copy is forge's unless the project said otherwise.
			cs, _ = checksums.Load(projectDir)
			csLoaded = true
		}
		if cs.IsDisowned(v.relPath) || projectOwnsGoPackage(projectDir, v.relPath) {
			continue
		}
		if !refreshStale {
			leftStale = append(leftStale, v.relPath)
			continue
		}
		if err := v.write(filepath.Dir(path)); err != nil {
			return nil, fmt.Errorf("refresh %s: %w", v.relPath, err)
		}
		_, _ = fmt.Fprintf(out, "🔄 Refreshed %s: it differed from the copy in this forge binary "+
			"(`forge project disown %s` keeps a deliberate customization)\n", v.relPath, v.relPath)
	}
	if len(missing) == 0 {
		return leftStale, nil
	}
	used, err := protosImporting(projectDir, missing)
	if err != nil {
		return nil, err
	}
	for _, v := range missing {
		if !used[v.importPath] {
			continue
		}
		dest := filepath.Join(projectDir, filepath.FromSlash(v.relPath))
		if err := v.write(filepath.Dir(dest)); err != nil {
			return nil, err
		}
	}
	return leftStale, nil
}

// protosImporting reports which of the candidates' import paths some .proto
// under projectDir/proto imports. The vendored copies themselves are skipped,
// so a file's own text can never trigger its vendoring.
func protosImporting(projectDir string, candidates []vendoredImport) (map[string]bool, error) {
	root := filepath.Join(projectDir, "proto")
	vendored := map[string]bool{}
	for _, v := range vendoredImports() {
		vendored[v.relPath] = true
	}
	used := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".proto") {
			return nil
		}
		if rel, rerr := filepath.Rel(projectDir, path); rerr == nil && vendored[filepath.ToSlash(rel)] {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		for _, v := range candidates {
			if bytes.Contains(b, []byte(`"`+v.importPath+`"`)) {
				used[v.importPath] = true
			}
		}
		if len(used) == len(candidates) {
			return fs.SkipAll
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return used, err
}
