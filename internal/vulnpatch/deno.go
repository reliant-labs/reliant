package vulnpatch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/reliant-labs/forge/internal/vulnscan"
)

// Deno: a deno.lock pins the npm packages a Deno project (a Supabase edge
// function, say) resolves, and the scanner reports each one (package type
// npm, found in deno.lock).
//
// Rules:
//
//   - A finding is Deno's when every place the scanner found it is a
//     deno.lock, or, when the scan names no place, when the tree has a
//     deno.lock pinning it and no npm, pnpm or yarn lockfile.
//   - It is tied to every deno.lock pinning the package at the installed
//     version whose directory's deno.json maps an import to that package
//     (`"lodash": "npm:lodash@4.17.20"`): a direct dependency. One the
//     project imports only through another package is skipped: Deno honours
//     no override of a transitive npm package (package.json "overrides" is
//     not read), so the fix is a bump of the dependency that pulls it in, the
//     agent's. A package imported inline (`import "npm:lodash@4"`), not
//     through deno.json, is skipped too: the edit is in the code.
//   - The target is ChooseTarget's. `deno add npm:<pkg>@<target>` moves the
//     import and the lockfile together; a range keeps its operator
//     (`^4.17.20` becomes `^4.17.21`), because `deno add` would otherwise
//     write an exact version.
//   - A jsr: package or a remote URL import (deno.land/x) is not an npm
//     package, and is skipped.

// EcosystemDeno is an npm package a deno.lock pins, imported through
// deno.json.
const EcosystemDeno Ecosystem = "deno"

// denoLock is one deno.lock and the deno.json beside it.
type denoLock struct {
	rel, abs, dir string
	// npm is every npm package the lock pins: name -> versions.
	npm map[string][]string
	// imports are deno.json's npm imports: package name -> the range
	// written after "npm:<name>@" ("4.17.20", "^4.17.20", "").
	imports map[string]string
	// specifiers maps npm import specifiers to their resolved versions.
	specifiers map[string]string
	// config is the deno.json beside it, relative to the tree; "" when none
	// (or a deno.jsonc, which is not read).
	config string
}

