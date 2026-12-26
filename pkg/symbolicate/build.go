package symbolicate

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
)

// ManifestSchema is the schema of a build's manifest.json.
const ManifestSchema = "forge.dev/client-symbols/v1"

// ManifestName is the manifest's file name at the root of a build's files.
const ManifestName = "manifest.json"

// The kinds of debug file a build holds.
const (
	// KindDSYM is the DWARF file of a dSYM bundle (iOS).
	KindDSYM = "dsym"
	// KindMapping is an R8 / ProGuard mapping.txt (Android).
	KindMapping = "mapping"
	// KindSourceMap is a JavaScript source map (React Native).
	KindSourceMap = "sourcemap"
	// KindELF is an unstripped ELF library (Android NDK: libshop.so of one
	// ABI), resolving native frames by the build-id they carry.
	KindELF = "elf"
)

// Kinds is every debug file kind, in a stable order.
var Kinds = []string{KindDSYM, KindMapping, KindSourceMap, KindELF}

// Manifest lists one build's debug files: manifest.json at the root of the
// directory (self-hosted) or the artifact layer (hosted) that holds them.
type Manifest struct {
	Schema string `json:"schema"`
	// App is the forge.ClientApp's name (its service.name).
	App string `json:"app"`
	// Build is the build the files belong to: what the app reports as
	// app.build (else service.version), and what `forge obs builds` lists.
	Build string         `json:"build"`
	Files []ManifestFile `json:"files"`
}

// ManifestFile is one debug file of a build.
type ManifestFile struct {
	Kind string `json:"kind"`
	// Path is the file's path in the build's files, slash-separated.
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// Name is the binary a dSYM describes (dsym), the library an ELF file is
	// (elf: libshop.so), or the bundle file a source map is for, as the
	// stack names it (sourcemap: index.android.bundle, main.jsbundle).
	Name string `json:"name,omitempty"`
	// Images are the slices of a dSYM's DWARF file (dsym), or the one image
	// of an ELF library (elf).
	Images []ManifestImage `json:"images,omitempty"`
	// Names is the path of the file of demangled names for a dSYM (Swift)
	// or an ELF library (C++), `<mangled>\t<demangled>` lines, when the
	// upload could demangle them.
	Names string `json:"names,omitempty"`
}

// ManifestImage is one slice of a dSYM, or an ELF library.
type ManifestImage struct {
	// UUID is a dSYM slice's LC_UUID (upper case, dashed), or an ELF
	// library's GNU build-id (lowercase hex, as Android prints it).
	UUID string `json:"uuid"`
	// Arch is a dSYM slice's architecture (arm64, x86_64), or an ELF
	// library's Android ABI (arm64-v8a, armeabi-v7a, x86_64, x86).
	Arch string `json:"arch"`
}

// Validate refuses a manifest a Build could not be read from.
//
// A file of a kind this reader does not know is accepted and ignored: a
// build's frames of that kind stay unresolved, and the rest of the build
// still resolves. A newer upload (a kind added after this reader) then
// degrades to what this reader can read instead of refusing the whole
// build. Readers before forge's KindELF refuse such a manifest.
func (m Manifest) Validate() error {
	if m.Schema != ManifestSchema {
		return fmt.Errorf("manifest schema %q is not %q", m.Schema, ManifestSchema)
	}
	if m.App == "" || m.Build == "" {
		return errors.New("manifest names no app or no build")
	}
	seen := map[string]bool{}
	for _, f := range m.Files {
		if !fs.ValidPath(f.Path) || f.Path == ManifestName {
			return fmt.Errorf("manifest file path %q is not a relative slash-separated path", f.Path)
		}
		if seen[f.Path] {
			return fmt.Errorf("manifest lists %s twice", f.Path)
		}
		seen[f.Path] = true
		switch f.Kind {
		case KindDSYM:
			if len(f.Images) == 0 {
				return fmt.Errorf("manifest dsym %s lists no image", f.Path)
			}
		case KindELF:
			if len(f.Images) != 1 || f.Images[0].UUID == "" || f.Name == "" {
				return fmt.Errorf("manifest elf %s must name its library and list its one build-id", f.Path)
			}
		case "":
			return fmt.Errorf("manifest file %s has no kind", f.Path)
		}
	}
	return nil
}

