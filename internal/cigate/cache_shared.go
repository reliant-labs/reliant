package cigate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Shared verdicts (`forge ci gate --shared-verdicts`) extend the verdict
// cache across machines: a check that PASSED on this tree under the same
// portable key on another machine — the trusted main gate, typically — is not
// run again, and its row reads `PASS (shared <sha> @<host>)`. The store is git
// notes on the tree (VerdictNotes); only PASS is shared per check.
//
// The shared key is the local key with every machine-local part replaced: the
// judge is forge's source identity (buildinfo.SharedIdentity: a clean
// revision or an exact module version — never the executable's path, size or
// mtime), outside inputs are named by project-relative path, and the project
// root and forge's own argv in a check's command are written as $ROOT and
// $FORGE. Everything else (tool pins, Go toolchain, node, the Go build env,
// the check's command, env and tools) is as the local key has it.

// SharedInput turns sharing on for one run.
type SharedInput struct {
	// Judge is forge's portable identity (buildinfo.SharedIdentity); empty
	// refuses sharing with JudgeWhy.
	Judge, JudgeWhy string
	// ForgeArgv is the argv that re-enters this forge (PlanInput.Forge): a
	// check that runs forge has it as its command's prefix, which the shared
	// key writes as $FORGE.
	ForgeArgv []string
	// Remote and Ref locate the notes (VerdictNotes).
	Remote, Ref string
	// Publish makes Publish push this run's PASSes.
	Publish bool
	// Host names this machine in published records (os.Hostname).
	Host string
}

// VerdictHit is where a reused PASS came from.
type VerdictHit struct {
	// Commit is the short commit the PASS was recorded at.
	Commit string
	// Shared marks a hit from the shared store; Host is the machine that
	// earned it.
	Shared bool
	Host   string
}

type sharedVerdicts struct {
	notes     VerdictNotes
	salt      string
	forgeArgv []string
	judge     string
	host      string
	publish   bool
	// byKey is the tree's shared PASS records, by key.
	byKey map[string]VerdictRecord
}

// Share turns on shared verdicts for this run: it fetches the notes and
// loads this tree's records. It returns how many records the tree has, or
// why sharing is off (the cache itself stays on either way).
func (v *VerdictCache) Share(ctx context.Context, in SharedInput) (int, string) {
	if in.Judge == "" {
		why := in.JudgeWhy
		if why == "" {
			why = "this forge build has no portable identity"
		}
		return 0, why
	}
	if in.Remote == "" {
		return 0, "no remote named"
	}
	host := in.Host
	notes := VerdictNotes{Dir: v.root, Remote: in.Remote, Ref: in.Ref}
	if err := notes.Fetch(ctx); err != nil && !errors.Is(err, ErrNoRemoteVerdicts) {
		return 0, fmt.Sprintf("cannot fetch %s from %s: %v", notes.ref(), in.Remote, err)
	}
	recs, err := notes.Read(ctx, v.tree)
	if err != nil {
		return 0, err.Error()
	}
	salt := sha256.Sum256([]byte("judge=" + in.Judge + "\nportable=" + v.portable + "\n"))
	s := &sharedVerdicts{
		notes: notes, salt: hex.EncodeToString(salt[:]), forgeArgv: in.ForgeArgv,
		judge: in.Judge, host: host, publish: in.Publish, byKey: map[string]VerdictRecord{},
	}
	for _, rec := range recs {
		if rec.Kind == VerdictKindCheck && rec.Result == VerdictResultPass {
			s.byKey[rec.Key] = rec // Read sorts by time: the latest wins
		}
	}
	v.mu.Lock()
	v.shared = s
	v.mu.Unlock()
	return len(s.byKey), ""
}

// SharedKey is c's key in the shared store; "" until Share turned it on.
func (v *VerdictCache) SharedKey(c Check) string {
	v.mu.Lock()
	s := v.shared
	v.mu.Unlock()
	if s == nil {
		return ""
	}
	return s.key(v.root, v.tree, c)
}

func (s *sharedVerdicts) key(root, tree string, c Check) string {
	port := func(x string) string {
		if root != "" {
			x = strings.ReplaceAll(x, root, "$ROOT")
		}
		return x
	}
	argv := c.Argv
	if n := len(s.forgeArgv); n > 0 && len(argv) >= n && equalStrings(argv[:n], s.forgeArgv) {
		argv = append([]string{"$FORGE"}, argv[n:]...)
	}
	h := sha256.New()
	fmt.Fprintf(h, "forge-ci-verdict shared v1\ntree=%s\nsalt=%s\nname=%s\ndir=%s\n", tree, s.salt, c.Name, port(c.Dir))
	for _, a := range argv {
		fmt.Fprintf(h, "arg=%s\n", port(a))
	}
	env := make([]string, 0, len(c.Env))
	for _, e := range c.Env {
		env = append(env, port(e))
	}
	sort.Strings(env)
	for _, e := range env {
		fmt.Fprintf(h, "env=%s\n", e)
	}
	for _, t := range c.Tools {
		fmt.Fprintf(h, "tool=%s@%s\n", t.Binary, t.Version)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (v *VerdictCache) sharedHit(c Check) (VerdictHit, bool) {
	v.mu.Lock()
	s := v.shared
	v.mu.Unlock()
	if s == nil {
		return VerdictHit{}, false
	}
	rec, ok := s.byKey[s.key(v.root, v.tree, c)]
	if !ok {
		return VerdictHit{}, false
	}
	return VerdictHit{Commit: shortSHA(rec.Commit), Shared: true, Host: rec.Judge.Host}, true
}

// Publish pushes this machine's PASSes on the tree to the shared store, when
// Share turned it on with Publish: those the last Flush stored and those this
// machine's cache answered (earned here before). Call it after Flush, which
// refuses a tree that moved during the run. It reports how many it published,
// or why none were ("" with 0: nothing to publish).
func (v *VerdictCache) Publish(ctx context.Context) (int, string) {
	v.mu.Lock()
	s := v.shared
	checks := map[string]Check{}
	for _, rec := range v.flushed {
		if c, ok := v.recordedChecks[rec.Key]; ok {
			checks[rec.Key] = c
		}
	}
	for k, c := range v.localHits {
		checks[k] = c
	}
	v.mu.Unlock()
	if s == nil || !s.publish || len(checks) == 0 {
		return 0, ""
	}
	keys := make([]string, 0, len(checks))
	for k := range checks {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	now := time.Now().UTC()
	var recs []VerdictRecord
	for _, k := range keys {
		c := checks[k]
		recs = append(recs, VerdictRecord{
			Kind: VerdictKindCheck, Key: s.key(v.root, v.tree, c), Check: c.Name,
			Commit: v.fullCommit, Result: VerdictResultPass, At: now,
			Judge: Judge{Forge: s.judge, Go: v.goVersion, Host: s.host},
		})
	}
	if err := s.notes.Add(ctx, v.tree, recs); err != nil {
		return 0, err.Error()
	}
	if err := s.notes.Push(ctx); err != nil {
		return 0, fmt.Sprintf("recorded locally, but the push to %s failed: %v", s.notes.Remote, err)
	}
	return len(recs), ""
}

// Shared reports whether Share turned sharing on, and the remote and ref.
func (v *VerdictCache) Shared() (remote, ref string, ok bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.shared == nil {
		return "", "", false
	}
	return v.shared.notes.Remote, v.shared.notes.ref(), true
}

func shortSHA(sha string) string {
	if len(sha) > 9 {
		return sha[:9]
	}
	return sha
}
