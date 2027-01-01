package symbolicate

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// The fixtures are real build outputs (testdata/gen holds the sources and the
// commands that made them):
//
//   - apple/Shop: the dSYM DWARF file of main.swift built -O for arm64 and
//     x86_64 (a universal dSYM); apple/Avg: util.c built -O2 -gdwarf-4.
//     The expected frames are what atos printed for the same addresses, and
//     the offsets are those of the crash reports macOS wrote when the
//     binaries trapped.
//   - android/*: R8 8.5.35 output for gen/android (inline: everything
//     inlined into main; obfuscated: classes and methods renamed). The stack
//     is what the R8 output printed, retraced.txt what R8's own retrace made
//     of it.
//   - js: esbuild --minify --sourcemap of gen/js; stack_v8.txt is node
//     running the bundle, stack_node_symbolicated.txt node with
//     --enable-source-maps.

const (
	shopUUID  = "96E12566-0C19-32E6-AFAA-8CC6DB7D4FCC"
	shopUUIDx = "0F439E54-47D9-3B93-9675-F1A412615224"
)

// closeBuild closes b when the test ends. Call it after the t.TempDir that holds
// b's files: cleanups run last first, and Windows refuses to delete a file that
// is still open.
func closeBuild(t *testing.T, b *Build) {
	t.Helper()
	t.Cleanup(func() {
		if err := b.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
}

func assembleBuild(t *testing.T, opts AssembleOptions, inputs ...string) *Build {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "build")
	if _, err := Assemble(dir, "shop-ios", "412", inputs, opts); err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	b, err := OpenBuild(os.DirFS(dir))
	if err != nil {
		t.Fatalf("OpenBuild: %v", err)
	}
	closeBuild(t, b)
	if err := CheckBuild(b); err != nil {
		t.Fatalf("CheckBuild: %v", err)
	}
	return b
}

type wantFrame struct {
	fn, file string
	line     int
	inlined  bool
}

func checkFrames(t *testing.T, got []Frame, want []wantFrame) {
	t.Helper()
	if len(got) < len(want) {
		t.Fatalf("got %d frames, want at least %d:\n%s", len(got), len(want), dumpFrames(got))
	}
	for i, w := range want {
		g := got[i]
		if g.Function != w.fn || filepath.Base(g.File) != w.file || g.Line != w.line || g.Inlined != w.inlined {
			t.Errorf("frame %d = %s %s:%d inlined=%v, want %s %s:%d inlined=%v\n%s", i, g.Function, filepath.Base(g.File), g.Line, g.Inlined, w.fn, w.file, w.line, w.inlined, dumpFrames(got))
		}
	}
}

func dumpFrames(fs []Frame) string {
	var b strings.Builder
	for i, f := range fs {
		fmt.Fprintf(&b, "  %d %s | %s:%d:%d sym=%v inapp=%v inl=%v key=%q\n", i, f.Function, f.File, f.Line, f.Column, f.Symbolicated, f.InApp, f.Inlined, f.key)
	}
	return b.String()
}

// TestAppleCrashReport resolves the frames of the crash reports macOS wrote
// for the fixtures to what atos says they are: the throw site, the inlined
// callee inside its caller, and a caller's return address read as its call.
func TestAppleCrashReport(t *testing.T) {
	b := assembleBuild(t, AssembleOptions{}, "testdata/apple/Shop", "testdata/apple/Avg")
	report := `Thread 0 Crashed:
0   libswiftCore.dylib            	       0x18f3d01e8 0x18f398000 + 229864
1   Shop                          	       0x100003cc8 0x100000000 + 15560
2   Shop                          	       0x100003d68 0x100000000 + 15720
3   Shop                          	       0x100003a64 0x100000000 + 14948
4   dyld                          	       0x18c7d60e0 0x18c7d0000 + 24800`
	st, ok := ParseStack(report)
	if !ok || st.Format != FormatApple || len(st.Frames) != 5 {
		t.Fatalf("ParseStack = %+v, %v", st, ok)
	}
	res := b.Symbolicate(st, "EXC_BREAKPOINT")
	if !res.Symbolicated || len(res.Missing) != 0 {
		t.Fatalf("Symbolicated=%v Missing=%v", res.Symbolicated, res.Missing)
	}
	// atos -i: Cart.checkout(discount:) main.swift:14; specialized
	// Store.buy(_:) main.swift:23; Store.buy(_:) <compiler-generated>:0
	// inlined into main main.swift:27.
	checkFrames(t, res.Stack.Frames, []wantFrame{
		{"libswiftCore.dylib +0x381e8", ".", 0, false},
		{"Cart.checkout", "main.swift", 14, false},
		{"Store.buy", "main.swift", 23, false},
		{"Store.buy", "<compiler-generated>", 0, true},
		{"main", "main.swift", 27, false},
	})
	keys := FrameKeys(res.Stack.Frames)
	if got, want := strings.Join(keys, ","), "main.swift#Cart.checkout,main.swift#Store.buy,main.swift#main"; got != want {
		t.Errorf("FrameKeys = %s, want %s", got, want)
	}

	// Frames 3 and 4 of the report: return addresses. 0x3efc read as it is
	// is main's next line (abort never returns); the call is the byte before.
	avg := `3   Avg                           	       0x100003efc 0x100000000 + 16124
4   Avg                           	       0x100003f38 0x100000000 + 16184`
	st, _ = ParseStack(avg)
	res = b.Symbolicate(st, "SIGABRT")
	// atos -i: checked_div util.c:5 inlined into average util.c:12; main
	// util.c:17.
	checkFrames(t, res.Stack.Frames, []wantFrame{
		{"checked_div", "util.c", 5, true},
		{"average", "util.c", 12, false},
		{"main", "util.c", 17, false},
	})
}

// TestMetricKitStacks reads both spellings of a MetricKit call stack tree
// and resolves the crashed thread's frames by binary UUID, whatever the
// binary is named.
func TestMetricKitStacks(t *testing.T) {
	b := assembleBuild(t, AssembleOptions{}, "testdata/apple/Shop")
	simplified := `{"callStackPerThread":true,"callStacks":[
	  {"threadAttributed":false,"callStackFrames":[{"binaryName":"Shop","binaryUUID":"` + shopUUID + `","offsetAddress":14948}]},
	  {"threadAttributed":true,"callStackFrames":[
	    {"binaryName":"libswiftCore.dylib","binaryUUID":"7EBA7EF0-57D2-3155-B45D-1A4D40A732F3","offsetAddress":229864},
	    {"binaryName":"Shop","binaryUUID":"` + strings.ToLower(shopUUID) + `","offsetAddress":15560},
	    {"binaryName":"Shop","binaryUUID":"` + shopUUID + `","offsetAddress":15720}]}]}`
	apple := `{"callStackTree":{"callStackPerThread":true,"callStacks":[{"threadAttributed":true,"callStackRootFrames":[
	  {"binaryName":"libswiftCore.dylib","binaryUUID":"7EBA7EF0-57D2-3155-B45D-1A4D40A732F3","offsetIntoBinaryTextSegment":229864,"address":6697058792,"subFrames":[
	    {"binaryName":"Shop","binaryUUID":"` + shopUUID + `","offsetIntoBinaryTextSegment":15560,"subFrames":[
	      {"binaryName":"Shop","binaryUUID":"` + shopUUID + `","offsetIntoBinaryTextSegment":15720}]}]}]}]}}`
	for name, text := range map[string]string{"simplified": simplified, "apple": apple} {
		t.Run(name, func(t *testing.T) {
			st, ok := ParseStack(text)
			if !ok || st.Format != FormatMetricKit {
				t.Fatalf("ParseStack = %+v, %v", st, ok)
			}
			res := b.Symbolicate(st, "EXC_BREAKPOINT")
			checkFrames(t, res.Stack.Frames, []wantFrame{
				{"libswiftCore.dylib +0x381e8", ".", 0, false},
				{"Cart.checkout", "main.swift", 14, false},
				{"Store.buy", "main.swift", 23, false},
			})
			fp, ok := Fingerprint("shop-ios", "EXC_BREAKPOINT", res.Stack.Frames)
			if !ok || !regexp.MustCompile(`^[0-9a-f]{16}$`).MatchString(fp) {
				t.Fatalf("Fingerprint = %q, %v", fp, ok)
			}
		})
	}
}

// TestCallStackSymbols resolves Thread.callStackSymbols lines, which print
// the nearest symbol instead of the load address: the Mach-O header of a
// stripped app, or a symbol the dSYM's symbol table names.
func TestCallStackSymbols(t *testing.T) {
	b := assembleBuild(t, AssembleOptions{}, "testdata/apple/Shop")
	text := `0   Shop                                0x0000000104a1fcc8 _mh_execute_header + 15560
1   Shop                                0x0000000104a1fd68 $s4Shop5StoreC3buyyS2iFTf4nd_n + 96
2   libdyld.dylib                       0x00000001a1b2c3d4 start + 4`
	st, ok := ParseStack(text)
	if !ok {
		t.Fatal("ParseStack refused callStackSymbols")
	}
	res := b.Symbolicate(st, "")
	// Every callStackSymbols frame is a call in progress, the first too.
	checkFrames(t, res.Stack.Frames, []wantFrame{
		{"Cart.checkout", "main.swift", 14, false},
		{"Store.buy", "main.swift", 23, false},
		{"start + 4", ".", 0, false},
	})
}

// TestAppleNames shows a frame's name from the demangled names the upload
// stores, while its grouping key stays the bare DWARF name.
func TestAppleNames(t *testing.T) {
	demangle := func(names []string) (map[string]string, error) {
		out := map[string]string{}
		for _, n := range names {
			if n == "$s4Shop5StoreC3buyyS2iFTf4nd_n" {
				out[n] = "specialized Store.buy(_:)"
			}
		}
		return out, nil
	}
	b := assembleBuild(t, AssembleOptions{Demangle: demangle}, "testdata/apple/Shop")
	st, _ := ParseStack("2   Shop  0x100003d68 0x100000000 + 15720")
	res := b.Symbolicate(st, "")
	checkFrames(t, res.Stack.Frames, []wantFrame{{"specialized Store.buy(_:)", "main.swift", 23, false}})
	if k := res.Stack.Frames[0].Key(); k != "main.swift#Store.buy" {
		t.Errorf("Key = %q, want main.swift#Store.buy", k)
	}
}

// TestSwiftDemangleLive demangles with the real swift-demangle where Xcode
// is installed, and reads the same names atos prints.
func TestSwiftDemangleLive(t *testing.T) {
	if testing.Short() {
		t.Skip("execs xcrun swift-demangle; runs in task test")
	}
	if runtime.GOOS != "darwin" {
		t.Skip("swift-demangle ships with Xcode")
	}
	if _, err := exec.LookPath("xcrun"); err != nil {
		t.Skip("no xcrun")
	}
	d := XcrunSwiftDemangle()
	b := assembleBuild(t, AssembleOptions{Demangle: d}, "testdata/apple/Shop")
	st, _ := ParseStack("1   Shop  0x100003cc8 0x100000000 + 15560\n2   Shop  0x100003d68 0x100000000 + 15720")
	res := b.Symbolicate(st, "")
	checkFrames(t, res.Stack.Frames, []wantFrame{
		{"Cart.checkout(discount:)", "main.swift", 14, false},
		{"specialized Store.buy(_:)", "main.swift", 23, false},
	})
}

// TestAppleMissingDSYM names what to upload when a frame of the app's binary
// carries a UUID no uploaded dSYM has (a dSYM of another build), and leaves
// a system library's frames alone.
func TestAppleMissingDSYM(t *testing.T) {
	b := assembleBuild(t, AssembleOptions{}, "testdata/apple/Shop")
	st, _ := ParseStack(`{"callStacks":[{"threadAttributed":true,"callStackFrames":[
	  {"binaryName":"UIKitCore","binaryUUID":"11111111-2222-3333-4444-555555555555","offsetAddress":100},
	  {"binaryName":"Shop","binaryUUID":"00000000-0000-0000-0000-000000000000","offsetAddress":15560}]}]}`)
	res := b.Symbolicate(st, "")
	if res.Symbolicated {
		t.Fatal("a stack of another build's binary must not resolve")
	}
	if got := strings.Join(res.Missing, ";"); got != "dSYM of Shop (00000000-0000-0000-0000-000000000000)" {
		t.Errorf("Missing = %q", got)
	}
	if _, ok := Fingerprint("shop-ios", "EXC_BAD_ACCESS", res.Stack.Frames); ok {
		t.Error("an unresolved stack must have no csfp1 fingerprint")
	}
}

// retracedFrames reads R8 retrace's output: `at class.method(File:line)`.
func retracedFrames(t *testing.T, path string) []wantFrame {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^\s*at (\S+)\((\S+?):(\d+)\)`)
	var out []wantFrame
	for _, line := range strings.Split(string(b), "\n") {
		if m := re.FindStringSubmatch(line); m != nil {
			var n int
			fmt.Sscan(m[3], &n)
			out = append(out, wantFrame{fn: m[1], file: m[2], line: n})
		}
	}
	return out
}

// TestR8Retrace resolves real R8 output to what R8's own retrace printed:
// renamed classes and methods, line ranges, and frames inlined across
// classes.
func TestR8Retrace(t *testing.T) {
	for _, fx := range []string{"inline", "obfuscated"} {
		t.Run(fx, func(t *testing.T) {
			dir := filepath.Join("testdata", "android", fx)
			b := assembleBuild(t, AssembleOptions{}, filepath.Join(dir, "mapping.txt"))
			text, err := os.ReadFile(filepath.Join(dir, "stack.txt"))
			if err != nil {
				t.Fatal(err)
			}
			st, ok := ParseStack(string(text))
			if !ok || st.Format != FormatJava {
				t.Fatalf("ParseStack = %+v, %v", st, ok)
			}
			res := b.Symbolicate(st, "java.lang.RuntimeException")
			want := retracedFrames(t, filepath.Join(dir, "retraced.txt"))
			var got []wantFrame
			for _, f := range res.Stack.Frames {
				got = append(got, wantFrame{fn: f.Function, file: f.File, line: f.Line})
			}
			if fmt.Sprint(got) != fmt.Sprint(want) {
				t.Errorf("retraced\n got %v\nwant %v", got, want)
			}
			if len(st.Types) != 2 || st.Types[1] != "java.lang.IllegalStateException" {
				t.Errorf("Types = %v", st.Types)
			}
			keys := FrameKeys(res.Stack.Frames)
			if len(keys) == 0 || !strings.HasPrefix(keys[0], "com.example.shop.") {
				t.Errorf("FrameKeys = %v", keys)
			}
		})
	}
}

// TestR8Class resolves an obfuscated exception type.
func TestR8Class(t *testing.T) {
	f, err := os.Open("testdata/android/obfuscated/mapping.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, err := ReadR8Mapping(f)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Class("a.a"); got != "com.example.shop.Cart" {
		t.Errorf("Class(a.a) = %q", got)
	}
	if got := m.Class("java.lang.IllegalStateException"); got != "java.lang.IllegalStateException" {
		t.Errorf("an unmapped class changed: %q", got)
	}
}

// TestSourceMap resolves a minified bundle's V8 stack, and the same
// positions as Hermes reports them (0-based bytecode offsets), to what node
// --enable-source-maps printed, with the enclosing functions' names.
func TestSourceMap(t *testing.T) {
	b := assembleBuild(t, AssembleOptions{}, "testdata/js/index.android.bundle.map")
	v8, err := os.ReadFile("testdata/js/stack_v8.txt")
	if err != nil {
		t.Fatal(err)
	}
	hermes := `Error: discount larger than the cart
    at checkout (address at index.android.bundle:1:110)
    at s (address at index.android.bundle:1:230)
    at global (address at index.android.bundle:1:262)
    at map (native)`
	// node: src/cart.ts:11:13, src/main.ts:6:15, src/main.ts:10:15.
	want := []wantFrame{{"checkout", "cart.ts", 11, false}, {"buy", "main.ts", 6, false}}
	for name, text := range map[string]string{"v8": string(v8), "hermes": hermes} {
		t.Run(name, func(t *testing.T) {
			st, ok := ParseStack(text)
			if !ok || st.Format != FormatJS {
				t.Fatalf("ParseStack = %+v, %v", st, ok)
			}
			res := b.Symbolicate(st, "Error")
			checkFrames(t, res.Stack.Frames, want)
			if f := res.Stack.Frames[2]; f.File != "src/main.ts" || f.Line != 10 || f.Column != 15 {
				t.Errorf("top-level frame = %s:%d:%d, want src/main.ts:10:15", f.File, f.Line, f.Column)
			}
			if got := strings.Join(FrameKeys(res.Stack.Frames), ","); got != "cart.ts#checkout,main.ts#buy,main.ts#" {
				t.Errorf("FrameKeys = %s", got)
			}
		})
	}
}

// TestFingerprintGroupsBySite is the point of csfp1: two crashes with the
// same type and message group apart when they crashed in different places,
// and together across builds whose lines moved.
func TestFingerprintGroupsBySite(t *testing.T) {
	site := func(file, fn string, line int) Frame {
		return Frame{Function: fn, File: file, Line: line, Symbolicated: true, InApp: true, key: filepath.Base(file) + "#" + fn}
	}
	a, _ := Fingerprint("app", "EXC_BREAKPOINT", []Frame{site("Cart.swift", "checkout", 14), site("Store.swift", "buy", 23)})
	moved, _ := Fingerprint("app", "EXC_BREAKPOINT", []Frame{site("Cart.swift", "checkout", 19), site("Store.swift", "buy", 30)})
	other, _ := Fingerprint("app", "EXC_BREAKPOINT", []Frame{site("Profile.swift", "load", 8)})
	if a != moved {
		t.Errorf("a moved line re-keyed the issue: %s != %s", a, moved)
	}
	if a == other {
		t.Errorf("two crash sites share fingerprint %s", a)
	}
	// Frozen: a change to the algorithm re-keys every symbolicated issue.
	if a != "0cd2b1b6c592786c" {
		t.Errorf("csfp1 changed: %s", a)
	}
}

// TestAssembleRefuses refuses what is not a debug file, before anything is
// filed.
func TestAssembleRefuses(t *testing.T) {
	junk := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(junk, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Assemble(filepath.Join(t.TempDir(), "b"), "app", "1", []string{junk}, AssembleOptions{})
	if !errors.Is(err, ErrNotDebugFile) {
		t.Fatalf("Assemble(text) = %v, want ErrNotDebugFile", err)
	}
	_, err = Assemble(filepath.Join(t.TempDir(), "b"), "app", "1", []string{t.TempDir()}, AssembleOptions{})
	if !errors.Is(err, ErrNotDebugFile) {
		t.Fatalf("Assemble(empty dir) = %v, want ErrNotDebugFile", err)
	}
}

// TestAssembleDSYMBundle takes a .dSYM bundle, and a folder of them (an
// Xcode archive's dSYMs), by their DWARF files.
func TestAssembleDSYMBundle(t *testing.T) {
	root := t.TempDir()
	dwarfDir := filepath.Join(root, "dSYMs", "Shop.app.dSYM", "Contents", "Resources", "DWARF")
	if err := os.MkdirAll(dwarfDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/apple/Shop")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dwarfDir, "Shop"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, in := range []string{filepath.Join(root, "dSYMs"), filepath.Join(root, "dSYMs", "Shop.app.dSYM")} {
		dir := filepath.Join(t.TempDir(), "b")
		m, err := Assemble(dir, "app", "1", []string{in}, AssembleOptions{})
		if err != nil {
			t.Fatalf("Assemble(%s): %v", in, err)
		}
		if len(m.Files) != 1 || m.Files[0].Name != "Shop" || len(m.Files[0].Images) != 2 {
			t.Fatalf("manifest = %+v", m)
		}
		uuids := m.Files[0].Images[0].UUID + "," + m.Files[0].Images[1].UUID
		if uuids != shopUUIDx+","+shopUUID {
			t.Errorf("images = %s", uuids)
		}
	}
}
