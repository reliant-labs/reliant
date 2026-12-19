package cigate

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// sharedRemote is a bare repository holding one commit, and n clones of it
// (each a machine), with origin pointing at the bare repository.
func sharedRemote(t *testing.T, n int, files map[string]string) (string, []string) {
	t.Helper()
	seed := gitRepo(t, files)
	bare := filepath.Join(t.TempDir(), "remote.git")
	git(t, seed, "clone", "-q", "--bare", seed, bare)
	clones := make([]string, n)
	for i := range clones {
		clones[i] = filepath.Join(t.TempDir(), "clone")
		git(t, seed, "clone", "-q", bare, clones[i])
	}
	return bare, clones
}

func gateRecord(gate, key, result, host string) VerdictRecord {
	return VerdictRecord{Kind: VerdictKindGate, Key: key, Gate: gate, Result: result,
		At: time.Now().UTC(), Judge: Judge{Host: host}}
}

// A verdict recorded on one machine and pushed is found on another by the
// tree: through the commit it was recorded at, and through any other commit
// with the same tree.
func TestVerdictNotes_RecordAndShowByTree(t *testing.T) {
	ctx := context.Background()
	_, clones := sharedRemote(t, 2, map[string]string{"a.txt": "a"})
	a, b := clones[0], clones[1]
	key := GateKey("main", [][]byte{[]byte("gate.sh v1")}, nil)

	tree, err := ResolveTree(ctx, a, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	notesA := VerdictNotes{Dir: a, Remote: "origin"}
	if err := notesA.Add(ctx, tree, []VerdictRecord{gateRecord("main", key, VerdictResultFail, "a")}); err != nil {
		t.Fatal(err)
	}
	if err := notesA.Push(ctx); err != nil {
		t.Fatal(err)
	}

	// Machine b makes a different commit with the same tree.
	git(t, b, "commit", "-q", "--allow-empty", "-m", "same tree")
	treeB, _ := ResolveTree(ctx, b, "HEAD")
	if treeB != tree {
		t.Fatalf("an empty commit changed the tree: %s != %s", treeB, tree)
	}
	notesB := VerdictNotes{Dir: b, Remote: "origin"}
	if err := notesB.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	recs, err := notesB.Read(ctx, treeB)
	if err != nil {
		t.Fatal(err)
	}
	if len(recs) != 1 || recs[0].Key != key || recs[0].Result != VerdictResultFail || recs[0].Schema != VerdictSchema || recs[0].Tree != tree {
		t.Fatalf("records on b = %+v", recs)
	}
	// Another definition is another key; another tree has no note.
	if GateKey("main", [][]byte{[]byte("gate.sh v2")}, nil) == key {
		t.Error("a changed definition kept the key")
	}
	if GateKey("main", [][]byte{[]byte("x"), []byte("y")}, nil) != GateKey("main", [][]byte{[]byte("y"), []byte("x")}, nil) {
		t.Error("definition order changed the key")
	}
	write(t, b, "a.txt", "b")
	git(t, b, "commit", "-q", "-am", "change")
	other, _ := ResolveTree(ctx, b, "HEAD")
	if recs, _ := notesB.Read(ctx, other); len(recs) != 0 {
		t.Errorf("a changed tree has records: %+v", recs)
	}
	// A full tree id the repository does not have is still a key.
	if got, err := ResolveTree(ctx, b, strings.Repeat("ab", 20)); err != nil || got != strings.Repeat("ab", 20) {
		t.Errorf("ResolveTree(unknown id) = %q, %v", got, err)
	}
}

// Two machines publishing at once both land: the loser of the push race
// merges the winner's notes by union and pushes again.
func TestVerdictNotes_ConcurrentWritersMerge(t *testing.T) {
	ctx := context.Background()
	_, clones := sharedRemote(t, 3, map[string]string{"a.txt": "a"})
	tree, _ := ResolveTree(ctx, clones[0], "HEAD")

	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, host := range []string{"a", "b"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n := VerdictNotes{Dir: clones[i], Remote: "origin"}
			if errs[i] = n.Add(ctx, tree, []VerdictRecord{gateRecord("main", "k-"+host, VerdictResultPass, host)}); errs[i] == nil {
				errs[i] = n.Push(ctx)
			}
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	reader := VerdictNotes{Dir: clones[2], Remote: "origin"}
	if err := reader.Fetch(ctx); err != nil {
		t.Fatal(err)
	}
	recs, err := reader.Read(ctx, tree)
	if err != nil {
		t.Fatal(err)
	}
	hosts := map[string]bool{}
	for _, r := range recs {
		hosts[r.Judge.Host] = true
	}
	if len(recs) != 2 || !hosts["a"] || !hosts["b"] {
		t.Fatalf("after two concurrent writers the remote holds %+v", recs)
	}
}

// --exclude keys a verdict on the tree without the excluded paths: a release
// commit that only touched them shares the key of the commit it was cut
// from, and the exclude set itself joins the gate key.
func TestExcludeTree(t *testing.T) {
	ctx := context.Background()
	root := gitRepo(t, map[string]string{"main.go": "package main\n", "CHANGELOG.md": "v1\n", "app/package.json": `{"version":"1.0.0"}`})
	before, _ := ResolveTree(ctx, root, "HEAD")
	write(t, root, "CHANGELOG.md", "v2\n")
	write(t, root, "app/package.json", `{"version":"2.0.0"}`)
	git(t, root, "commit", "-q", "-am", "release")
	release, _ := ResolveTree(ctx, root, "HEAD")

	excl := []string{"CHANGELOG.md", "app/package.json"}
	k1, err := ExcludeTree(ctx, root, before, excl)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := ExcludeTree(ctx, root, release, excl)
	if err != nil {
		t.Fatal(err)
	}
	if k1 != k2 || k1 == before {
		t.Fatalf("excluded trees: %s vs %s (full %s)", k1, k2, before)
	}
	if k, _ := ExcludeTree(ctx, root, release, []string{"CHANGELOG.md"}); k == k1 {
		t.Error("a smaller exclude set hid a change it does not cover")
	}
	if k, _ := ExcludeTree(ctx, root, release, nil); k != release {
		t.Error("no excludes is not the tree itself")
	}
	if k, err := ExcludeTree(ctx, root, release, []string{"no/such/path"}); err != nil || k != release {
		t.Errorf("an exclude matching nothing = %s, %v", k, err)
	}
	if git(t, root, "status", "--porcelain") != "" {
		t.Error("ExcludeTree touched the work tree or the index")
	}
	if GateKey("rl", nil, excl) == GateKey("rl", nil, nil) || GateKey("rl", nil, excl) != GateKey("rl", nil, []string{excl[1], excl[0]}) {
		t.Error("the exclude set does not key the gate (order-insensitively)")
	}
}
