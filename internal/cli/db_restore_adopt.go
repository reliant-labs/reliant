package cli

// `forge db restore <env> --adopt <restore-id|name> [--repoint]`: make a
// restored database part of the app.
//
// A restored database is a NEW hosted database the platform made from
// another one's backups (the Reliant web app's restore, or the control
// plane's RestoreManagedDatabase). It runs beside the declared ones but is
// not in main.k, so it is temporary: discarded unless adopted. It becomes an
// ordinary database of the app the way every database does, by a
// declaration: a forge.ManagedDatabase of its name in the env's main.k, which
// the next deploy adopts (the control plane keeps its data and its id). This
// command writes that declaration, beside the database it was restored from,
// with the restore block recording where it came from (honoured only when a
// database is created, so it never restores again).
//
// --repoint also switches the app over: every reference main.k makes to the
// source database (a forge.DatabaseRef {name = "<source>"}, a databaseRef
// {name = ...} entry, or the source declaration's `<var>.name`) is rewritten
// to the restored copy. The source stays declared, and its data kept, until
// its declaration is removed.
//
// It is an edit of the repo, never a platform-side switch: nothing changes
// until the edit is reviewed, committed and deployed. Like `--to`, it renders
// the env after writing and puts the file back if the render does not carry
// exactly what was asked.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pmezard/go-difflib/difflib"

	"github.com/reliant-labs/forge/internal/atomicfile"
	deployv1alpha1 "github.com/reliant-labs/forge/pkg/deploy/v1alpha1"
)

// dbAdoptSchema names the --json document. A v1 shape: fields are added,
// never renamed or removed (TestDBAdoptDocumentShape pins it).
const dbAdoptSchema = "forge.db.restore-adopt/v1"

// dbAdoptRender renders the env; a var so a test states the render instead of
// evaluating KCL.
var dbAdoptRender = RenderKCL

// dbAdoptDocument is the --json document of --adopt.
type dbAdoptDocument struct {
	jsonEnvelope
	Schema      string `json:"schema"`
	Environment string `json:"environment"`
	// Reason is a refusal's stable reason; absent on success.
	Reason string `json:"reason,omitempty"`
	// Restore is the restored database adopted; absent when the control
	// plane did not name one.
	Restore *restoredDatabase `json:"restore,omitempty"`
	// File is the main.k edited (or that would be, on --dry-run).
	File string `json:"file,omitempty"`
	// Declared is true when the edit adds the declaration, false when
	// main.k already declares the restored database.
	Declared bool `json:"declared"`
	// Repointed are the workload env vars switched from the source to the
	// restored database (--repoint), as the env renders them.
	Repointed []dbAdoptReference `json:"repointed,omitempty"`
	// DryRun is true when nothing was written.
	DryRun bool `json:"dry_run"`
	// Diff is the edit as a unified diff; absent when there is none.
	Diff string `json:"diff,omitempty"`
	// Next are the steps that finish the adoption.
	Next []string `json:"next,omitempty"`
}

// dbAdoptReference is one workload env var that reads a database.
type dbAdoptReference struct {
	Workload string `json:"workload"`
	EnvVar   string `json:"env_var"`
}

// runDBRestoreAdopt is `forge db restore <env> --adopt <ref>`: it fills doc
// (when not nil) and returns the error the command exits with.
func runDBRestoreAdopt(ctx context.Context, out io.Writer, projectDir, env string, opts dbRestoreOptions, doc *dbAdoptDocument) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if doc == nil {
		doc = &dbAdoptDocument{}
	}
	doc.Schema, doc.Environment, doc.DryRun = dbAdoptSchema, env, opts.dryRun
	err := adoptRestored(ctx, out, projectDir, env, opts, doc)
	var r dbAdoptRefusal
	if errors.As(err, &r) {
		doc.Reason = r.reason
	}
	return err
}

