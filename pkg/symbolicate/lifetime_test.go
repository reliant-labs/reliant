package symbolicate

import (
	"io/fs"
	"os"
	"testing"
)

type trackedDebugFS struct {
	fs.FS
	active int
}
type trackedDebugFile struct {
	fs.File
	owner *trackedDebugFS
}

func (f *trackedDebugFile) ReadAt(p []byte, off int64) (int, error) {
	return f.File.(interface {
		ReadAt([]byte, int64) (int, error)
	}).ReadAt(p, off)
}
func (f *trackedDebugFile) Close() error { f.owner.active--; return f.File.Close() }
func (f *trackedDebugFS) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	f.active++
	return &trackedDebugFile{File: file, owner: f}, nil
}

func TestBuildClosesDebugReadersEveryPass(t *testing.T) {
	for _, name := range []string{"ndk/libshop.so", "ndk/abort.txt"} {
		t.Run(name, func(t *testing.T) {
			tracked := &trackedDebugFS{FS: os.DirFS("testdata")}
			for range 30 {
				b := &Build{fsys: tracked}
				_, _ = b.loadELF(ManifestFile{Path: name, Name: "libshop.so"})
				if tracked.active != 1 {
					t.Fatalf("active before close = %d", tracked.active)
				}
				if err := b.Close(); err != nil {
					t.Fatal(err)
				}
				if err := b.Close(); err != nil {
					t.Fatal(err)
				}
				if tracked.active != 0 {
					t.Fatalf("readers leaked after pass: %d", tracked.active)
				}
			}
		})
	}
}

func TestQualifiedDWARFGrouping(t *testing.T) {
	// Two declarations in shop.cpp with the same method name and caller.
	frames := func(scope, linkage string) []Frame {
		n := dieName{name: "total", scope: scope, sep: "::", linkage: linkage}
		return []Frame{{File: "shop.cpp", Symbolicated: true, InApp: true, key: "shop.cpp#" + n.keyName()}, {File: "shop.cpp", Symbolicated: true, InApp: true, key: "shop.cpp#caller"}}
	}
	a, ok := Fingerprint("shop", "SIGABRT", frames("shop::Cart", "original"))
	if !ok {
		t.Fatal("no fingerprint")
	}
	b, _ := Fingerprint("shop", "SIGABRT", frames("shop::Ledger", "other"))
	specialized, _ := Fingerprint("shop", "SIGABRT", frames("shop::Cart", "specialized"))
	if a == b {
		t.Fatal("distinct classes collapsed")
	}
	if a != specialized {
		t.Fatal("specialization changed grouping")
	}
}