// Build is one build's debug files, read lazily: a dSYM is opened the first
// time a frame of one of its UUIDs needs it, a mapping or source map the
// first time a stack of its kind does.
type Build struct {
	Manifest Manifest
	fsys     fs.FS

	mu       sync.Mutex
	readers  []io.Closer
	closed   bool
	images   map[string]*AppleImage // by UUID
	elfs     map[string]*ELFImage   // by build-id
	loaded   map[string]error       // dSYM or ELF path -> its load error
	mapping  *R8Mapping
	mapErr   error
	mapTried bool
	maps     map[string]*SourceMap // by manifest path
}

// OpenBuild reads a build's manifest from fsys.
func OpenBuild(fsys fs.FS) (*Build, error) {
	b, err := fs.ReadFile(fsys, ManifestName)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", ManifestName, err)
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", ManifestName, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &Build{
		Manifest: m, fsys: fsys, images: map[string]*AppleImage{}, elfs: map[string]*ELFImage{},
		loaded: map[string]error{}, maps: map[string]*SourceMap{},
	}, nil
}

// Result is a symbolicated stack.
type Result struct {
	Stack Stack
	// Symbolicated is true when at least one frame resolved.
	Symbolicated bool
	// Missing names the debug files the stack needed and the build does not
	// hold: what to upload for its frames to resolve.
	Missing []string
	// Type is the stack's exception type with an obfuscated class name
	// resolved (Android), else as given.
	Type string
}

// Symbolicate resolves st through the build's debug files. typ is the
// record's exception.type, resolved too when the mapping renames it.
func (b *Build) Symbolicate(st Stack, typ string) Result {
	res := Result{Stack: Stack{Format: st.Format, Types: st.Types}, Type: typ}
	missing := map[string]bool{}
	switch st.Format {
	case FormatMetricKit, FormatApple:
		for _, f := range st.Frames {
			res.Stack.Frames = append(res.Stack.Frames, b.appleFrames(f, missing)...)
		}
	case FormatJava:
		m := b.r8()
		if m == nil {
			missing["mapping.txt"] = true
		} else {
			res.Type = m.Class(typ)
			for i, t := range res.Stack.Types {
				res.Stack.Types[i] = m.Class(t)
			}
		}
		for _, f := range st.Frames {
			if m != nil {
				if fs, ok := m.retrace(f.raw); ok {
					for _, r := range fs {
						r.Cause = f.Cause
						res.Stack.Frames = append(res.Stack.Frames, r)
					}
					continue
				}
			}
			f.InApp = javaInApp(f.raw.class)
			res.Stack.Frames = append(res.Stack.Frames, f)
		}
	case FormatJS:
		for _, f := range st.Frames {
			res.Stack.Frames = append(res.Stack.Frames, b.jsFrame(f, missing))
		}
	case FormatNDK:
		for _, f := range st.Frames {
			res.Stack.Frames = append(res.Stack.Frames, b.ndkFrames(f, missing)...)
		}
	default:
		res.Stack.Frames = append(res.Stack.Frames, st.Frames...)
	}
	for _, f := range res.Stack.Frames {
		if f.Symbolicated {
			res.Symbolicated = true
			break
		}
	}
	for m := range missing {
		res.Missing = append(res.Missing, m)
	}
	sort.Strings(res.Missing)
	return res
}

func (b *Build) appleFrames(f Frame, missing map[string]bool) []Frame {
	r := f.raw
	img := b.appleImage(r.uuid, r.binary)
	unresolved := func() []Frame {
		out := f
		if r.hasOffset {
			out.Function = fmt.Sprintf("%s +0x%x", r.binary, r.offset)
		} else if r.symbol != "" {
			out.Function = fmt.Sprintf("%s + %d", r.symbol, r.symbolOffset)
		}
		return []Frame{out}
	}
	if img == nil {
		if b.appBinary(r.binary) {
			id := r.uuid
			if id == "" {
				id = "its build"
			}
			missing[fmt.Sprintf("dSYM of %s (%s)", r.binary, id)] = true
		}
		return unresolved()
	}
	off, ok := r.offset, r.hasOffset
	if !ok && r.symbol != "" {
		off, ok = img.offsetOfSymbol(r.symbol, r.symbolOffset)
	}
	if !ok {
		return unresolved()
	}
	frames := img.lookup(off, r.returnAddress)
	if len(frames) == 0 {
		return unresolved()
	}
	return frames
}