// readDenoLock reads a deno.lock (format 3: "packages": {"npm": ...}; 4 and
// 5: "npm": ...) and the deno.json beside it.
func readDenoLock(root, abs string) (*denoLock, error) {
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	var doc struct {
		NPM        map[string]json.RawMessage `json:"npm"`
		Specifiers map[string]string          `json:"specifiers"`
		Packages   struct {
			NPM        map[string]json.RawMessage `json:"npm"`
			Specifiers map[string]string          `json:"specifiers"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	dl := &denoLock{rel: relTo(root, abs), abs: abs, dir: filepath.Dir(abs), npm: map[string][]string{}, imports: map[string]string{}, specifiers: doc.Specifiers}
	if dl.specifiers == nil {
		dl.specifiers = doc.Packages.Specifiers
	}
	for key := range doc.NPM {
		dl.addNPM(key)
	}
	for key := range doc.Packages.NPM {
		dl.addNPM(key)
	}
	cfg := filepath.Join(dl.dir, "deno.json")
	if b, err := os.ReadFile(cfg); err == nil {
		var conf struct {
			Imports map[string]string `json:"imports"`
		}
		if json.Unmarshal(b, &conf) == nil {
			dl.config = relTo(root, cfg)
			for _, spec := range conf.Imports {
				if name, rng, ok := parseNPMSpecifier(spec); ok {
					dl.imports[name] = rng
				}
			}
		}
	}
	return dl, nil
}

// addNPM records a lock key "name@version" (a scoped "@scope/name@version";
// a peer suffix "_peer@x" after the version is dropped).
func (d *denoLock) addNPM(key string) {
	at := strings.LastIndex(key, "@")
	if at <= 0 {
		return
	}
	name, version := key[:at], key[at+1:]
	if i := strings.Index(name[1:], "@") + 1; i > 0 { // "pkg@1.0.0_peer@2.0.0", "@s/pkg@1.0.0_@s/peer@2.0.0"
		name, version = key[:i], strings.SplitN(key[i+1:], "_", 2)[0]
	} else {
		version = strings.SplitN(version, "_", 2)[0]
	}
	d.npm[name] = appendUnique(d.npm[name], version)
}

// parseNPMSpecifier reads "npm:<name>[@<range>][/<subpath>]", a scoped
// name included ("npm:@std/path@^1.0.0").
func parseNPMSpecifier(spec string) (name, rng string, ok bool) {
	s, found := strings.CutPrefix(spec, "npm:")
	if !found || s == "" {
		return "", "", false
	}
	var tail string
	if strings.HasPrefix(s, "@") {
		slash := strings.Index(s, "/")
		if slash < 0 {
			return "", "", false
		}
		rest := s[slash+1:]
		end := strings.IndexAny(rest, "@/")
		if end < 0 {
			return s, "", true
		}
		name, tail = s[:slash+1+end], rest[end:]
	} else {
		end := strings.IndexAny(s, "@/")
		if end < 0 {
			return s, "", true
		}
		name, tail = s[:end], s[end:]
	}
	if r, ok := strings.CutPrefix(tail, "@"); ok {
		rng = strings.SplitN(r, "/", 2)[0]
	}
	return name, rng, true
}

// isDenoFinding reports whether an npm finding is a deno.lock's.
func isDenoFinding(f vulnscan.Finding, idx *index) bool {
	if len(idx.deno) == 0 {
		return false
	}
	if len(f.Locations) > 0 {
		for _, l := range f.Locations {
			if path.Base(l) != "deno.lock" {
				return false
			}
		}
		return true
	}
	if len(idx.lockfiles) > 0 {
		return false
	}
	for _, d := range idx.deno {
		for _, v := range d.npm[f.Package.Name] {
			if v == f.Package.Version {
				return true
			}
		}
	}
	return false
}

// resolveDeno ties a finding to the deno.json imports that pull it in.
func (p *Plan) resolveDeno(r *Result, f vulnscan.Finding, idx *index, opts Options, at int) {
	r.Ecosystem = EcosystemDeno
	name, version := f.Package.Name, f.Package.Version
	if strings.Contains(f.Package.PURL, "repository_url=") {
		r.Reason = fmt.Sprintf("%s is a jsr: package or a remote import (%s), not an npm package: no patcher for it", name, f.Package.PURL)
		return
	}
	var direct []*denoLock
	var unsupported []string
	for _, d := range idx.deno {
		if len(f.Locations) > 0 {
			matches := false
			for _, loc := range f.Locations {
				matches = matches || strings.TrimPrefix(filepath.ToSlash(loc), "/") == d.rel
			}
			if !matches {
				continue
			}
		}
		pinned := false
		for _, v := range d.npm[name] {
			pinned = pinned || v == version
		}
		if !pinned {
			continue
		}
		rng, imported := d.imports[name]
		switch {
		case imported && d.resolvesImport(name, rng, version):
			direct = append(direct, d)
		case d.config == "":
			unsupported = append(unsupported, fmt.Sprintf("%s has no deno.json beside it to import %s through: an inline npm: import is an edit of the code", d.rel, name))
		default:
			unsupported = append(unsupported, fmt.Sprintf("%s %s is transitive in %s (or its direct resolution cannot be established): Deno honours no override of a transitive npm package, so bump the dependency that pulls it in", name, version, d.rel))
		}
	}
	switch {
	case len(unsupported) > 0:
		r.Reason = strings.Join(unsupported, "; ")
		return
	case len(direct) == 0:
		r.Reason = fmt.Sprintf("no deno.lock in the tree pins %s at %s", name, version)
		return
	}
	target, err := ChooseTarget(version, f.FixedIn, opts.AllowMajor)
	if err != nil {
		r.Reason = err.Error()
		if opts.Explicit && errors.Is(err, ErrNeedsMajor) {
			p.Refuse(fmt.Sprintf("%s (%s %s): %s", f.ID, name, version, err.Error()))
		}
		return
	}
	r.Target = strings.TrimPrefix(target, "v")
	for _, d := range direct {
		r.Manifests = append(r.Manifests, d.config, d.rel)
		b := &plannedBump{eco: EcosystemDeno, manifest: d.rel, dir: d.dir, pkg: name, from: version, to: r.Target, direct: true, denoRange: d.imports[name]}
		p.planDeno(b, at)
	}
	r.Status, r.Reason = StatusBumped, ""
}

// resolvesImport uses the lock's actual resolution, not just range membership:
// even two versions within the same range can be direct and transitive copies.
func (d *denoLock) resolvesImport(name, rng, installed string) bool {
	spec := "npm:" + name
	if rng != "" {
		spec += "@" + rng
	}
	if resolved, ok := d.specifiers[spec]; ok {
		// Format 3 uses npm:name@version; later formats use just version.
		if n, v, ok := parseNPMSpecifier(resolved); ok {
			if n != name {
				return false
			}
			resolved = v
		}
		return strings.SplitN(resolved, "_", 2)[0] == installed
	}
	// Without a recorded resolution only an exact pin proves which copy
	// is direct. Tags, partial versions and ranges are ambiguous.
	return looksVersion(rng) && rng == installed
}

// rangeOperator splits "^4.17.20" into "^" and "4.17.20".
func rangeOperator(rng string) (op, version string) {
	for _, o := range []string{"^", "~"} {
		if v, ok := strings.CutPrefix(rng, o); ok {
			return o, v
		}
	}
	return "", rng
}

func looksVersion(s string) bool {
	return s != "" && strings.Trim(s, "0123456789.") == "" && strings.Count(s, ".") == 2
}

// planDeno adds b, merging it into a bump of the same package in the same
// project (the higher target wins).
func (p *Plan) planDeno(b *plannedBump, result int) {
	for _, have := range p.bumps {
		if have.eco == EcosystemDeno && have.manifest == b.manifest && have.pkg == b.pkg {
			if compareVersions(b.to, have.to) > 0 {
				have.to = b.to
			}
			have.results = appendInt(have.results, result)
			return
		}
	}
	b.results = []int{result}
	p.bumps = append(p.bumps, b)
}

// applyDeno runs `deno add` for one project's bumps, keeping each import's
// range operator.
func applyDeno(ctx context.Context, run vulnscan.Runner, bs []*plannedBump) ([][]string, []string, error) {
	first := bs[0]
	args := []string{"add"}
	for _, b := range bs {
		op, _ := rangeOperator(b.denoRange)
		args = append(args, "npm:"+b.pkg+"@"+op+b.to)
	}
	argv := append([]string{"deno"}, args...)
	var out bytes.Buffer
	if err := run(ctx, vulnscan.Command{Path: "deno", Args: args, Dir: first.dir, Stdout: &out, Stderr: &out}); err != nil {
		return [][]string{argv}, nil, fmt.Errorf("%s: %v\n%s", strings.Join(argv, " "), err, Tail(out.String(), 2000))
	}
	return [][]string{argv}, nil, nil
}
