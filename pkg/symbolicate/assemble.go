package symbolicate

import (
	"bytes"
	"crypto/sha256"
	"debug/dwarf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// MaxBuildBytes bounds one build's debug files, uncompressed: an upload past
// it is refused. A large app's dSYMs, every framework included, run to a few
// hundred MB; 2 GiB leaves room for that and stops a wrong directory (a
// whole DerivedData) from being filed.
const MaxBuildBytes int64 = 2 << 30

// Demangler turns mangled names into readable ones. Assemble calls it with
// every Swift linkage name of a dSYM (Demangle) or C++ linkage name of an ELF
// library (DemangleCXX); the names it returns are stored beside the file, so
// the readers never need a demangler of their own.
type Demangler func(mangled []string) (map[string]string, error)

// AssembleOptions configures Assemble.
type AssembleOptions struct {
	// Demangle demangles Swift names; nil keeps the DWARF names (a frame
	// then reads `Cart.checkout`, not `Cart.checkout(discount:)`).
	Demangle Demangler
	// DemangleCXX demangles the C++ (Itanium) names of an ELF library; nil
	// keeps the DWARF names (`shop::Cart::total`, not
	// `shop::Cart::total(shop::Cart const*, int)`, which llvm-symbolizer
	// and ndk-stack print).
	DemangleCXX Demangler
	// Warn receives what was skipped (names that could not be demangled, a
	// stripped library in a directory). Nil discards it.
	Warn func(string)
	// Check, when set, judges the build's manifest before it is written: an
	// error refuses the build, and Assemble returns it.
	Check func(Manifest) error
}

// Assemble files the debug files at inputs into dir, which must not exist,
// and writes its manifest.json. An input is a .dSYM bundle, a dSYM's DWARF
// file, an unstripped ELF library (libshop.so, or AGP's libshop.so.dbg), a
// directory holding .dSYM bundles or libraries (an Xcode archive's dSYMs
// folder, Gradle's merged_native_libs), an R8/ProGuard mapping.txt or a
// JavaScript source map; any other file is refused (ErrNotDebugFile), and so
// is a build past MaxBuildBytes. A stripped library is refused when named,
// and skipped (with a warning) when a directory holds it beside unstripped
// ones.
func Assemble(dir, app, build string, inputs []string, opts AssembleOptions) (Manifest, error) {
	m := Manifest{Schema: ManifestSchema, App: app, Build: build}
	if app == "" || build == "" {
		return m, errors.New("name the app and the build")
	}
	if len(inputs) == 0 {
		return m, errors.New("name at least one debug file: a .dSYM, an unstripped .so, a mapping.txt or a source map")
	}
	files, err := expandInputs(inputs)
	if err != nil {
		return m, err
	}
	var total int64
	for _, f := range files {
		st, err := os.Stat(f.path)
		if err != nil {
			return m, err
		}
		total += st.Size()
	}
	if total > MaxBuildBytes {
		return m, fmt.Errorf("the debug files total %d MiB, over the %d MiB a build may hold: name the dSYMs, mapping or source maps of the build, not a whole build directory", total>>20, MaxBuildBytes>>20)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return m, err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return m, err
	}
	warn := opts.Warn
	if warn == nil {
		warn = func(string) {}
	}
	seen := map[string]string{}
	for _, in := range files {
		src := in.path
		data, err := os.ReadFile(src)
		if err != nil {
			return m, err
		}
		mf, extra, err := classify(src, data, opts, warn)
		if err != nil {
			if in.inDir && errors.Is(err, errNoDWARF) {
				warn(fmt.Sprintf("skipped %v", err))
				continue
			}
			return m, err
		}
		if prev, dup := seen[mf.Path]; dup {
			return m, fmt.Errorf("%s and %s are the same debug file (%s): name one", prev, src, mf.Path)
		}
		seen[mf.Path] = src
		if err := writeFileAt(dir, mf.Path, data); err != nil {
			return m, err
		}
		sum := sha256.Sum256(data)
		mf.SHA256, mf.Size = hex.EncodeToString(sum[:]), int64(len(data))
		for p, b := range extra {
			if err := writeFileAt(dir, p, b); err != nil {
				return m, err
			}
		}
		m.Files = append(m.Files, mf)
	}
	if len(m.Files) == 0 {
		return m, fmt.Errorf("%w: every library the inputs hold is stripped: name the unstripped ones", ErrNotDebugFile)
	}
	mappings := 0
	for _, f := range m.Files {
		if f.Kind == KindMapping {
			mappings++
		}
	}
	if mappings > 1 {
		return m, errors.New("a build has one mapping.txt: name only the release variant's")
	}
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	if err := m.Validate(); err != nil {
		return m, err
	}
	if opts.Check != nil {
		if err := opts.Check(m); err != nil {
			return m, err
		}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return m, err
	}
	return m, os.WriteFile(filepath.Join(dir, ManifestName), append(b, '\n'), 0o644)
}

// debugInput is one file Assemble reads; inDir is true for a file a
// directory input held (it may skip a stripped library there).
type debugInput struct {
	path  string
	inDir bool
}

// expandInputs turns the inputs into files: a .dSYM bundle into its DWARF
// files, a directory into the DWARF files of the .dSYM bundles under it and
// the ELF libraries (*.so, *.so.dbg) in it.
func expandInputs(inputs []string) ([]debugInput, error) {
	var out []debugInput
	for _, in := range inputs {
		st, err := os.Stat(in)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			out = append(out, debugInput{path: in})
			continue
		}
		found := 0
		err = filepath.WalkDir(in, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() && strings.HasSuffix(d.Name(), ".dSYM") {
				dwarfDir := filepath.Join(p, "Contents", "Resources", "DWARF")
				entries, err := os.ReadDir(dwarfDir)
				if err != nil {
					return fmt.Errorf("%s is not a dSYM bundle (no Contents/Resources/DWARF): %w", p, err)
				}
				for _, e := range entries {
					if !e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
						out = append(out, debugInput{path: filepath.Join(dwarfDir, e.Name()), inDir: true})
						found++
					}
				}
				return filepath.SkipDir
			}
			if d.Type().IsRegular() && isELFLibraryName(d.Name()) {
				out = append(out, debugInput{path: p, inDir: true})
				found++
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		if found == 0 {
			return nil, fmt.Errorf("%w: directory %s holds no .dSYM bundle and no .so library", ErrNotDebugFile, in)
		}
	}
	return out, nil
}

// isELFLibraryName reports whether a file name is a native library's or
// AGP's debug file of one.
func isELFLibraryName(name string) bool {
	return strings.HasSuffix(name, ".so") || strings.HasSuffix(name, ".so.dbg")
}

// classify reads one file, refuses it when it is no debug file, and says
// where in the build it goes; extra are files stored beside it (the
// demangled names of a dSYM or an ELF library).
func classify(src string, data []byte, opts AssembleOptions, warn func(string)) (ManifestFile, map[string][]byte, error) {
	base := filepath.Base(src)
	switch {
	case isMachO(data):
		info, err := ReadAppleDebugInfo(bytes.NewReader(data), base)
		if err != nil {
			return ManifestFile{}, nil, fmt.Errorf("%s: %w", src, err)
		}
		mf := ManifestFile{Kind: KindDSYM, Name: base, Path: path.Join("dsym", info.Images[0].UUID, base)}
		for _, img := range info.Images {
			mf.Images = append(mf.Images, ManifestImage{UUID: img.UUID, Arch: img.Arch})
		}
		var extra map[string][]byte
		if opts.Demangle != nil {
			if names := swiftNames(info); len(names) > 0 {
				mf.Names = path.Join("dsym", info.Images[0].UUID, base+".names")
				extra = demangledNames(src, "Swift", names, opts.Demangle, mf.Names, warn)
				if extra == nil {
					mf.Names = ""
				}
			}
		}
		return mf, extra, nil
	case isELF(data):
		name := elfModuleName(base)
		img, err := ReadELFDebugInfo(bytes.NewReader(data), name)
		if err != nil {
			return ManifestFile{}, nil, fmt.Errorf("%s: %w", src, err)
		}
		dir := path.Join("elf", img.BuildID)
		mf := ManifestFile{
			Kind: KindELF, Name: name, Path: path.Join(dir, name),
			Images: []ManifestImage{{UUID: img.BuildID, Arch: img.Arch}},
		}
		var extra map[string][]byte
		if opts.DemangleCXX != nil {
			if names := cxxNames(img.data); len(names) > 0 {
				mf.Names = path.Join(dir, name+".names")
				extra = demangledNames(src, "C++", names, opts.DemangleCXX, mf.Names, warn)
				if extra == nil {
					mf.Names = ""
				}
			}
		}
		return mf, extra, nil
	case looksJSON(data):
		sm, err := ReadSourceMap(data)
		if err != nil {
			return ManifestFile{}, nil, fmt.Errorf("%s: %w", src, err)
		}
		name := sm.File
		if name == "" {
			name = strings.TrimSuffix(base, ".map")
		}
		name = baseName(name)
		return ManifestFile{Kind: KindSourceMap, Name: name, Path: path.Join("sourcemap", name+".map")}, nil, nil
	default:
		if _, err := ReadR8Mapping(bytes.NewReader(data)); err != nil {
			return ManifestFile{}, nil, fmt.Errorf("%s: %w: a debug file is a .dSYM (or its DWARF file), an unstripped .so, an R8/ProGuard mapping.txt or a JavaScript source map", src, ErrNotDebugFile)
		}
		return ManifestFile{Kind: KindMapping, Path: "mapping/mapping.txt"}, nil, nil
	}
}

// demangledNames demangles names and returns the names file to store at p
// (`<mangled>\t<demangled>` lines, sorted), or nil when nothing was
// demangled; a demangler that fails is a warning, not a refusal: frames
// then read their DWARF names.
func demangledNames(src, lang string, names []string, demangle Demangler, p string, warn func(string)) map[string][]byte {
	dm, err := demangle(names)
	if err != nil {
		warn(fmt.Sprintf("%s: %s names not demangled (%v): frames read their DWARF names", src, lang, err))
		return nil
	}
	if len(dm) == 0 {
		return nil
	}
	keys := make([]string, 0, len(dm))
	for k := range dm {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var buf bytes.Buffer
	for _, k := range keys {
		fmt.Fprintf(&buf, "%s\t%s\n", k, dm[k])
	}
	return map[string][]byte{p: buf.Bytes()}
}

// cxxNames are the C++ (Itanium-mangled) linkage names of a library's
// functions.
func cxxNames(d *dwarf.Data) []string {
	seen := map[string]bool{}
	r := d.Reader()
	for {
		e, err := r.Next()
		if err != nil || e == nil {
			break
		}
		if e.Tag != dwarf.TagSubprogram {
			continue
		}
		if n := linkageName(e); strings.HasPrefix(n, "_Z") {
			seen[n] = true
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func looksJSON(b []byte) bool {
	t := bytes.TrimLeft(b, " \t\r\n\xef\xbb\xbf")
	return len(t) > 0 && t[0] == '{'
}

// swiftNames are the Swift linkage names of a dSYM's functions.
func swiftNames(info *AppleDebugInfo) []string {
	seen := map[string]bool{}
	for _, img := range info.Images {
		r := img.data.Reader()
		for {
			e, err := r.Next()
			if err != nil || e == nil {
				break
			}
			if e.Tag != dwarf.TagSubprogram {
				continue
			}
			if n := linkageName(e); strings.HasPrefix(n, "$s") || strings.HasPrefix(n, "_$s") {
				seen[n] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func writeFileAt(dir, rel string, data []byte) error {
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, data, 0o644)
}

// CheckBuild verifies that every file a build lists is present and matches
// its checksum: what a reader of a fetched artifact runs before trusting it.
func CheckBuild(b *Build) error {
	for _, f := range b.Manifest.Files {
		fh, err := b.fsys.Open(f.Path)
		if err != nil {
			return fmt.Errorf("manifest lists %s, which is missing: %w", f.Path, err)
		}
		h := sha256.New()
		_, err = io.Copy(h, fh)
		_ = fh.Close()
		if err != nil {
			return err
		}
		if f.SHA256 != "" && hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
			return fmt.Errorf("%s does not match its manifest checksum", f.Path)
		}
	}
	return nil
}