// appBinary reports whether a binary is one the build's dSYMs describe (by
// name): its frames are the app's, and a missing UUID among them is a dSYM
// the upload left out. A system library's frames are not.
func (b *Build) appBinary(name string) bool {
	for _, f := range b.Manifest.Files {
		if f.Kind == KindDSYM && f.Name == name {
			return true
		}
	}
	return false
}

// appleImage finds the image a frame belongs to: by UUID (MetricKit), else
// by binary name (text frames carry none), preferring arm64, the slice a
// device runs.
func (b *Build) appleImage(uuid, binary string) *AppleImage {
	var file *ManifestFile
	pick := ""
	for i := range b.Manifest.Files {
		f := &b.Manifest.Files[i]
		if f.Kind != KindDSYM {
			continue
		}
		for _, im := range f.Images {
			switch {
			case uuid != "" && normalizeUUID(im.UUID) == uuid:
				file, pick = f, normalizeUUID(im.UUID)
			case uuid == "" && f.Name == binary && (pick == "" || im.Arch == "arm64"):
				file, pick = f, normalizeUUID(im.UUID)
			}
		}
		if uuid != "" && file != nil {
			break
		}
	}
	if file == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if img, ok := b.images[pick]; ok {
		return img
	}
	if err, tried := b.loaded[file.Path]; tried && err != nil {
		return nil
	}
	err := b.loadDSYM(*file)
	b.loaded[file.Path] = err
	if err != nil {
		return nil
	}
	return b.images[pick]
}

func (b *Build) loadDSYM(f ManifestFile) error {
	ra, err := b.openReaderAt(f.Path)
	if err != nil {
		return err
	}
	info, err := ReadAppleDebugInfo(ra, f.Name)
	if err != nil {
		return err
	}
	var names map[string]string
	if f.Names != "" {
		names = readNames(b.fsys, f.Names)
	}
	for _, img := range info.Images {
		img.names = names
		b.images[img.UUID] = img
	}
	return nil
}

// Close releases debug-file readers, including those whose load failed.
// Call it after the symbolication pass; the build must not be used afterward.
func (b *Build) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	var errs []error
	for _, r := range b.readers {
		errs = append(errs, r.Close())
	}
	b.readers = nil
	return errors.Join(errs...)
}

// openReaderAt opens a build file for a debug/macho or debug/elf reader.
// The file stays open while the build is in use: they read sections lazily.
// A Build lives as long as one symbolication pass.
func (b *Build) openReaderAt(p string) (io.ReaderAt, error) {
	if b.closed {
		return nil, fs.ErrClosed
	}
	fh, err := b.fsys.Open(p)
	if err != nil {
		return nil, err
	}
	if ra, ok := fh.(io.ReaderAt); ok {
		b.readers = append(b.readers, fh)
		return ra, nil
	}
	data, err := io.ReadAll(fh)
	_ = fh.Close()
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}

// ndkFrames resolves one Android native frame through the build's ELF
// library of its build-id (by name only when the frame carries none). A
// frame of the app's own library (under /data/app, or in its APK) that no
// uploaded library resolves names what to upload; a system library's
// frame (/system, /apex) is left as reported.
func (b *Build) ndkFrames(f Frame, missing map[string]bool) []Frame {
	r := f.raw
	img := b.elfImage(r.uuid, r.binary, abiOfPath(r.file))
	if img == nil {
		if ndkAppLibrary(r.file) || b.elfLibrary(r.binary) {
			id := r.uuid
			if id == "" {
				id = "its build"
			}
			missing[fmt.Sprintf("unstripped %s (BuildId %s)", r.binary, id)] = true
		}
		return []Frame{f}
	}
	frames := img.frames(r.offset)
	if len(frames) == 0 {
		return []Frame{f}
	}
	return frames
}

// elfLibrary reports whether the build holds an ELF library of that name.
func (b *Build) elfLibrary(name string) bool {
	for _, f := range b.Manifest.Files {
		if f.Kind == KindELF && f.Name == name {
			return true
		}
	}
	return false
}

