package cli

// What one evaluation of an env's KCL reads, worked out before it runs, so
// the evaluation cache (kcl_eval_cache.go) can key a result by it.
//
// The input set is the env's own: every .k file its directory reaches through
// imports (the [forge_projects] ones included, resolved again on every call),
// and every file those files read. It is taken from KCL's own parse of each
// file, never from its text, so a field named key_file is not a file read.
//
// FAIL CLOSED. Anything this file does not recognise is a refusal: the
// evaluation runs and nothing is shared. A refusal says why, in the words the
// deploy prints at its end.
//
// A PATH IS FIXED TEXT, or the evaluation is not shared: literals, constants,
// file.modpath() and file.workdir(), with no ".." in them. A computed piece can
// lead anywhere, and no scan of the source finds out where: the value may come
// from a decoded file or a -D option.
//
// THE ONE EXCEPTION is a name that cannot leave its directory:
//
//	lambda name: str -> str { file.read("alerts/" + name.replace("/", "") + ".sql") }
//
// Without a "/" the piece stays inside one path segment, and the fixed ".sql"
// keeps that segment from being "..". It covers everything below alerts/. The
// parameter must be typed str: KCL then refuses any other value, and a dict
// could bring a replace of its own. Not on Windows, where a backslash separates too.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"

	"github.com/reliant-labs/forge/internal/adminserve"
	"github.com/reliant-labs/forge/internal/devstack"
	"github.com/reliant-labs/forge/internal/kclmod"
	"github.com/reliant-labs/forge/internal/kclplugin"
	"github.com/reliant-labs/forge/internal/kclprojects"
	"github.com/reliant-labs/forge/internal/kclrender"
	"github.com/reliant-labs/forge/internal/kubeconfig"
)

// A directory a computed path covers may hold this much; past it, checking
// would cost more than evaluating.
const (
	kclInputsMaxFiles = 5000
	kclInputsMaxBytes = 64 << 20
)

// ─── What one file does ─────────────────────────────────────────────────────

// kclFileFacts is what one .k file imports and reads: a pure function of its
// content.
type kclFileFacts struct {
	imports []string // as written: "lib.env", "..lib", "file"
	reads   []kclPathRead
	// binds counts how often each name is bound anywhere in the file. A name
	// is a constant only when its whole package binds it once.
	binds map[string]int
	// refuse is why no result that includes this file can be shared.
	refuse string
}

// kclPathRead is one path a file function is given.
type kclPathRead struct {
	path  string   // the path, or what every path it can be begins with
	exact bool     // path is all of it
	names []string // the constants path was read from
}

// Stand-ins for file.modpath() and file.workdir() at the start of a path.
const (
	kclModpathToken = "\x00modpath"
	kclWorkdirToken = "\x00workdir"
)

// kclNamePiece stands in a path for a piece without a "/" (kclFactsWalker.isName).
const kclNamePiece = "\x01"

// kclNameStaysInside: a name without a "/" cannot leave its directory. Tests
// set it to cover both answers on every system.
var kclNameStaysInside = runtime.GOOS != "windows"

// kclPureFuncs are the functions of the KCL system modules that depend on
// their arguments alone. nil: every function of the module does. Whatever is
// missing here is a refusal: the clock, crypto.uuid, a DNS lookup, file.abs
// (it fails for a path that does not exist).
var kclPureFuncs = map[string][]string{
	"base32": nil, "base64": nil, "collection": nil, "manifests": nil, "math": nil,
	"regex": nil, "runtime": nil, "template": nil, "units": nil,
	"crypto":   {"md5", "sha1", "sha224", "sha256", "sha384", "sha512", "blake3"},
	"datetime": {"validate"},
	"file":     {"modpath", "workdir"},
	"json":     {"decode", "encode", "validate"},
	"net": {"CIDR_host", "CIDR_netmask", "CIDR_subnet", "CIDR_subnets", "IP_string", "is_IP", "is_IPv4", "is_IPv6",
		"is_IP_in_CIDR", "join_host_port", "parse_CIDR", "parse_IP", "split_host_port", "to_IP4", "to_IP6"},
	"yaml": {"decode", "decode_all", "encode", "encode_all", "validate"},
}

