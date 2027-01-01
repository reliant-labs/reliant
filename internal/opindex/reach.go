package opindex

import (
	"context"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"
)

// ImportReach is the project's packages each of the main packages (project
// relative directories, "cmd/app") is built from at the commit rev, itself
// included. A binary cannot run a handler that is not among them: a handler is
// under internal/, which only packages below the module's path can import.
//
// It reads every file of a package whatever its build tags, so it may name a
// package a build leaves out, never the reverse. A main package it cannot
// follow to the end (a missing directory, a file that does not parse) is left
// out of the answer.
func ImportReach(ctx context.Context, dir, rev, module string, mains []string) (map[string]map[string]bool, error) {
	list, err := gitOut(ctx, dir, "ls-tree", "-r", "-z", rev)
	if err != nil {
		return nil, err
	}
	files := map[string][]string{} // package dir -> its Go files
	for _, entry := range strings.Split(strings.TrimSuffix(string(list), "\x00"), "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		// 100644 and 100755: not a symlink (120000), not a submodule.
		if ok && strings.HasPrefix(meta, "100") && strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
			files[path.Dir(name)] = append(files[path.Dir(name)], name)
		}
	}
	blobs, err := (&Index{dir: dir}).openBlobs(ctx)
	if err != nil {
		return nil, err
	}
	defer blobs.close()
	read := blobs.at(rev)

	type pkg struct {
		imports []string
		ok      bool
	}
	parsed := map[string]pkg{}
	load := func(p string) (pkg, error) {
		if got, done := parsed[p]; done {
			return got, nil
		}
		out := pkg{ok: len(files[p]) > 0}
		for _, name := range files[p] {
			src, err := read(name)
			if err != nil {
				return pkg{}, err
			}
			f, perr := parser.ParseFile(token.NewFileSet(), name, src, parser.ImportsOnly)
			if perr != nil || src == nil {
				out.ok = false
				continue
			}
			for _, imp := range f.Imports {
				ip, _ := strconv.Unquote(imp.Path.Value)
				if ip == module {
					out.imports = append(out.imports, ".")
				} else if rel, in := strings.CutPrefix(ip, module+"/"); in {
					out.imports = append(out.imports, rel)
				}
			}
		}
		parsed[p] = out
		return out, nil
	}

	reach := map[string]map[string]bool{}
	for _, main := range mains {
		seen, whole := map[string]bool{main: true}, true
		for queue := []string{main}; len(queue) > 0; queue = queue[1:] {
			p, err := load(queue[0])
			if err != nil {
				return nil, err
			}
			whole = whole && p.ok
			for _, next := range p.imports {
				if !seen[next] {
					seen[next] = true
					queue = append(queue, next)
				}
			}
		}
		if whole {
			reach[main] = seen
		}
	}
	return reach, nil
}