// elfImage finds the library a native frame belongs to: by build-id, else
// (a frame that names none, from an Android before 10) by name, preferring
// the ABI the frame's path places it in, then arm64-v8a.
func (b *Build) elfImage(buildID, name, abi string) *ELFImage {
	var file *ManifestFile
	rank := 0
	for i := range b.Manifest.Files {
		f := &b.Manifest.Files[i]
		if f.Kind != KindELF || len(f.Images) != 1 {
			continue
		}
		im := f.Images[0]
		if buildID != "" {
			if strings.EqualFold(im.UUID, buildID) {
				file = f
				break
			}
			continue
		}
		if f.Name != name {
			continue
		}
		r := 1
		switch im.Arch {
		case abi:
			r = 3
		case "arm64-v8a":
			r = 2
		}
		if r > rank {
			file, rank = f, r
		}
	}
	if file == nil {
		return nil
	}
	id := strings.ToLower(file.Images[0].UUID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if img, ok := b.elfs[id]; ok {
		return img
	}
	if err, tried := b.loaded[file.Path]; tried && err != nil {
		return nil
	}
	img, err := b.loadELF(*file)
	b.loaded[file.Path] = err
	if err != nil {
		return nil
	}
	b.elfs[id] = img
	return img
}

func (b *Build) loadELF(f ManifestFile) (*ELFImage, error) {
	ra, err := b.openReaderAt(f.Path)
	if err != nil {
		return nil, err
	}
	img, err := ReadELFDebugInfo(ra, f.Name)
	if err != nil {
		return nil, err
	}
	if f.Names != "" {
		img.names = readNames(b.fsys, f.Names)
	}
	return img, nil
}

// readNames reads a `<mangled>\t<demangled>` file; a missing or bad one is
// no names.
func readNames(fsys fs.FS, p string) map[string]string {
	fh, err := fsys.Open(p)
	if err != nil {
		return nil
	}
	defer fh.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(fh)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "\t"); ok {
			out[k] = v
		}
	}
	return out
}

func (b *Build) r8() *R8Mapping {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.mapTried {
		return b.mapping
	}
	b.mapTried = true
	for _, f := range b.Manifest.Files {
		if f.Kind != KindMapping {
			continue
		}
		fh, err := b.fsys.Open(f.Path)
		if err != nil {
			b.mapErr = err
			return nil
		}
		b.mapping, b.mapErr = ReadR8Mapping(fh)
		_ = fh.Close()
		return b.mapping
	}
	return nil
}

func (b *Build) jsFrame(f Frame, missing map[string]bool) Frame {
	r := f.raw
	f.InApp = false
	if r.native {
		return f
	}
	sm, name := b.sourceMap(baseName(r.file))
	if sm == nil {
		if name == "" {
			name = baseName(r.file)
		}
		missing["source map of "+name] = true
		return f
	}
	line, col := r.line-1, r.column-1
	if r.hermesOffset {
		// A Hermes bytecode offset is 0-based, and so is a composed map's
		// column for it.
		col = r.column
	}
	src, sl, sc, fn, fromSource, ok := sm.resolve(line, col)
	if !ok {
		return f
	}
	if fn == "" && !fromSource {
		// No source to read the function from and no name at the position:
		// the engine's name for it is all there is.
		fn = r.method
	}
	src = normalizeSource(src)
	display := fn
	if display == "" {
		// Top-level code: no enclosing function. The engine's name for it
		// (`Object.<anonymous>`, `global`) varies by engine, so it is shown,
		// never keyed.
		display = r.method
	}
	out := Frame{Module: f.Module, Function: display, File: src, Line: sl, Column: sc, Symbolicated: true, InApp: jsInApp(src), raw: r}
	out.key = path.Base(src) + "#" + fn
	return out
}

// sourceMap finds the map for a bundle file: the one uploaded for that name,
// else the build's only one. name is the bundle the frame named, for the
// missing list.
func (b *Build) sourceMap(bundle string) (*SourceMap, string) {
	var only *ManifestFile
	count := 0
	var match *ManifestFile
	for i := range b.Manifest.Files {
		f := &b.Manifest.Files[i]
		if f.Kind != KindSourceMap {
			continue
		}
		count++
		only = f
		if f.Name == bundle {
			match = f
		}
	}
	if match == nil && count == 1 {
		match = only
	}
	if match == nil {
		return nil, bundle
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if sm, ok := b.maps[match.Path]; ok {
		return sm, bundle
	}
	data, err := fs.ReadFile(b.fsys, match.Path)
	var sm *SourceMap
	if err == nil {
		sm, _ = ReadSourceMap(data)
	}
	b.maps[match.Path] = sm
	return sm, bundle
}
