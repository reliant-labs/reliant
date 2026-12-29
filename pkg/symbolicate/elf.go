package symbolicate

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ELFImage is an unstripped ELF shared library (an Android NDK .so) of one
// ABI: its DWARF, keyed by the GNU build-id the linker stamped on it, which
// every frame of a native crash on Android names (`(BuildId: …)`). Stripping
// keeps the note, so the stripped library an app ships and the unstripped one
// its build left behind carry the same id.
type ELFImage struct {
	// BuildID is the GNU build-id, lowercase hex, as Android prints it.
	BuildID string `json:"build_id"`
	// Arch is the Android ABI: arm64-v8a, armeabi-v7a, x86_64, x86, riscv64.
	Arch   string `json:"arch"`
	Binary string `json:"binary"`

	dwarfSymbols
}

// errNoDWARF is wrapped by the refusal of a library that holds no DWARF (a
// stripped one): a directory upload skips such a library, which a named
// file is refused for.
var errNoDWARF = errors.New("holds no DWARF")

// ReadELFDebugInfo reads an unstripped ELF library (or the debug file of
// one: AGP's `.so.dbg`, objcopy --only-keep-debug output). binary names it
// (libshop.so). A file that is no ELF, carries no build-id or holds no
// DWARF is refused with ErrNotDebugFile.
func ReadELFDebugInfo(r io.ReaderAt, binary string) (*ELFImage, error) {
	f, err := elf.NewFile(r)
	if err != nil {
		return nil, fmt.Errorf("%w: %s is not an ELF file", ErrNotDebugFile, binary)
	}
	id := elfBuildID(f)
	if id == "" {
		return nil, fmt.Errorf("%w: %s carries no GNU build-id (.note.gnu.build-id), which is what a native crash names it by: link with -Wl,--build-id (the NDK's default)", ErrNotDebugFile, binary)
	}
	arch := androidABI(f.Machine)
	if f.Section(".debug_info") == nil && f.Section(".zdebug_info") == nil {
		return nil, fmt.Errorf("%w: %s (%s, BuildId %s) %w: it is stripped. File the unstripped library: Gradle keeps it in app/build/intermediates/merged_native_libs/<variant>/ (out/lib/<abi>/), ndk-build in obj/local/<abi>/",
			ErrNotDebugFile, binary, arch, id, errNoDWARF)
	}
	data, err := f.DWARF()
	if err != nil {
		return nil, fmt.Errorf("%w: %s (%s, BuildId %s): reading its DWARF: %v", ErrNotDebugFile, binary, arch, id, err)
	}
	return &ELFImage{BuildID: id, Arch: arch, Binary: binary, dwarfSymbols: newDWARFSymbols(data, binary, elfInApp)}, nil
}

// ntGNUBuildID is the note type of a GNU build-id.
const ntGNUBuildID = 3

// elfBuildID is the file's GNU build-id in lowercase hex: from the
// .note.gnu.build-id section, else from any note the program headers map.
func elfBuildID(f *elf.File) string {
	if s := f.Section(".note.gnu.build-id"); s != nil {
		if b, err := s.Data(); err == nil {
			if id := noteBuildID(b, f.ByteOrder); id != "" {
				return id
			}
		}
	}
	for _, p := range f.Progs {
		if p.Type != elf.PT_NOTE {
			continue
		}
		b, err := io.ReadAll(p.Open())
		if err != nil {
			continue
		}
		if id := noteBuildID(b, f.ByteOrder); id != "" {
			return id
		}
	}
	return ""
}

// noteBuildID finds the NT_GNU_BUILD_ID note among the notes in b.
func noteBuildID(b []byte, order binary.ByteOrder) string {
	align := func(n uint32) uint32 { return (n + 3) &^ 3 }
	for len(b) >= 12 {
		namesz, descsz, typ := order.Uint32(b[0:4]), order.Uint32(b[4:8]), order.Uint32(b[8:12])
		b = b[12:]
		if uint64(align(namesz))+uint64(align(descsz)) > uint64(len(b)) {
			return ""
		}
		name := b[:namesz]
		desc := b[align(namesz) : align(namesz)+descsz]
		b = b[align(namesz)+align(descsz):]
		if typ == ntGNUBuildID && string(bytes.TrimRight(name, "\x00")) == "GNU" && len(desc) > 0 {
			return hex.EncodeToString(desc)
		}
	}
	return ""
}

// androidABI names a machine the way an Android build does.
func androidABI(m elf.Machine) string {
	switch m {
	case elf.EM_AARCH64:
		return "arm64-v8a"
	case elf.EM_ARM:
		return "armeabi-v7a"
	case elf.EM_X86_64:
		return "x86_64"
	case elf.EM_386:
		return "x86"
	case elf.EM_RISCV:
		return "riscv64"
	}
	return strings.ToLower(strings.TrimPrefix(m.String(), "EM_"))
}

// abiDirs are the directory names an APK's native libraries live under for
// each ABI (lib/arm64/ once installed, lib/arm64-v8a/ in the APK).
var abiDirs = map[string]string{
	"arm64": "arm64-v8a", "arm64-v8a": "arm64-v8a",
	"arm": "armeabi-v7a", "armeabi-v7a": "armeabi-v7a",
	"x86_64": "x86_64", "x86": "x86", "riscv64": "riscv64",
}

// abiOfPath is the ABI a device path places a library in
// (/data/app/…/lib/arm64/libshop.so: arm64-v8a), or "".
func abiOfPath(p string) string {
	p = strings.ReplaceAll(p, "!", "/")
	parts := strings.Split(p, "/")
	for i := len(parts) - 2; i >= 1; i-- {
		if parts[i-1] == "lib" {
			if abi, ok := abiDirs[parts[i]]; ok {
				return abi
			}
		}
	}
	return ""
}

// elfInApp reports whether a resolved native frame is the app's own code:
// not the NDK's (libc++ and bionic headers the compiler inlined into it).
func elfInApp(file string, _ dieName) bool {
	if file == "" {
		return false
	}
	f := strings.ReplaceAll(file, `\`, "/")
	for _, ndk := range []string{"/toolchains/llvm/prebuilt/", "/sysroot/usr/include/", "/sources/cxx-stl/", "/sources/android/"} {
		if strings.Contains(f, ndk) {
			return false
		}
	}
	return true
}

// ndkAppLibrary reports whether a device path is an app's own library
// (installed under /data/app, or loaded from its APK) rather than the
// system's (/system, /apex, /vendor): a frame of one the build cannot
// resolve names a library the upload left out.
func ndkAppLibrary(p string) bool {
	return strings.HasPrefix(p, "/data/") || strings.Contains(p, ".apk")
}

// isELF reports whether b starts like an ELF file.
func isELF(b []byte) bool {
	return len(b) >= 4 && bytes.Equal(b[:4], []byte(elf.ELFMAG))
}

// elfModuleName is a library's name as a crash names it: AGP's debug file
// libshop.so.dbg describes libshop.so.
func elfModuleName(base string) string {
	return strings.TrimSuffix(base, ".dbg")
}
