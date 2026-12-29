package symbolicate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The Android native fixtures (testdata/ndk, made as testdata/gen/README.md
// says): libshop.so is gen/ndk/shop.cpp built by NDK r27c's clang for
// arm64-v8a at -O2 -g (DWARF 4, the NDK's default), dwarf5/libshop.so the
// same at -gdwarf-5, stripped/libshop.so the first after llvm-strip
// --strip-unneeded (what an APK ships). abort.txt and trap.txt are
// backtraces in debuggerd's format over libshop.so's addresses, and
// *_ndk_stack.txt is what the NDK's own ndk-stack (llvm-symbolizer)
// printed for them.

const (
	ndkBuildID  = "1850b0778210b68fcbd0252072842e50e0d66b3a"
	ndkBuildID5 = "07d3fea69f4a4c6b7c4c84ccbb0a5574bad1774d"
)

// ndkStackFrames reads ndk-stack's output: per `#NN` frame, the
// function / file:line:column pairs it printed, innermost first; a frame it
// printed none for is one it could not resolve (the system's).
func ndkStackFrames(t *testing.T, p string) [][]wantNDKFrame {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	header := regexp.MustCompile(`^#\d+ 0x`)
	pos := regexp.MustCompile(`^(.+):(\d+):(\d+)$`)
	var out [][]wantNDKFrame
	var fn string
	for _, line := range strings.Split(string(b), "\n") {
		if header.MatchString(line) {
			out = append(out, nil)
			continue
		}
		s := strings.TrimSpace(line)
		if len(out) == 0 || s == "" || !strings.HasPrefix(line, " ") {
			continue
		}
		if m := pos.FindStringSubmatch(s); m != nil && fn != "" {
			ln, _ := strconv.Atoi(m[2])
			col, _ := strconv.Atoi(m[3])
			out[len(out)-1] = append(out[len(out)-1], wantNDKFrame{fn: fn, file: m[1], line: ln, column: col})
			fn = ""
			continue
		}
		fn = s
	}
	return out
}

type wantNDKFrame struct {
	fn, file     string
	line, column int
}

// checkNDKFrames compares resolved frames to ndk-stack's, frame by frame:
// each ndk-stack frame's chain is that many frames, the outermost not
// inlined. name maps ndk-stack's function to the one expected.
func checkNDKFrames(t *testing.T, got []Frame, want [][]wantNDKFrame, name func(string) string) {
	t.Helper()
	i := 0
	for n, chain := range want {
		if len(chain) == 0 {
			if i >= len(got) || got[i].Symbolicated {
				t.Fatalf("ndk-stack frame %d is unresolved; got\n%s", n, dumpFrames(got))
			}
			i++
			continue
		}
		for k, w := range chain {
			if i >= len(got) {
				t.Fatalf("ran out of frames at ndk-stack frame %d:\n%s", n, dumpFrames(got))
			}
			g := got[i]
			inlined := k < len(chain)-1
			if !g.Symbolicated || g.Function != name(w.fn) || g.File != w.file || g.Line != w.line || g.Column != w.column || g.Inlined != inlined {
				t.Errorf("frame %d (ndk-stack #%d) = %s %s:%d:%d inlined=%v, want %s %s:%d:%d inlined=%v\n%s",
					i, n, g.Function, g.File, g.Line, g.Column, g.Inlined, name(w.fn), w.file, w.line, w.column, inlined, dumpFrames(got))
			}
			i++
		}
	}
	if i != len(got) {
		t.Errorf("got %d frames, ndk-stack %d:\n%s", len(got), i, dumpFrames(got))
	}
}

// withoutParams is a demangled name without its parameter list: what the
// DWARF names a function when no demangler ran at upload.
func withoutParams(s string) string {
	if i := strings.Index(s, "("); i > 0 {
		return s[:i]
	}
	return s
}

func readStack(t *testing.T, p string, from, to string) Stack {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if from != "" {
		text = strings.ReplaceAll(text, from, to)
	}
	st, ok := ParseStack(text)
	if !ok || st.Format != FormatNDK {
		t.Fatalf("ParseStack(%s) = %+v, %v", p, st, ok)
	}
	return st
}

// TestNDKTombstone resolves debuggerd backtraces through the unstripped
// library to what ndk-stack printed for them: an abort called from a
// function inlined into its caller (frame #01, whose pc debuggerd already
// moved back onto the call), callers, a trap in an inlined function (frame
// #00, the faulting instruction), and the system's frames left as reported.
// DWARF 4 and DWARF 5 builds of the same code resolve alike.
func TestNDKTombstone(t *testing.T) {
	for _, lib := range []struct{ name, path, buildID string }{
		{"dwarf4", "testdata/ndk/libshop.so", ndkBuildID},
		{"dwarf5", "testdata/ndk/dwarf5/libshop.so", ndkBuildID5},
	} {
		t.Run(lib.name, func(t *testing.T) {
			b := assembleBuild(t, AssembleOptions{}, lib.path)
			for _, fx := range []string{"abort", "trap"} {
				st := readStack(t, filepath.Join("testdata", "ndk", fx+".txt"), ndkBuildID, lib.buildID)
				res := b.Symbolicate(st, "SIGABRT")
				if !res.Symbolicated || len(res.Missing) != 0 {
					t.Fatalf("%s: Symbolicated=%v Missing=%v", fx, res.Symbolicated, res.Missing)
				}
				checkNDKFrames(t, res.Stack.Frames, ndkStackFrames(t, filepath.Join("testdata", "ndk", fx+"_ndk_stack.txt")), withoutParams)
			}
		})
	}
	b := assembleBuild(t, AssembleOptions{}, "testdata/ndk/libshop.so")
	res := b.Symbolicate(readStack(t, "testdata/ndk/abort.txt", "", ""), "SIGABRT")
	if f := res.Stack.Frames[0]; f.Function != "abort+164" || f.Module != "libc.so" || f.InApp {
		t.Errorf("libc frame = %+v", f)
	}
	if got := strings.Join(FrameKeys(res.Stack.Frames), ","); got != "shop.cpp#shop::Cart::total,shop.cpp#shop::checkout,shop.cpp#shop::Store::buy,shop.cpp#Java_com_example_shop_Cart_checkout" {
		t.Errorf("FrameKeys = %s", got)
	}
}

// ndkMangled are the C++ linkage names of libshop.so, demangled as
// llvm-cxxfilt prints them.
var ndkMangled = map[string]string{
	"_ZN4shop4Cart5totalEPKS0_i":     "shop::Cart::total(shop::Cart const*, int)",
	"_ZN4shop8checkoutEPKNS_4CartEi": "shop::checkout(shop::Cart const*, int)",
	"_ZN4shop5Store3buyEi":           "shop::Store::buy(int)",
	"_ZN4shop6Ledger4postEi":         "shop::Ledger::post(int)",
}

// TestNDKDemangledNames shows the names the upload demangled, exactly as
// ndk-stack prints them, while the grouping keys stay the bare DWARF names.
func TestNDKDemangledNames(t *testing.T) {
	var asked []string
	demangle := func(names []string) (map[string]string, error) {
		asked = names
		out := map[string]string{}
		for _, n := range names {
			if d, ok := ndkMangled[n]; ok {
				out[n] = d
			}
		}
		return out, nil
	}
	b := assembleBuild(t, AssembleOptions{DemangleCXX: demangle, Demangle: func([]string) (map[string]string, error) {
		return nil, errors.New("a Swift demangler must not see an ELF library")
	}}, "testdata/ndk/libshop.so")
	if len(asked) != len(ndkMangled) {
		t.Errorf("DemangleCXX asked for %v", asked)
	}
	if f := b.Manifest.Files[0]; f.Names != "elf/"+ndkBuildID+"/libshop.so.names" {
		t.Errorf("manifest file = %+v", f)
	}
	res := b.Symbolicate(readStack(t, "testdata/ndk/abort.txt", "", ""), "SIGABRT")
	checkNDKFrames(t, res.Stack.Frames, ndkStackFrames(t, "testdata/ndk/abort_ndk_stack.txt"), func(s string) string { return s })
	if got := strings.Join(FrameKeys(res.Stack.Frames), ","); !strings.HasPrefix(got, "shop.cpp#shop::Cart::total,shop.cpp#shop::checkout,") {
		t.Errorf("FrameKeys = %s", got)
	}
}

// TestCxxFiltLive demangles with the real llvm-cxxfilt or c++filt where one
// is installed, and reads the names ndk-stack prints.
func TestCxxFiltLive(t *testing.T) {
	if testing.Short() {
		t.Skip("execs llvm-cxxfilt / c++filt; runs in task test")
	}
	_, e1 := exec.LookPath("llvm-cxxfilt")
	_, e2 := exec.LookPath("c++filt")
	if e1 != nil && e2 != nil {
		t.Skip("no llvm-cxxfilt or c++filt")
	}
	b := assembleBuild(t, AssembleOptions{DemangleCXX: CxxFilt()}, "testdata/ndk/libshop.so")
	res := b.Symbolicate(readStack(t, "testdata/ndk/abort.txt", "", ""), "SIGABRT")
	checkNDKFrames(t, res.Stack.Frames, ndkStackFrames(t, "testdata/ndk/abort_ndk_stack.txt"), func(s string) string { return s })
}

// TestNDKMissingLibrary names the library to upload when the app's frames
// carry a build-id no uploaded library has, even one of the same name (a
// library of another build never resolves them), and has no csfp1.
func TestNDKMissingLibrary(t *testing.T) {
	b := assembleBuild(t, AssembleOptions{}, "testdata/ndk/dwarf5/libshop.so")
	res := b.Symbolicate(readStack(t, "testdata/ndk/abort.txt", "", ""), "SIGABRT")
	if res.Symbolicated {
		t.Fatalf("another build's library resolved the frames:\n%s", dumpFrames(res.Stack.Frames))
	}
	if got := strings.Join(res.Missing, ";"); got != "unstripped libshop.so (BuildId "+ndkBuildID+")" {
		t.Errorf("Missing = %q", got)
	}
	if f := res.Stack.Frames[1]; f.Function != "libshop.so +0x17d0" || f.Module != "libshop.so" {
		t.Errorf("unresolved frame = %+v", f)
	}
	if _, ok := Fingerprint("shop-android", "SIGABRT", res.Stack.Frames); ok {
		t.Error("an unresolved stack must have no csfp1 fingerprint")
	}
}

// TestNDKParse reads the shapes a native frame takes: a logcat line's
// prefix, an older Android's frame with no build-id (resolved by the
// library's name and the ABI its path names), a library loaded from inside
// the APK, a demangled function holding parentheses, and a frame of no file.
func TestNDKParse(t *testing.T) {
	text := `12-15 10:11:12.123  8123  8123 F DEBUG   :       #00 pc 0000000000001800  /data/app/com.example.shop-1/lib/arm64/libshop.so (Java_com_example_shop_Ledger_post+16)
      #01 pc 00000000000017e0  /data/app/~~a==/com.example.shop-b==/base.apk!lib/arm64-v8a/libshop.so (offset 0x2b4000) (shop::Store::buy(int)+28) (BuildId: 1850B0778210B68FCBD0252072842E50E0D66B3A)
      #02 pc 00000000002f1a20  [anon:dalvik-jit-code-cache]
      #03 pc 0000000000355830  /apex/com.android.art/lib64/libart.so (art::ArtMethod::Invoke(art::Thread*, unsigned int*, unsigned int, art::JValue*, char const*)+460) (BuildId: 2b5f)`
	st, ok := ParseStack(text)
	if !ok || st.Format != FormatNDK || len(st.Frames) != 4 {
		t.Fatalf("ParseStack = %+v, %v", st, ok)
	}
	want := []struct {
		module, fn, buildID, file string
		pc                        uint64
	}{
		{"libshop.so", "Java_com_example_shop_Ledger_post+16", "", "/data/app/com.example.shop-1/lib/arm64/libshop.so", 0x1800},
		{"libshop.so", "shop::Store::buy(int)+28", ndkBuildID, "/data/app/~~a==/com.example.shop-b==/base.apk!lib/arm64-v8a/libshop.so", 0x17e0},
		{"[anon:dalvik-jit-code-cache]", "[anon:dalvik-jit-code-cache] +0x2f1a20", "", "[anon:dalvik-jit-code-cache]", 0x2f1a20},
		{"libart.so", "art::ArtMethod::Invoke(art::Thread*, unsigned int*, unsigned int, art::JValue*, char const*)+460", "2b5f", "/apex/com.android.art/lib64/libart.so", 0x355830},
	}
	for i, w := range want {
		f := st.Frames[i]
		if f.Module != w.module || f.Function != w.fn || f.raw.uuid != w.buildID || f.raw.file != w.file || f.raw.offset != w.pc {
			t.Errorf("frame %d = module %q fn %q id %q file %q pc %#x, want %+v", i, f.Module, f.Function, f.raw.uuid, f.raw.file, f.raw.offset, w)
		}
	}
	if abi := abiOfPath(st.Frames[1].raw.file); abi != "arm64-v8a" {
		t.Errorf("abiOfPath = %q", abi)
	}
	b := assembleBuild(t, AssembleOptions{}, "testdata/ndk/libshop.so")
	res := b.Symbolicate(st, "SIGTRAP")
	// No build-id: resolved by name. The APK's library: by its build-id,
	// whatever its case.
	checkFrames(t, res.Stack.Frames, []wantFrame{
		{"shop::Ledger::post", "shop.cpp", 36, true},
		{"Java_com_example_shop_Ledger_post", "shop.cpp", 48, false},
		{"Java_com_example_shop_Cart_checkout", "shop.cpp", 44, false},
	})
	if len(res.Missing) != 0 {
		t.Errorf("Missing = %v", res.Missing)
	}
}

// TestNDKFingerprint freezes the csfp1 of a native crash: it groups by the
// crash site (the file and function of its first in-app frames), the same
// for two builds of one code.
func TestNDKFingerprint(t *testing.T) {
	fp := func(lib, buildID string) string {
		b := assembleBuild(t, AssembleOptions{}, lib)
		res := b.Symbolicate(readStack(t, "testdata/ndk/abort.txt", ndkBuildID, buildID), "SIGABRT")
		f, ok := Fingerprint("shop-android", "SIGABRT", res.Stack.Frames)
		if !ok {
			t.Fatalf("no fingerprint:\n%s", dumpFrames(res.Stack.Frames))
		}
		return f
	}
	a, b := fp("testdata/ndk/libshop.so", ndkBuildID), fp("testdata/ndk/dwarf5/libshop.so", ndkBuildID5)
	if a != b {
		t.Errorf("two builds of one crash site group apart: %s != %s", a, b)
	}
	// Frozen: a change to the algorithm re-keys every symbolicated issue.
	if a != "4bd3b01744e9b508" {
		t.Errorf("csfp1 changed: %s", a)
	}
	trapBuild := assembleBuild(t, AssembleOptions{}, "testdata/ndk/libshop.so")
	trap := trapBuild.Symbolicate(readStack(t, "testdata/ndk/trap.txt", "", ""), "SIGABRT")
	if c, _ := Fingerprint("shop-android", "SIGABRT", trap.Stack.Frames); c == a {
		t.Errorf("two crash sites share fingerprint %s", a)
	}
}

// TestAssembleELF files an unstripped library by its build-id, refuses a
// stripped one named on its own, and skips one a directory holds beside
// unstripped ones (Gradle's merged_native_libs holds the NDK's
// libc++_shared.so, which carries no DWARF).
func TestAssembleELF(t *testing.T) {
	b := assembleBuild(t, AssembleOptions{}, "testdata/ndk/libshop.so")
	f := b.Manifest.Files[0]
	if f.Kind != KindELF || f.Name != "libshop.so" || f.Path != "elf/"+ndkBuildID+"/libshop.so" ||
		len(f.Images) != 1 || f.Images[0].UUID != ndkBuildID || f.Images[0].Arch != "arm64-v8a" {
		t.Fatalf("manifest file = %+v", f)
	}

	_, err := Assemble(filepath.Join(t.TempDir(), "b"), "app", "1", []string{"testdata/ndk/stripped/libshop.so"}, AssembleOptions{})
	if !errors.Is(err, ErrNotDebugFile) || !strings.Contains(err.Error(), "stripped") {
		t.Fatalf("Assemble(stripped) = %v, want a stripped-library refusal", err)
	}

	// merged_native_libs/release/out/lib/<abi>/: two ABIs' unstripped
	// libraries (stood in for by the two builds) and a stripped one.
	lib := filepath.Join(t.TempDir(), "out", "lib")
	copyFile(t, "testdata/ndk/libshop.so", filepath.Join(lib, "arm64-v8a", "libshop.so"))
	copyFile(t, "testdata/ndk/dwarf5/libshop.so", filepath.Join(lib, "x86_64", "libshop.so"))
	copyFile(t, "testdata/ndk/stripped/libshop.so", filepath.Join(lib, "arm64-v8a", "libc++_shared.so"))
	var warnings []string
	m, err := Assemble(filepath.Join(t.TempDir(), "b"), "app", "1", []string{filepath.Dir(lib)}, AssembleOptions{Warn: func(s string) { warnings = append(warnings, s) }})
	if err != nil {
		t.Fatalf("Assemble(dir): %v", err)
	}
	if len(m.Files) != 2 || len(warnings) != 1 || !strings.Contains(warnings[0], "libc++_shared.so") {
		t.Fatalf("manifest = %+v\nwarnings = %v", m, warnings)
	}

	only := filepath.Join(t.TempDir(), "lib")
	copyFile(t, "testdata/ndk/stripped/libshop.so", filepath.Join(only, "libshop.so"))
	if _, err := Assemble(filepath.Join(t.TempDir(), "b"), "app", "1", []string{only}, AssembleOptions{}); !errors.Is(err, ErrNotDebugFile) {
		t.Fatalf("Assemble(only stripped) = %v, want ErrNotDebugFile", err)
	}
}

// TestManifestToleratesUnknownKinds reads a build whose manifest lists a
// file of a kind this reader does not know (an upload by a newer forge):
// that file is ignored and the rest of the build resolves.
func TestManifestToleratesUnknownKinds(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "build")
	m, err := Assemble(dir, "shop", "412", []string{"testdata/ndk/libshop.so"}, AssembleOptions{})
	if err != nil {
		t.Fatal(err)
	}
	m.Files = append(m.Files, ManifestFile{Kind: "pdb", Path: "pdb/shop.pdb"})
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), data, 0o644); err != nil {
		t.Fatal(err)
	}
	b, err := OpenBuild(os.DirFS(dir))
	if err != nil {
		t.Fatalf("OpenBuild refused a manifest with an unknown kind: %v", err)
	}
	closeBuild(t, b)
	if res := b.Symbolicate(readStack(t, "testdata/ndk/trap.txt", "", ""), "SIGTRAP"); !res.Symbolicated {
		t.Error("the known files of the build no longer resolve")
	}
	m.Files[1].Kind = ""
	if err := m.Validate(); err == nil {
		t.Error("a file with no kind was accepted")
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o644); err != nil {
		t.Fatal(fmt.Errorf("copy %s: %w", from, err))
	}
}
