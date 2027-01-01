package opindex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
)

// How an rpc was taken away: [RemovedRPC.Change].
const (
	// ChangeRPCRemoved: the rpc is no longer declared; its service still
	// declares others.
	ChangeRPCRemoved = "rpc_removed"
	// ChangeRPCRenamed: the rpc is no longer declared, and one new rpc looks
	// like it under another name (RenamedTo). Its callers break all the same.
	ChangeRPCRenamed = "rpc_renamed"
	// ChangeServiceRemoved: no rpc of its service is declared any more.
	ChangeServiceRemoved = "service_removed"
	// ChangeHandlerRemoved: the rpc is still declared, but the handler
	// method that implemented it is gone, so a call answers Unimplemented.
	ChangeHandlerRemoved = "handler_removed"
)

// RemovedRPC is an rpc base serves and head does not. Op is the base side's:
// its file and line are where the rpc was.
type RemovedRPC struct {
	Op
	// Change is one of the Change* constants.
	Change string
	// RenamedTo is the op a ChangeRPCRenamed rpc most likely became.
	RenamedTo string
}

// RPCDiff is what a diff does to the rpcs a project serves.
type RPCDiff struct {
	// Base and Head are the resolved commits compared; Head is "" for the
	// working tree.
	Base, Head string
	// Removed are the rpcs head no longer serves, by name.
	Removed []RemovedRPC
	// Deprecated are the rpcs head still declares and marks deprecated, by
	// name.
	Deprecated []Op
	// Warnings are both sides' [Index.Warnings], prefixed with the side.
	Warnings []string
}

// DiffRPCs compares the rpcs declared and handled at base with those at head
// ("" is the working tree) for the project at dir. base is used as given: to
// compare a branch, pass its [MergeBase], or the rpcs the base branch gained
// since the fork read as removed.
func DiffRPCs(ctx context.Context, dir, base, head string) (RPCDiff, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return RPCDiff{}, err
	}
	var d RPCDiff
	if d.Base, err = revParse(ctx, abs, base); err != nil {
		return RPCDiff{}, err
	}
	from, err := buildAt(ctx, abs, d.Base)
	if err != nil {
		return RPCDiff{}, err
	}
	var to *Index
	if head == "" {
		to, err = Build(abs)
	} else {
		if d.Head, err = revParse(ctx, abs, head); err != nil {
			return RPCDiff{}, err
		}
		to, err = buildAt(ctx, abs, d.Head)
	}
	if err != nil {
		return RPCDiff{}, err
	}
	d.Removed, d.Deprecated = removedRPCs(from, to), []Op{}
	for _, op := range to.Ops() {
		if op.Kind == KindRPC && op.Deprecated {
			d.Deprecated = append(d.Deprecated, op)
		}
	}
	for _, w := range from.Warnings() {
		d.Warnings = append(d.Warnings, "base: "+w)
	}
	for _, w := range to.Warnings() {
		d.Warnings = append(d.Warnings, "head: "+w)
	}
	return d, nil
}

// removedRPCs lists the rpcs from serves and to does not, by name.
func removedRPCs(from, to *Index) []RemovedRPC {
	out := []RemovedRPC{}
	left := map[string]bool{} // services with an rpc still declared
	var added []Op
	for _, op := range to.Ops() {
		if op.Kind != KindRPC {
			continue
		}
		left[op.RPCService] = true
		if _, ok := from.Lookup(op.Name); !ok {
			added = append(added, op)
		}
	}
	for _, op := range from.Ops() {
		if op.Kind != KindRPC {
			continue
		}
		now, declared := to.Lookup(op.Name)
		switch {
		case !declared && left[op.RPCService]:
			out = append(out, RemovedRPC{Op: op, Change: ChangeRPCRemoved})
		case !declared:
			out = append(out, RemovedRPC{Op: op, Change: ChangeServiceRemoved})
		case op.Function != "" && now.Function == "":
			out = append(out, RemovedRPC{Op: op, Change: ChangeHandlerRemoved})
		}
	}
	sameTypes := func(gone, now Op) bool { return from.rpcTypes[gone.Name] == to.rpcTypes[now.Name] }
	pairRenames(out, added, func(gone, now Op) bool {
		// The package was renamed (a v2), or the service was, or the rpc
		// moved to another service.
		return gone.RPCMethod == now.RPCMethod && (simpleName(gone.RPCService) == simpleName(now.RPCService) || sameTypes(gone, now))
	})
	pairRenames(out, added, func(gone, now Op) bool {
		return gone.RPCService == now.RPCService && sameTypes(gone, now)
	})
	pairRenames(out, added, func(gone, now Op) bool {
		// Its messages were renamed with it, as buf's STANDARD lint wants:
		// the one rpc the service lost and the one it gained.
		return gone.RPCService == now.RPCService
	})
	return out
}

// simpleName is a fully qualified proto name without its package.
func simpleName(fq string) string { return fq[strings.LastIndexByte(fq, '.')+1:] }

// pairRenames marks a removed rpc renamed when same matches it with exactly
// one added rpc, and that one with no other removed rpc. An ambiguous match is
// left as a removal: the verdict on its callers does not depend on the name.
func pairRenames(removed []RemovedRPC, added []Op, same func(gone, now Op) bool) {
	taken := map[string]bool{}
	for _, r := range removed {
		taken[r.RenamedTo] = true
	}
	matches := map[int][]string{}
	claims := map[string]int{}
	for i, r := range removed {
		if r.Change == ChangeHandlerRemoved || r.RenamedTo != "" {
			continue
		}
		for _, a := range added {
			if !taken[a.Name] && same(r.Op, a) {
				matches[i] = append(matches[i], a.Name)
				claims[a.Name]++
			}
		}
	}
	for i, m := range matches {
		if len(m) == 1 && claims[m[0]] == 1 {
			removed[i].Change, removed[i].RenamedTo = ChangeRPCRenamed, m[0]
		}
	}
}

// rpcTrees are the directories an rpc's declaration and handler live in: all
// buildAt copies out of a revision.
var rpcTrees = []string{"proto", "internal/handlers"}

// buildAt indexes the rpcs of the project at dir as of the commit rev, from a
// scratch copy of the files that declare and handle them. The checkout is not
// touched.
func buildAt(ctx context.Context, dir, rev string) (*Index, error) {
	list, err := gitOut(ctx, dir, append([]string{"ls-tree", "-r", "-z", rev, "--"}, rpcTrees...)...)
	if err != nil {
		return nil, err
	}
	tmp, err := os.MkdirTemp("", "forge-opindex-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	blobs, err := (&Index{dir: dir}).openBlobs(ctx)
	if err != nil {
		return nil, err
	}
	defer blobs.close()
	read := blobs.at(rev)
	for _, entry := range strings.Split(strings.TrimSuffix(string(list), "\x00"), "\x00") {
		meta, name, ok := strings.Cut(entry, "\t")
		// 100644 and 100755: not a symlink (120000), not a submodule.
		if !ok || !strings.HasPrefix(meta, "100") || !(strings.HasSuffix(name, ".proto") || strings.HasSuffix(name, ".go")) {
			continue
		}
		src, err := read(name)
		if err != nil {
			return nil, err
		}
		if src == nil {
			return nil, fmt.Errorf("opindex: %s is in %s but cannot be read from it", name, rev)
		}
		p := filepath.Join(tmp, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		if err := atomicfile.WriteFile(p, src, 0o600); err != nil {
			return nil, err
		}
	}
	return Build(tmp)
}