// dbAdoption is one --adopt being planned: the env file, its render, and the
// restored database with its resolved source.
type dbAdoption struct {
	env, path, rel  string
	orig            []byte
	before          *KCLEntities
	restored        restoredDatabase
	alreadyDeclared bool
}

func adoptRestored(ctx context.Context, out io.Writer, projectDir, env string, opts dbRestoreOptions, doc *dbAdoptDocument) error {
	ad, err := loadAdoption(ctx, projectDir, env, opts)
	if ad != nil {
		doc.File = ad.rel
		if ad.restored.Name != "" {
			doc.Restore = &ad.restored
		}
	}
	if err != nil {
		return err
	}
	next, wantRefs, err := ad.edit(out, opts)
	if err != nil {
		return err
	}
	r := ad.restored
	doc.Declared = !ad.alreadyDeclared
	if next == string(ad.orig) {
		_, _ = fmt.Fprintf(out, "%s already declares %s; nothing to write\n", ad.rel, r.Name)
		doc.Next = adoptNextSteps(env, r, r.SourceDatabase, false)
		printNext(out, doc.Next)
		return nil
	}
	doc.Diff = unifiedDiff(ad.rel, string(ad.orig), next)
	if opts.dryRun {
		doc.Repointed = wantRefs
		_, _ = fmt.Fprintf(out, "would adopt restored database %s in %s (nothing written)\n\n%s", r.Name, ad.rel, doc.Diff)
		return nil
	}
	if err := ad.writeAndVerify(ctx, projectDir, next, wantRefs); err != nil {
		return err
	}
	doc.Repointed = wantRefs
	if doc.Declared {
		_, _ = fmt.Fprintf(out, "declared restored database %s in %s (%s)\n", r.Name, ad.rel, adoptProvenance(r))
	}
	if len(doc.Repointed) > 0 {
		_, _ = fmt.Fprintf(out, "repointed %s from %s to %s\n", refList(doc.Repointed), r.SourceDatabase, r.Name)
	}
	doc.Next = adoptNextSteps(env, r, r.SourceDatabase, len(doc.Repointed) > 0)
	printNext(out, doc.Next)
	return nil
}

