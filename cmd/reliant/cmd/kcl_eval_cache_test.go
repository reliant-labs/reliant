// Copyright (c) 2025 Reliant Labs
package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/reliant-labs/forge/pkg/kcleval"
)

// This package's KCL tests read ~35 deploy/kcl/testdata fixtures, most of
// them at several selectors, through `forge kcl eval`: one forge process of
// 1-2s per read, one after another, since most of these tests t.Setenv and so
// cannot run in parallel. That was most of the package's wall time, which hit
// task test's 300s budget under -race on a loaded runner (reliant#4169).
//
// kclSelect evaluates a fixture WHOLE once per test process and reads every
// selector from that one document; TestMain prewarms every fixture this
// package names, concurrently, before the first test runs. The assertions are
// unchanged: a selector the document lacks, or a fixture whose whole
// evaluation fails (a render the test expects refused), reads through
// kcleval.Select itself, so its error is forge's own, exactly as before.

type kclDoc struct {
	once sync.Once
	doc  map[string]json.RawMessage
	err  error
}

var kclDocs sync.Map // kclDocKey -> *kclDoc

type kclDocKey struct{ project, binary, file string }

func newKCLDocKey(file string, opts kcleval.Options) (kclDocKey, bool) {
	if len(opts.Options) > 0 || opts.Timeout != 0 {
		return kclDocKey{}, false // not a plain read: no cache
	}
	project, err := filepath.Abs(opts.ProjectDir)
	if err != nil {
		return kclDocKey{}, false
	}
	return kclDocKey{project: project, binary: opts.Binary, file: file}, true
}

// kclDocument is the fixture evaluated whole, once per process and key.
func kclDocument(file string, opts kcleval.Options) (map[string]json.RawMessage, bool, error) {
	key, ok := newKCLDocKey(file, opts)
	if !ok {
		return nil, false, nil
	}
	v, _ := kclDocs.LoadOrStore(key, &kclDoc{})
	d := v.(*kclDoc)
	d.once.Do(func() {
		d.err = kcleval.Eval(context.Background(), file, &d.doc, opts)
	})
	return d.doc, true, d.err
}

// kclSelect is kcleval.Select(context.Background(), ...) over the cached
// whole-fixture document.
func kclSelect(file, path string, out any, opts kcleval.Options) error {
	if doc, ok, err := kclDocument(file, opts); ok && err == nil {
		if raw, found := selectJSON(doc, path); found {
			return json.Unmarshal(raw, out)
		}
	}
	return kcleval.Select(context.Background(), file, path, out, opts)
}

// selectJSON walks a dotted kcl path (a numeric segment indexes a list).
func selectJSON(doc map[string]json.RawMessage, path string) (json.RawMessage, bool) {
	segs := strings.Split(path, ".")
	raw, ok := doc[segs[0]]
	if !ok {
		return nil, false
	}
	for _, seg := range segs[1:] {
		if i, err := strconv.Atoi(seg); err == nil {
			var list []json.RawMessage
			if json.Unmarshal(raw, &list) != nil || i < 0 || i >= len(list) {
				return nil, false
			}
			raw = list[i]
			continue
		}
		var obj map[string]json.RawMessage
		if json.Unmarshal(raw, &obj) != nil {
			return nil, false
		}
		if raw, ok = obj[seg]; !ok {
			return nil, false
		}
	}
	return raw, true
}

var kclFixtureRef = regexp.MustCompile(`deploy/kcl/testdata/[A-Za-z0-9_]+\.k`)

// prewarmKCLFixtures evaluates every fixture this package's tests name, a few
// at a time, and returns when all are done. Only for the forge the tests will
// use ($FORGE_BIN, which the release gate and `task test` set) and only
// outside -short, where the KCL tests run.
//
// It must finish before m.Run. Each evaluation is a forge child process,
// which inherits the environment and working directory at the moment it
// starts; one started while a test had t.Setenv("HOME", t.TempDir()) or had
// chdir'd wrote forge's state into that test's temp dir and could still be
// writing when the test's cleanup removed it ("TempDir RemoveAll cleanup:
// unlinkat ...: directory not empty", TestPastedTokensFromTwoAccountsGetSeparateIdentities).
func prewarmKCLFixtures() {
	bin := os.Getenv("FORGE_BIN")
	if bin == "" {
		return
	}
	files, _ := filepath.Glob("*_test.go")
	seen := map[string]bool{}
	var fixtures []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		for _, m := range kclFixtureRef.FindAllString(string(b), -1) {
			if !seen[m] {
				seen[m] = true
				fixtures = append(fixtures, m)
			}
		}
	}
	opts := kcleval.Options{ProjectDir: "../../..", Binary: bin}
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, f := range fixtures {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			_, _, _ = kclDocument(f, opts)
		}()
	}
	wg.Wait()
}
