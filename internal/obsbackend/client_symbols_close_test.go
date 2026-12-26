package obsbackend

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/reliant-labs/forge/pkg/symbolicate"
)

const ndkFixtures = "../../pkg/symbolicate/testdata/ndk"

// openFilesFS counts the files opened through it that are still open. Its
// files keep ReadAt, so a Build holds them open instead of reading them whole.
type openFilesFS struct {
	fs.FS
	opened, open int
}

type openFile struct {
	*os.File
	owner *openFilesFS
}

func (f openFile) Close() error { f.owner.open--; return f.File.Close() }

func (o *openFilesFS) Open(name string) (fs.File, error) {
	f, err := o.FS.Open(name)
	if err != nil {
		return nil, err
	}
	o.opened++
	o.open++
	return openFile{File: f.(*os.File), owner: o}, nil
}

// countedSymbols has the debug files of every build but "broken".
type countedSymbols struct{ files *openFilesFS }

func (countedSymbols) Apps() []string { return []string{"shop"} }

func (c countedSymbols) Open(_, build string) (*symbolicate.Build, bool, error) {
	if build == "broken" {
		return nil, false, fs.ErrPermission
	}
	b, err := symbolicate.OpenBuild(c.files)
	return b, err == nil, err
}

// A Build holds its debug files open until Close. A read must close every
// build it opened, also when a later one cannot be read: a long-running reader
// would run out of descriptors, and Windows would refuse to replace the files.
func TestClientStacksClosesTheBuildsItOpened(t *testing.T) {
	crash, err := os.ReadFile(filepath.Join(ndkFixtures, "trap.txt"))
	if err != nil {
		t.Fatal(err)
	}
	row := func(build string) []any {
		return []any{"shop", build, "1", string(crash), "SIGTRAP", "sfp1", json.Number("1"), "2026-10-22 10:30:00"}
	}
	for _, tc := range []struct {
		name    string
		rows    [][]any
		wantErr bool
	}{
		{"every build read", [][]any{row("412"), row("413")}, false},
		{"a later build unreadable", [][]any{row("412"), row("broken")}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "build")
			if _, err := symbolicate.Assemble(dir, "shop", "412", []string{filepath.Join(ndkFixtures, "libshop.so")}, symbolicate.AssembleOptions{}); err != nil {
				t.Fatal(err)
			}
			files := &openFilesFS{FS: os.DirFS(dir)}
			runner := &fakeRunner{answers: []fakeAnswer{{res: Result{Rows: tc.rows}}}}
			local := Local{Env: "dev", Runner: runner, Symbols: countedSymbols{files}}
			cs, _, err := local.clientStacks(context.Background(), rng(), nil)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, want an error: %v", err, tc.wantErr)
			}
			if !tc.wantErr && len(cs.rekey) != 2 {
				t.Fatalf("rekey = %v, want both builds' stacks symbolicated", cs.rekey)
			}
			if files.opened == 0 || files.open != 0 {
				t.Fatalf("%d file(s) opened, %d still open, want some opened and none left", files.opened, files.open)
			}
		})
	}
}