// loadAdoption reads the env's main.k and render, asks the control plane
// which restored database opts.adopt names, and resolves its source. It
// returns what it learned even with an error, for the document.
func loadAdoption(ctx context.Context, projectDir, env string, opts dbRestoreOptions) (*dbAdoption, error) {
	if env == "" || strings.ContainsAny(env, `/\`) || strings.HasPrefix(env, ".") {
		return nil, fmt.Errorf("%q is not an env name", env)
	}
	ad := &dbAdoption{env: env, path: filepath.Join(projectDir, "deploy", "kcl", env, "main.k")}
	ad.rel = filepath.ToSlash(relOrAbs(projectDir, ad.path))
	var err error
	if ad.orig, err = os.ReadFile(ad.path); err != nil {
		if os.IsNotExist(err) {
			return ad, fmt.Errorf("env %q has no deploy/kcl/%s/main.k in this checkout: --adopt writes the declaration into an env's main.k", env, env)
		}
		return ad, err
	}
	if ad.before, err = dbAdoptRender(ctx, projectDir, env); err != nil {
		return ad, fmt.Errorf("forge db restore %s --adopt: rendering the env: %w", env, err)
	}
	caller, err := dbAdoptOpen(ctx, env)
	if err != nil {
		return ad, err
	}
	if ad.restored, err = lookupRestoredDatabase(ctx, caller, hostedProjectName(), env, opts.adopt); err != nil {
		return ad, err
	}
	err = ad.resolveSource(opts.database)
	return ad, err
}

// resolveSource settles the database the copy was restored from: the
// restore's, which --database may only confirm; or, on a control plane that
// does not list restores, --database or the env's only declared database. It
// must render, on Reliant hosting.
func (ad *dbAdoption) resolveSource(flag string) error {
	r := &ad.restored
	switch {
	case r.SourceDatabase != "" && flag != "" && flag != r.SourceDatabase:
		return dbAdoptRefusal{reason: adoptReasonSourceDiffers, msg: fmt.Sprintf(
			"restored database %s was restored from %s, not %s (--database)", r.Name, r.SourceDatabase, flag)}
	case r.SourceDatabase == "" && flag != "":
		r.SourceDatabase = flag
	case r.SourceDatabase == "":
		var declared []string
		for _, d := range ad.before.Databases {
			if d.Name != r.Name {
				declared = append(declared, d.Name)
			}
		}
		if len(declared) != 1 {
			return dbAdoptRefusal{reason: adoptReasonNeedsSource, msg: fmt.Sprintf(
				"this control plane does not say which database %s was restored from, and env %s declares %d (%s): name it with --database",
				r.Name, ad.env, len(declared), strings.Join(declared, ", "))}
		}
		r.SourceDatabase = declared[0]
	}
	var source *DatabaseEntity
	for i := range ad.before.Databases {
		switch ad.before.Databases[i].Name {
		case r.SourceDatabase:
			source = &ad.before.Databases[i]
		case r.Name:
			ad.alreadyDeclared = true
		}
	}
	if source == nil && !ad.alreadyDeclared {
		return dbAdoptRefusal{reason: adoptReasonNeedsSource, msg: fmt.Sprintf(
			"env %s renders no database %s, the one %s was restored from: the declaration goes beside it", ad.env, r.SourceDatabase, r.Name)}
	}
	if source != nil && !source.Hosted() {
		return dbAdoptRefusal{reason: adoptReasonNotHosted, msg: fmt.Sprintf(
			"database %s of env %s does not run on Reliant hosting (runtime %q): restored databases are made by the hosted platform", r.SourceDatabase, ad.env, source.Runtime)}
	}
	return nil
}

// edit is the adoption's main.k: the declaration (unless main.k has it
// already) and, with --repoint, the references switched. It also returns the
// readers --repoint is to move, as the render shows them now.
func (ad *dbAdoption) edit(out io.Writer, opts dbRestoreOptions) (string, []dbAdoptReference, error) {
	r := ad.restored
	next := string(ad.orig)
	if !ad.alreadyDeclared {
		var err error
		next, _, _, err = declareRestoreInKCL(next, &dbRestoreEdit{
			source: r.SourceDatabase, name: r.Name, pointInTime: r.PointInTime, storageGiB: r.StorageGiB, adopt: true,
			restoredLatestAt: latestRequestedAt(r)})
		if err != nil {
			if !errors.As(err, new(errDBAdoptDeclared)) {
				return "", nil, fmt.Errorf("forge db restore %s --adopt: %w", ad.env, err)
			}
			next, ad.alreadyDeclared = string(ad.orig), true
		}
	}
	if !opts.repoint {
		return next, nil, nil
	}
	fromSource := databaseReaders(ad.before.Workloads, r.SourceDatabase)
	if len(fromSource) == 0 {
		if len(databaseReaders(ad.before.Workloads, r.Name)) == 0 {
			return "", nil, dbAdoptRefusal{reason: adoptReasonNoReference, msg: fmt.Sprintf(
				"no workload of env %s reads %s (no databaseRef names it in the render), so --repoint has nothing to switch", ad.env, r.SourceDatabase)}
		}
		_, _ = fmt.Fprintf(out, "every workload that read %s already reads %s: nothing to repoint\n", r.SourceDatabase, r.Name)
		return next, nil, nil
	}
	next, err := repointInKCL(next, r.SourceDatabase, r.Name)
	if err != nil {
		return "", nil, fmt.Errorf("forge db restore %s --adopt --repoint: %w", ad.env, err)
	}
	return next, fromSource, nil
}

// writeAndVerify writes next, renders the env, and keeps the edit only when
// the render declares the restored database and (--repoint) shows every
// reader of the source reading it; otherwise main.k is put back.
func (ad *dbAdoption) writeAndVerify(ctx context.Context, projectDir, next string, wantRefs []dbAdoptReference) error {
	info, err := os.Stat(ad.path)
	if err != nil {
		return err
	}
	if err := atomicfile.WriteFile(ad.path, []byte(next), info.Mode().Perm()); err != nil {
		return err
	}
	putBack := func(cause error) error {
		if werr := atomicfile.WriteFile(ad.path, ad.orig, info.Mode().Perm()); werr != nil {
			return fmt.Errorf("forge db restore --adopt: %v; and restoring %s failed: %w", cause, ad.rel, werr)
		}
		var refusal dbAdoptRefusal
		if errors.As(cause, &refusal) {
			refusal.msg = fmt.Sprintf("forge db restore %s --adopt: %s\n  %s is unchanged", ad.env, refusal.msg, ad.rel)
			return refusal
		}
		return fmt.Errorf("forge db restore %s --adopt: %w\n  %s is unchanged", ad.env, cause, ad.rel)
	}
	if back, err := os.ReadFile(ad.path); err != nil || string(back) != next {
		return putBack(fmt.Errorf("%s did not read back as written", ad.rel))
	}
	after, err := dbAdoptRender(ctx, projectDir, ad.env)
	if err != nil {
		return putBack(err)
	}
	r := ad.restored
	if err := renderedAdoption(after.Databases, r.Name); err != nil {
		return putBack(err)
	}
	if len(wantRefs) == 0 {
		return nil
	}
	left := databaseReaders(after.Workloads, r.SourceDatabase)
	if len(left) > 0 || !containsRefs(databaseReaders(after.Workloads, r.Name), wantRefs) {
		return putBack(dbAdoptRefusal{reason: adoptReasonRepointMissed, msg: fmt.Sprintf(
			"after the edit %s still reads %s: forge rewrote the references it could see in %s (forge.DatabaseRef {name = ...}, databaseRef {name = ...}, %s's <var>.name), and those read it some other way. "+
				"Adopt without --repoint, then pass %s's name where the env passes %s's by hand",
			refList(left), r.SourceDatabase, ad.rel, r.SourceDatabase, r.Name, r.SourceDatabase)})
	}
	return nil
}

// latestRequestedAt is when a restore to the latest archived point was asked
// for: the moment its copy holds the source as of, to within the archive
// timeout. "" for a restore to a moment, or one whose request time is not
// known.
func latestRequestedAt(r restoredDatabase) string {
	if !r.RestoredToLatest {
		return ""
	}
	return r.RequestedAt
}

func adoptProvenance(r restoredDatabase) string {
	at := "its newest archived point"
	if r.PointInTime != "" {
		at = r.PointInTime
	} else if req := latestRequestedAt(r); req != "" {
		at = "its newest archived point when restored (requested " + req + ")"
	}
	s := fmt.Sprintf("%s as it was at %s", r.SourceDatabase, at)
	if r.StorageGiB > 0 {
		s += fmt.Sprintf(", %d GiB", r.StorageGiB)
	}
	return s
}

func adoptNextSteps(env string, r restoredDatabase, source string, repointed bool) []string {
	steps := []string{fmt.Sprintf(
		"review and commit it, then build and deploy a release (forge env build %[1]s --release <v>; forge env deploy %[1]s <v>): the deploy adopts %[2]s, which stops its expiry",
		env, r.Name)}
	if repointed {
		steps = append(steps, fmt.Sprintf(
			"the same deploy restarts the workloads on %s; %s stays declared, its data kept, until you remove its declaration", r.Name, source))
	} else {
		steps = append(steps, fmt.Sprintf(
			"the app still reads %s: check the rows (forge db query %s \"<select ...>\" --database %s), then run this again with --repoint to switch it", source, env, r.Name))
	}
	return steps
}

func printNext(out io.Writer, steps []string) {
	if len(steps) == 0 {
		return
	}
	_, _ = fmt.Fprintln(out, "  next:")
	for i, s := range steps {
		_, _ = fmt.Fprintf(out, "    %d. %s\n", i+1, s)
	}
}

// renderedAdoption checks the env's render declares the restored database.
func renderedAdoption(dbs []DatabaseEntity, name string) error {
	for _, d := range dbs {
		if d.Name == name {
			return nil
		}
	}
	return fmt.Errorf("the edit does not reach the env's rendered databases (the Bundle may be built in another file)")
}

// databaseReaders are the workload env vars (sidecars' included) that read
// the database named db, in render order.
func databaseReaders(ws []WorkloadEntity, db string) []dbAdoptReference {
	var out []dbAdoptReference
	add := func(w string, env []deployv1alpha1.EnvVar) {
		for _, e := range env {
			if e.DatabaseRef != nil && e.DatabaseRef.Name == db {
				out = append(out, dbAdoptReference{Workload: w, EnvVar: e.Name})
			}
		}
	}
	for _, w := range ws {
		add(w.Name, w.Spec.Env)
		for _, s := range w.Spec.Sidecars {
			add(w.Name, s.Env)
		}
	}
	return out
}

// containsRefs reports whether have holds every reference of want.
func containsRefs(have, want []dbAdoptReference) bool {
	set := map[dbAdoptReference]bool{}
	for _, r := range have {
		set[r] = true
	}
	for _, r := range want {
		if !set[r] {
			return false
		}
	}
	return true
}

func refList(refs []dbAdoptReference) string {
	var s []string
	for _, r := range refs {
		s = append(s, r.Workload+" "+r.EnvVar)
	}
	sort.Strings(s)
	return strings.Join(s, ", ")
}

// unifiedDiff is the edit of one file as a unified diff with 2 lines of
// context.
func unifiedDiff(rel, before, after string) string {
	d, err := difflib.GetUnifiedDiffString(difflib.UnifiedDiff{
		A: difflib.SplitLines(before), B: difflib.SplitLines(after),
		FromFile: "a/" + rel, ToFile: "b/" + rel, Context: 2,
	})
	if err != nil {
		return ""
	}
	return d
}

// ─── --repoint: the KCL codemod ─────────────────────────────────────────────

// kclReplace is one span of the source replaced by text.
type kclReplace struct {
	start, end int
	text       string
}

// repointInKCL rewrites every reference src makes to the database named
// source so it names target instead:
//
//   - a DatabaseRef schema literal's `name = "<source>"`;
//   - a `databaseRef = {name = "<source>", ...}` config entry;
//   - `<sv>.name`, where <sv> is the top-level variable source's
//     forge.ManagedDatabase literal is assigned to, becomes `<tv>.name` for
//     target's variable (the scaffold reads its database this way).
//
// Nothing inside either database's own declaration is touched: the restored
// copy's restore.sourceDatabase keeps naming the source. It fails closed: a
// result that does not parse, or no reference found, writes nothing. Whether
// the rewrite reached every reader is the render's to say (writeAndVerify).
func repointInKCL(src, source, target string) (string, error) {
	a, err := parseKCLForEdit(src)
	if err != nil {
		return "", fmt.Errorf("forge cannot parse this file safely (%v)", err)
	}
	p := &kclRepoint{a: a, source: source, target: target}
	p.declarations(collectKCLFacts(a))
	p.walk(a.body)
	if len(p.edits) == 0 {
		hint := ""
		if p.sourceVar != "" && p.targetVar == "" {
			hint = fmt.Sprintf(" (%s.name is read, but %s is not declared as a top-level variable forge could name instead)", p.sourceVar, target)
		}
		return "", fmt.Errorf("found no reference to database %q in this file that forge can rewrite%s: adopt without --repoint, then pass %s's name where the env passes %s's by hand", source, hint, target, source)
	}
	edits := p.edits
	sort.Slice(edits, func(i, j int) bool { return edits[i].start > edits[j].start })
	out := src
	last := len(src) + 1
	for _, e := range edits {
		if e.end > last {
			return "", fmt.Errorf("internal: overlapping references to %q", source)
		}
		out = out[:e.start] + e.text + out[e.end:]
		last = e.start
	}
	if _, err := parseKCLForEdit(out); err != nil {
		return "", fmt.Errorf("internal: the repointed file does not parse (%v)", err)
	}
	return out, nil
}

// kclRepoint is one repointInKCL pass over a parsed file.
type kclRepoint struct {
	a                    *kclAST
	source, target       string
	sourceVar, targetVar string   // the declarations' top-level variables, "" when inline
	skip                 [][2]int // the two declarations' spans: never rewritten
	edits                []kclReplace
}

// declarations finds the two databases' declarations: their spans, which
// are left alone, and the variables they are assigned to.
func (p *kclRepoint) declarations(f *kclFacts) {
	for _, l := range f.schemas["ManagedDatabase"] {
		n, ok := managedDatabaseName(l)
		if !ok || (n != p.source && n != p.target) {
			continue
		}
		if start, end, ok := p.a.span(l.w); ok {
			p.skip = append(p.skip, [2]int{start, end})
		}
		if _, v := topLevelAssignOf(p.a, l.w); v != "" {
			if n == p.source {
				p.sourceVar = v
			} else {
				p.targetVar = v
			}
		}
	}
}

func (p *kclRepoint) replace(w map[string]any, text string) {
	start, end, ok := p.a.span(w)
	if !ok {
		return
	}
	for _, s := range p.skip {
		if start >= s[0] && start < s[1] {
			return
		}
	}
	p.edits = append(p.edits, kclReplace{start, end, text})
}

// nameIn rewrites a config's `name = "<source>"` entry.
func (p *kclRepoint) nameIn(cfg map[string]any) {
	items, _ := cfg["items"].([]any)
	for _, iv := range items {
		_, in, ok := kclNode(iv)
		if !ok || kclItemKey(in) != "name" {
			continue
		}
		if vw, vn, ok := kclNode(in["value"]); ok && kclType(vn) == "StringLit" {
			if v, _ := vn["value"].(string); v == p.source {
				p.replace(vw, kclQuote(p.target))
			}
		}
	}
}

// kclItemKey is a config entry's plain key, "" for any other.
func kclItemKey(entry map[string]any) string {
	_, kn, _ := kclNode(entry["key"])
	if names := kclIdentNames(kn); len(names) == 1 {
		return names[0]
	}
	return ""
}

func (p *kclRepoint) walk(v any) {
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			p.walk(x)
		}
		return
	case map[string]any:
	default:
		return
	}
	w, n, ok := kclNode(v)
	if !ok || kclType(n) == "" {
		for _, x := range v.(map[string]any) {
			p.walk(x)
		}
		return
	}
	p.visit(w, n)
	for k, x := range n {
		if k != "type" {
			p.walk(x)
		}
	}
}

// visit records the rewrite one node needs, if any.
func (p *kclRepoint) visit(w, n map[string]any) {
	switch kclType(n) {
	case "Schema":
		_, nameN, _ := kclNode(n["name"])
		names := kclIdentNames(nameN)
		if len(names) == 0 || names[len(names)-1] != "DatabaseRef" {
			return
		}
		if _, cn, ok := kclNode(n["config"]); ok && kclType(cn) == "Config" {
			p.nameIn(cn)
		}
	case "Config":
		items, _ := n["items"].([]any)
		for _, iv := range items {
			if _, in, ok := kclNode(iv); ok && kclItemKey(in) == "databaseRef" {
				if _, vn, ok := kclNode(in["value"]); ok && kclType(vn) == "Config" {
					p.nameIn(vn)
				}
			}
		}
	case "Identifier":
		names := kclIdentNames(n)
		if p.sourceVar != "" && p.targetVar != "" && len(names) == 2 && names[0] == p.sourceVar && names[1] == "name" {
			p.replace(w, p.targetVar+".name")
		}
	}
}
