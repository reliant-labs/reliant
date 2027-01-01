package symbolicate

import (
	"bytes"
	"debug/macho"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrNotDebugFile is wrapped by every refusal of a file that is not the
// debug file it was offered as.
var ErrNotDebugFile = errors.New("not a debug file")

// AppleImage is one architecture slice of a dSYM's DWARF file: the debug
// information of one binary (the app, a framework, an extension) of one
// build, keyed by the UUID the linker stamped on it.
type AppleImage struct {
	UUID   string `json:"uuid"`
	Arch   string `json:"arch"`
	Binary string `json:"binary"`

	textVMAddr uint64
	// symbols are the symbol table's defined symbols by name: what a
	// callStackSymbols frame names when it printed `symbol + offset`.
	symbols map[string]uint64

	dwarfSymbols
}

// AppleDebugInfo is what ReadAppleDebugInfo found in a file: its slices.
type AppleDebugInfo struct {
	Images []*AppleImage
}

// ReadAppleDebugInfo reads a Mach-O file holding DWARF (a dSYM's
// Contents/Resources/DWARF/<binary>, thin or universal). binary names the
// images (the file's base name). A file that is no Mach-O, or a slice with
// no UUID or no DWARF, is refused with ErrNotDebugFile.
func ReadAppleDebugInfo(r io.ReaderAt, binary string) (*AppleDebugInfo, error) {
	var files []*macho.File
	if fat, err := macho.NewFatFile(r); err == nil {
		for _, a := range fat.Arches {
			files = append(files, a.File)
		}
	} else if f, err := macho.NewFile(r); err == nil {
		files = append(files, f)
	} else {
		return nil, fmt.Errorf("%w: %s is not a Mach-O file", ErrNotDebugFile, binary)
	}
	info := &AppleDebugInfo{}
	for _, f := range files {
		img, err := newAppleImage(f, binary)
		if err != nil {
			return nil, err
		}
		info.Images = append(info.Images, img)
	}
	return info, nil
}

func newAppleImage(f *macho.File, binary string) (*AppleImage, error) {
	uuid := machoUUID(f)
	if uuid == "" {
		return nil, fmt.Errorf("%w: %s (%s) carries no LC_UUID", ErrNotDebugFile, binary, archName(f.Cpu, f.SubCpu))
	}
	data, err := f.DWARF()
	if err != nil {
		return nil, fmt.Errorf("%w: %s (%s, %s) holds no DWARF: %v", ErrNotDebugFile, binary, archName(f.Cpu, f.SubCpu), uuid, err)
	}
	img := &AppleImage{
		UUID: uuid, Arch: archName(f.Cpu, f.SubCpu), Binary: binary, symbols: map[string]uint64{},
		dwarfSymbols: newDWARFSymbols(data, binary, appleInApp),
	}
	if seg := f.Segment("__TEXT"); seg != nil {
		img.textVMAddr = seg.Addr
	}
	if f.Symtab != nil {
		for _, s := range f.Symtab.Syms {
			// N_STAB entries are debugger notes, not symbols.
			if s.Type&0xe0 != 0 || s.Value == 0 {
				continue
			}
			if _, dup := img.symbols[s.Name]; !dup {
				img.symbols[s.Name] = s.Value
			}
		}
	}
	return img, nil
}

// lcUUID is the load command that carries the image's UUID.
const lcUUID macho.LoadCmd = 0x1b

func machoUUID(f *macho.File) string {
	for _, l := range f.Loads {
		raw := l.Raw()
		if len(raw) < 24 {
			continue
		}
		if macho.LoadCmd(f.ByteOrder.Uint32(raw[0:4])) != lcUUID {
			continue
		}
		u := raw[8:24]
		return fmt.Sprintf("%X-%X-%X-%X-%X", u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
	}
	return ""
}

// archName spells a CPU the way Apple's tools do.
func archName(cpu macho.Cpu, sub uint32) string {
	switch cpu {
	case macho.CpuArm64:
		if sub&0xff == 2 {
			return "arm64e"
		}
		return "arm64"
	case macho.CpuAmd64:
		return "x86_64"
	case macho.CpuArm:
		return "armv7"
	case macho.Cpu386:
		return "i386"
	}
	return strings.ToLower(cpu.String())
}

// offsetOfSymbol is the image offset of symbol+off, for a callStackSymbols
// frame. ok is false when the symbol is not in the image's symbol table.
func (img *AppleImage) offsetOfSymbol(symbol string, off uint64) (uint64, bool) {
	for _, name := range []string{symbol, "_" + symbol} {
		if v, ok := img.symbols[name]; ok && v >= img.textVMAddr {
			return v - img.textVMAddr + off, true
		}
	}
	// A stripped app's frames print the Mach-O header, the image base.
	switch symbol {
	case "_mh_execute_header", "__mh_execute_header", "_mh_dylib_header", "__mh_dylib_header":
		return off, true
	}
	return 0, false
}

// lookup resolves an image offset to its frames, innermost (the inlined
// callee that holds the address) first. caller is true for every frame but
// the stack's top one: its address is a return address, the instruction
// after the call, so the call itself is the byte before it.
func (img *AppleImage) lookup(offset uint64, caller bool) []Frame {
	pc := img.textVMAddr + offset
	if caller && pc > 0 {
		pc--
	}
	return img.frames(pc)
}

// appleInApp reports whether a resolved frame is the app's own code: not a
// compiler-generated thunk and not the Swift standard library's code the
// compiler inlined into the app.
func appleInApp(file string, n dieName) bool {
	if file == "" || strings.HasSuffix(file, "<compiler-generated>") {
		return false
	}
	for _, p := range []string{"$ss", "$sS", "_$ss", "_$sS"} {
		if strings.HasPrefix(n.linkage, p) {
			return false
		}
	}
	return true
}

// isMachO reports whether b starts like a Mach-O file, thin or universal.
func isMachO(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	for _, magic := range [][]byte{
		{0xfe, 0xed, 0xfa, 0xce}, {0xce, 0xfa, 0xed, 0xfe}, // 32-bit
		{0xfe, 0xed, 0xfa, 0xcf}, {0xcf, 0xfa, 0xed, 0xfe}, // 64-bit
		{0xca, 0xfe, 0xba, 0xbe}, // universal
	} {
		if bytes.Equal(b[:4], magic) {
			return true
		}
	}
	return false
}