// kclPathFuncs are the file functions whose answer is the state of the path
// they are given. Not size: a directory has one too.
var kclPathFuncs = []string{"exists", "glob", "read", "readbase64"}

// kclGlobMeta starts the part of a file.glob pattern that is not a plain path.
const kclGlobMeta = `*?[{\`

const kclForgePlugin = "kcl_plugin.forge"

type kclFactsWalker struct {
	facts   *kclFileFacts
	modules map[string]string         // name in this file -> system or plugin module
	consts  map[string]map[string]any // name -> the one value assigned to it
	imports map[string]bool           // every name an import binds
	strs    map[string]bool           // the str parameters of the lambdas around the node being walked
}

func (w *kclFactsWalker) refuse(format string, args ...any) {
	if w.facts.refuse == "" {
		w.facts.refuse = fmt.Sprintf(format, args...)
	}
}

// kclFactsOf parses src and reads its facts. An error is a file KCL's parser
// rejects.
func kclFactsOf(src string) (*kclFileFacts, error) {
	a, err := parseKCLForEdit(src)
	if err != nil {
		return nil, err
	}
	body, _ := kclPlain(a.body).([]any)
	w := &kclFactsWalker{
		facts:   &kclFileFacts{binds: map[string]int{}},
		modules: map[string]string{},
		consts:  map[string]map[string]any{},
		imports: map[string]bool{},
	}
	for _, s := range body {
		n, _ := s.(map[string]any)
		if kclType(n) != "Import" {
			continue
		}
		raw, _ := n["rawpath"].(string)
		name, _ := n["name"].(string)
		w.facts.imports = append(w.facts.imports, raw)
		w.imports[name] = true
		if _, system := kclPureFuncs[raw]; system || strings.HasPrefix(raw, "kcl_plugin.") {
			w.modules[name] = raw
		}
	}
	w.bind(body, false)
	w.walk(body, "")
	return w.facts, nil
}

// kclPlain is an AST value without its position wrappers.
func kclPlain(v any) any {
	switch t := v.(type) {
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = kclPlain(x)
		}
		return out
	case map[string]any:
		if inner, ok := t["node"]; ok {
			if _, positioned := t["line"]; positioned {
				return kclPlain(inner)
			}
		}
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = kclPlain(x)
		}
		return out
	}
	return v
}

// kclPlainNames is an identifier's dotted names, position wrappers removed.
func kclPlainNames(v any) []string {
	n, _ := v.(map[string]any)
	list, _ := n["names"].([]any)
	out := make([]string, 0, len(list))
	for _, x := range list {
		s, _ := x.(string)
		out = append(out, s)
	}
	return out
}

// bind counts every name the file binds, and keeps the values that can be
// constants. A name in a schema's body is never one: an instance may set it.
func (w *kclFactsWalker) bind(v any, inSchema bool) {
	if list, ok := v.([]any); ok {
		for _, x := range list {
			w.bind(x, inSchema)
		}
		return
	}
	n, ok := v.(map[string]any)
	if !ok {
		return
	}
	one := func(name string) {
		if name != "" {
			w.facts.binds[name]++
		}
	}
	first := func(ident any) {
		if names := kclPlainNames(ident); len(names) > 0 {
			one(names[0])
		}
	}
	switch kclType(n) {
	case "Assign":
		targets, _ := n["targets"].([]any)
		for _, t := range targets {
			target, _ := t.(map[string]any)
			name, _ := target["name"].(string)
			one(name)
			paths, _ := target["paths"].([]any)
			if value, ok := n["value"].(map[string]any); ok && len(paths) == 0 && !inSchema {
				w.consts[name] = value
			}
		}
	case "AugAssign":
		target, _ := n["target"].(map[string]any)
		name, _ := target["name"].(string)
		one(name)
	case "Unification":
		first(n["target"])
	case "SchemaAttr":
		name, _ := n["name"].(string)
		one(name)
	case "Schema":
		// The statement, not the expression: only it has a body.
		if _, ok := n["body"]; ok {
			inSchema = true
		}
	case "Config":
		items, _ := n["items"].([]any)
		for _, it := range items {
			item, _ := it.(map[string]any)
			if key, _ := item["key"].(map[string]any); kclType(key) == "Identifier" {
				first(key)
			}
		}
	}
	// A lambda's or a schema's parameters, a comprehension's and a
	// quantifier's variables.
	if params, ok := n["args"].(map[string]any); ok {
		list, _ := params["args"].([]any)
		for _, p := range list {
			first(p)
		}
	}
	for _, key := range []string{"targets", "variables"} {
		list, _ := n[key].([]any)
		for _, x := range list {
			first(x)
		}
	}
	for _, x := range n {
		w.bind(x, inSchema)
	}
}

// walk reads the module functions a file uses. role is what v is to its
// parent: "func" of a call, "key" of a config entry.
func (w *kclFactsWalker) walk(v any, role string) {
	if list, ok := v.([]any); ok {
		for _, x := range list {
			w.walk(x, "")
		}
		return
	}
	n, ok := v.(map[string]any)
	if !ok {
		return
	}
	switch kclType(n) {
	case "Import":
		return
	case "Identifier":
		w.identifier(kclPlainNames(n), role)
		return
	case "Call":
		w.call(n)
	case "Lambda":
		w.walk(n["args"], "") // the defaults do not see the parameters
		outer := w.strs
		w.strs = w.strParams(n)
		w.walk(n["body"], "")
		w.strs = outer
		return
	}
	for k, x := range n {
		r := ""
		if k == "key" || (k == "func" && kclType(n) == "Call") {
			r = k
		}
		w.walk(x, r)
	}
}

// identifier judges one use of a name that may be a module.
func (w *kclFactsWalker) identifier(names []string, role string) {
	if len(names) == 0 || (role == "key" && len(names) == 1) {
		return
	}
	module, ok := w.modules[names[0]]
	if !ok {
		return
	}
	pure, system := kclPureFuncs[module]
	if system && pure == nil {
		return
	}
	if len(names) == 1 {
		w.refuse("it passes the module %s along", module)
		return
	}
	fn := names[1]
	switch {
	case system && slices.Contains(pure, fn):
	case module == "file" && slices.Contains(kclPathFuncs, fn) && role == "func":
		// call reads the path.
	case module == kclForgePlugin && kclplugin.MethodInputs(fn) == kclplugin.InputsStable:
	default:
		w.refuse("it uses %s.%s", module, fn)
	}
}

// strParams is w.strs inside a lambda: a parameter declared str, and bound to
// nothing else anywhere in the lambda, holds a str there.
func (w *kclFactsWalker) strParams(lambda map[string]any) map[string]bool {
	inside := &kclFactsWalker{facts: &kclFileFacts{binds: map[string]int{}}, consts: map[string]map[string]any{}}
	inside.bind(lambda, false)
	out := map[string]bool{}
	for name, trusted := range w.strs {
		out[name] = trusted && inside.facts.binds[name] == 0
	}
	params, _ := lambda["args"].(map[string]any)
	names, _ := params["args"].([]any)
	types, _ := params["ty_list"].([]any)
	for i, p := range names {
		id := kclPlainNames(p)
		if i >= len(types) || len(id) != 1 {
			continue
		}
		ty, _ := types[i].(map[string]any)
		basic, _ := ty["value"].(string)
		out[id[0]] = kclType(ty) == "Basic" && basic == "Str" && inside.facts.binds[id[0]] == 1 && !w.imports[id[0]]
	}
	return out
}

// isName reports a call name.replace("/", "") on a str parameter.
func (w *kclFactsWalker) isName(call map[string]any) bool {
	fn, _ := call["func"].(map[string]any)
	id := kclPlainNames(fn)
	args, _ := call["args"].([]any)
	keywords, _ := call["keywords"].([]any)
	if kclType(fn) != "Identifier" || len(id) != 2 || id[1] != "replace" || !w.strs[id[0]] || len(args) != 2 || len(keywords) != 0 {
		return false
	}
	for i, want := range []string{"/", ""} {
		lit, _ := args[i].(map[string]any)
		if s, ok := lit["value"].(string); kclType(lit) != "StringLit" || !ok || s != want {
			return false
		}
	}
	return true
}

// call records the path a file function is given.
func (w *kclFactsWalker) call(n map[string]any) {
	fn, _ := n["func"].(map[string]any)
	names := kclPlainNames(fn)
	if kclType(fn) != "Identifier" || len(names) != 2 || w.modules[names[0]] != "file" || !slices.Contains(kclPathFuncs, names[1]) {
		return
	}
	args, _ := n["args"].([]any)
	keywords, _ := n["keywords"].([]any)
	if len(args) != 1 || len(keywords) != 0 {
		w.refuse("it calls file.%s with arguments forge does not read", names[1])
		return
	}
	r := kclPathRead{exact: true}
	p, fixed := w.text(args[0], &r.names, 0)
	piece := strings.Index(p, kclNamePiece)
	switch {
	case !fixed || (piece >= 0 && (names[1] == "glob" || !kclNameStaysInside)):
		w.refuse("%s", kclUnknownPath)
		return
	case strings.LastIndexByte(p, 0) > 0 || strings.Contains(p, `\`):
		w.refuse("it reads a file at a path forge does not understand")
		return
	}
	for _, seg := range strings.Split(p, "/") {
		switch {
		case seg == "..":
			w.refuse(`it reads a file at a path with ".."`)
			return
		case names[1] == "glob" && strings.HasPrefix(seg, ".") && strings.ContainsAny(seg, kclGlobMeta):
			w.refuse(`it uses file.glob with a pattern that can match ".."`)
			return
		case strings.Contains(seg, kclNamePiece) && strings.Trim(seg, "."+kclNamePiece) == "":
			w.refuse("%s", kclUnknownPath)
			return
		}
	}
	if names[1] == "glob" {
		if i := strings.IndexAny(p, kclGlobMeta); i >= 0 {
			p = p[:i]
		}
		r.exact = false
	} else if piece >= 0 {
		p, r.exact = p[:strings.LastIndex(p[:piece], "/")+1], false
	}
	r.path = p
	w.facts.reads = append(w.facts.reads, r)
}

const kclUnknownPath = "it reads a file at a path only the evaluation knows"

// text is the path v spells; ok is false when the file does not state all of
// it, kclNamePiece aside. names collects the constants it used.
func (w *kclFactsWalker) text(v any, names *[]string, depth int) (s string, ok bool) {
	n, _ := v.(map[string]any)
	if depth > 16 {
		return "", false
	}
	switch kclType(n) {
	case "StringLit":
		s, ok = n["value"].(string)
		return s, ok
	case "Paren":
		return w.text(n["expr"], names, depth+1)
	case "FormattedValue":
		if spec, _ := n["format_spec"].(string); spec != "" {
			return "", false
		}
		return w.text(n["value"], names, depth+1)
	case "Identifier":
		id := kclPlainNames(n)
		if len(id) != 1 {
			return "", false
		}
		value, ok := w.consts[id[0]]
		if !ok {
			return "", false
		}
		*names = append(*names, id[0])
		// The constant may be set outside the lambda that reads it, where the
		// parameter's name is something else.
		strs := w.strs
		w.strs = nil
		defer func() { w.strs = strs }()
		return w.text(value, names, depth+1)
	case "Binary":
		if op, _ := n["op"].(string); op != "Add" {
			return "", false
		}
		left, ok := w.text(n["left"], names, depth+1)
		if !ok {
			return "", false
		}
		right, ok := w.text(n["right"], names, depth+1)
		return left + right, ok
	case "JoinedString":
		values, _ := n["values"].([]any)
		for _, x := range values {
			part, ok := w.text(x, names, depth+1)
			if !ok {
				return "", false
			}
			s += part
		}
		return s, true
	case "Call":
		if w.isName(n) {
			return kclNamePiece, true
		}
		fn, _ := n["func"].(map[string]any)
		id := kclPlainNames(fn)
		args, _ := n["args"].([]any)
		if kclType(fn) != "Identifier" || len(id) != 2 || w.modules[id[0]] != "file" {
			return "", false
		}
		switch {
		case id[1] == "modpath" && len(args) == 0:
			return kclModpathToken, true
		case id[1] == "workdir" && len(args) == 0:
			return kclWorkdirToken, true
		}
	}
	return "", false
}

// ─── What an env reaches ────────────────────────────────────────────────────

// kclUnit is files KCL evaluates as one package: a directory's, or the one
// file an import names.
type kclUnit struct {
	files []string
	root  string // the package root its absolute imports resolve against
	base  string // links are refused below this directory
}

// kclInputSet hashes an evaluation's inputs.
type kclInputSet struct {
	project string
	home    string // the env's KCL package root
	facts   func(src string) (*kclFileFacts, error)

	h            hash.Hash
	files, bytes int
	plain        map[string]bool // directories checked not to be links
	external     map[string]kclprojects.Resolved
}

// kclEnvFingerprint is a digest of everything the evaluation of source reads,
// or the reason forge cannot tell. source is an env's directory in project.
func kclEnvFingerprint(ctx context.Context, project, source string, facts func(string) (*kclFileFacts, error), log func(string)) (string, error) {
	home := kclmod.FindRoot(source)
	if home == "" || !kclWithin(project, home) || !kclWithin(home, source) {
		return "", errors.New("the project has no kcl.mod above the env")
	}
	// Forge evaluates with file paths relative to the project. A user's own
	// KCL_FILE_SCOPE changes what every path means (kclplugin's filescope.go).
	if scope := os.Getenv("KCL_FILE_SCOPE"); scope != "" && scope != "off" {
		return "", errors.New("KCL_FILE_SCOPE is set")
	}
	s := &kclInputSet{project: project, home: home, facts: facts, h: sha256.New(),
		plain: map[string]bool{}, external: map[string]kclprojects.Resolved{}}
	if err := s.manifests(); err != nil {
		return "", err
	}
	imports, err := kclprojects.ResolveWith(ctx, home, kclprojects.Options{Log: log})
	if err != nil {
		return "", errors.New("a [forge_projects] import does not resolve")
	}
	for _, r := range imports {
		s.external[r.Name] = r
		fmt.Fprintf(s.h, "import %q %q %q %q %q\n", r.Name, r.Dir, r.Version, r.ResolvedCommit, r.ForgePin)
		if _, err := s.file(r.ModuleDir, filepath.Join(r.Dir, kclmod.FileName)); err != nil {
			return "", err
		}
	}

	entry, err := s.dirUnit(source, home, project)
	if err != nil {
		return "", err
	}
	if len(entry.files) == 0 {
		return "", errors.New("the env is not a directory of .k files")
	}
	queue, seen := []kclUnit{entry}, map[string]bool{}
	var below []string
	for len(queue) > 0 {
		u := queue[0]
		queue = queue[1:]
		key := strings.Join(u.files, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		binds := map[string]int{}
		all := make([]*kclFileFacts, len(u.files))
		for i, f := range u.files {
			src, err := s.file(u.base, f)
			if err != nil {
				return "", err
			}
			if all[i], err = s.facts(string(src)); err != nil {
				return "", fmt.Errorf("%s does not parse", s.name(f))
			}
			for name, n := range all[i].binds {
				binds[name] += n
			}
		}
		for i, f := range u.files {
			facts := all[i]
			if facts.refuse != "" {
				return "", fmt.Errorf("%s: %s", s.name(f), facts.refuse)
			}
			for _, r := range facts.reads {
				for _, name := range r.names {
					if binds[name] != 1 {
						return "", fmt.Errorf("%s: it reads a file at a path that is not constant", s.name(f))
					}
				}
				p, err := s.resolvePath(u, r)
				if err != nil {
					return "", fmt.Errorf("%s: %w", s.name(f), err)
				}
				if !r.exact {
					below = append(below, p)
				} else if _, err := s.file(s.project, p); err != nil {
					return "", err
				}
			}
			for _, imp := range facts.imports {
				next, err := s.resolveImport(u, f, imp)
				if err != nil {
					return "", err
				}
				queue = append(queue, next...)
			}
		}
	}
	slices.Sort(below)
	for _, p := range slices.Compact(below) {
		if err := s.prefix(p); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(s.h.Sum(nil)), nil
}

// manifests covers the files that decide how the package is compiled, and
// refuses what makes KCL read files no import names.
func (s *kclInputSet) manifests() error {
	data, err := s.file(s.project, filepath.Join(s.home, kclmod.FileName))
	if err != nil {
		return err
	}
	var mod struct {
		Dependencies map[string]any `toml:"dependencies"`
		Profile      map[string]any `toml:"profile"`
	}
	if _, err := toml.Decode(string(data), &mod); err != nil {
		return errors.New("kcl.mod does not parse")
	}
	if len(mod.Dependencies) != 0 {
		return errors.New("kcl.mod has [dependencies]")
	}
	if len(mod.Profile) != 0 {
		return errors.New("kcl.mod has a [profile]")
	}
	if data, err = s.file(s.project, filepath.Join(s.home, "kcl.yaml")); err != nil {
		return err
	} else if data != nil {
		return errors.New("the package has a kcl.yaml")
	}
	for _, f := range []string{filepath.Join(s.home, "kcl.mod.lock"), filepath.Join(s.project, defaultProjectConfigFile)} {
		if _, err := s.file(s.project, f); err != nil {
			return err
		}
	}
	return nil
}

// resolveImport is every place KCL could read an import from. Which of them
// it prefers does not matter: all are covered, the absent ones as absent.
func (s *kclInputSet) resolveImport(u kclUnit, file, raw string) ([]kclUnit, error) {
	type place struct{ path, root, base string }
	var places []place
	if rel := strings.TrimLeft(raw, "."); rel != raw {
		dir := filepath.Dir(file)
		for range len(raw) - len(rel) - 1 {
			dir = filepath.Dir(dir)
		}
		if !kclWithin(u.root, dir) {
			return nil, fmt.Errorf("%s: it imports %s from outside its package", s.name(file), raw)
		}
		places = append(places, place{filepath.Join(dir, filepath.Join(strings.Split(rel, ".")...)), u.root, u.base})
	} else {
		segs := strings.Split(raw, ".")
		local := filepath.Join(u.root, filepath.Join(segs...))
		_, system := kclPureFuncs[raw]
		if system || segs[0] == "kcl_plugin" || segs[0] == "forge" {
			// KCL's own module, or the one this binary supplies: nothing to
			// cover, unless the project has something of the same name.
			for _, p := range []string{filepath.Join(u.root, segs[0]), filepath.Join(u.root, segs[0]+".k")} {
				if _, err := os.Lstat(p); err == nil {
					return nil, fmt.Errorf("%s has the name of a built-in module", s.name(p))
				}
			}
			return nil, nil
		}
		places = append(places, place{local, u.root, u.base})
		if r, ok := s.external[segs[0]]; ok {
			places = append(places, place{filepath.Join(r.Dir, filepath.Join(segs[1:]...)), r.Dir, r.ModuleDir})
		}
	}
	var out []kclUnit
	for _, p := range places {
		if data, err := s.file(p.base, p.path+".k"); err != nil {
			return nil, err
		} else if data != nil {
			out = append(out, kclUnit{files: []string{p.path + ".k"}, root: p.root, base: p.base})
		}
		dir, err := s.dirUnit(p.path, p.root, p.base)
		if err != nil {
			return nil, err
		}
		if len(dir.files) > 0 {
			out = append(out, dir)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: forge does not find its import %s", s.name(file), raw)
	}
	return out, nil
}

// dirUnit is a directory's .k files. A directory that does not exist has none.
func (s *kclInputSet) dirUnit(dir, root, base string) (kclUnit, error) {
	u := kclUnit{root: root, base: base}
	if err := s.noLinks(base, dir); err != nil {
		return u, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !kclAbsent(err) {
		return u, err
	}
	for _, e := range entries {
		if !e.IsDir() && filepath.Ext(e.Name()) == ".k" {
			u.files = append(u.files, filepath.Join(dir, e.Name()))
		}
	}
	fmt.Fprintf(s.h, "package %q %q\n", dir, u.files)
	return u, nil
}

// resolvePath is where a read's path leads. One that is not exact keeps its
// trailing separator.
func (s *kclInputSet) resolvePath(u kclUnit, r kclPathRead) (string, error) {
	base, p := s.project, r.path
	if rest, ok := strings.CutPrefix(p, kclWorkdirToken); ok {
		p = rest
	} else if rest, ok := strings.CutPrefix(p, kclModpathToken); ok {
		if u.root != s.home {
			return "", errors.New("an imported project reads files by file.modpath()")
		}
		base, p = s.home, rest
	} else if path.IsAbs(p) || filepath.IsAbs(filepath.FromSlash(p)) {
		return "", errors.New("it reads a file at an absolute path")
	}
	// After modpath() or workdir() the path goes on with a separator.
	if p != r.path && p != "" && !strings.HasPrefix(p, "/") {
		return "", errors.New("it reads a file at a path forge does not understand")
	}
	if !r.exact && !strings.Contains(p, "/") {
		return "", errors.New(kclUnknownPath)
	}
	out := filepath.Join(base, filepath.FromSlash(p))
	if !r.exact && strings.HasSuffix(p, "/") {
		out += string(filepath.Separator)
	}
	return out, nil
}

// prefix covers every file whose path begins with p.
func (s *kclInputSet) prefix(p string) error {
	dir, start := filepath.Split(p)
	dir = filepath.Clean(dir)
	fmt.Fprintf(s.h, "below %q\n", p)
	if err := s.noLinks(s.project, dir); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if kclAbsent(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), start) {
			continue
		}
		err := filepath.WalkDir(filepath.Join(dir, e.Name()), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				fmt.Fprintf(s.h, "dir %q\n", path)
				return nil
			}
			_, err = s.file(s.project, path)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// file covers one path as it is now: its content, a directory, or absent. The
// content is nil for the last two.
func (s *kclInputSet) file(base, p string) ([]byte, error) {
	if err := s.noLinks(base, p); err != nil {
		return nil, err
	}
	info, err := os.Lstat(p)
	if kclAbsent(err) {
		fmt.Fprintf(s.h, "absent %q\n", p)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		fmt.Fprintf(s.h, "dir %q\n", p)
		return nil, nil
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", s.name(p))
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	s.files++
	s.bytes += len(data)
	if s.files > kclInputsMaxFiles || s.bytes > kclInputsMaxBytes {
		return nil, errors.New("the declaration can read too many files to check")
	}
	fmt.Fprintf(s.h, "file %q %x\n", p, sha256.Sum256(data))
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

// noLinks refuses a path that goes through a symlink below base: what the
// link leads to is not what the path names.
func (s *kclInputSet) noLinks(base, p string) error {
	rel, err := filepath.Rel(base, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s is outside the project", s.name(p))
	}
	cur := base
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		cur = filepath.Join(cur, seg)
		if cur == base || s.plain[cur] {
			continue
		}
		info, err := os.Lstat(cur)
		if kclAbsent(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return fmt.Errorf("%s is a link", s.name(cur))
		}
		if info.IsDir() {
			s.plain[cur] = true
		}
	}
	return nil
}

// name is p as a refusal names it.
func (s *kclInputSet) name(p string) string {
	if kclWithin(s.project, p) {
		if rel, err := filepath.Rel(s.project, p); err == nil {
			return filepath.ToSlash(rel)
		}
	}
	return filepath.ToSlash(p)
}

func kclWithin(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// kclAbsent reports a path that names nothing, one below a file included.
func kclAbsent(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// ─── What forge adds to every evaluation ────────────────────────────────────

// kclHostInputs is what an evaluation takes from outside the project's KCL:
// the bindings kclrender adds by itself, the files forge's own plugin
// functions read, and the environment.
func kclHostInputs(project, source string) string {
	h := sha256.New()
	state := func(p string) {
		data, err := os.ReadFile(p)
		fmt.Fprintf(h, "%q %t %x\n", p, err == nil, sha256.Sum256(data))
	}
	state(filepath.Join(source, kclrender.PreviewMarkerFile))
	state(devstack.RegistryPath(project))
	state(devstack.HostPortsPath(project))
	if home := kclmod.FindRoot(source); home != "" {
		state(filepath.Join(home, "kcl.yaml"))
	}
	fmt.Fprintf(h, "%q %q\n", kubeconfig.DefaultPath(), adminserve.DArg(project))
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool {
		// Loading the KCL runtime sets these two in this process.
		if kv == "KCL_FILE_SCOPE=off" || strings.HasPrefix(kv, "KCL_LIB_HOME=") {
			return true
		}
		return !strings.HasPrefix(kv, "KCL_") && !strings.HasPrefix(kv, "FORGE_") && !strings.HasPrefix(kv, "GO")
	})
	slices.Sort(env)
	fmt.Fprintf(h, "%q\n", env)
	return hex.EncodeToString(h.Sum(nil))
}
