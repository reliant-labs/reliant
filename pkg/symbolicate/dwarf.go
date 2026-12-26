package symbolicate

import (
	"debug/dwarf"
	"path"
	"sort"
	"sync"
)

// dwarfSymbols resolves addresses of one binary to source frames through its
// DWARF: the line table gives the innermost position, the tree of
// subprograms and inlined subroutines the chain of functions inlined at it.
// A dSYM's slice (AppleImage) and an unstripped Android library (ELFImage)
// share it; each says how its addresses map to the DWARF's (a Mach-O's
// __TEXT base, a return address) before asking.
type dwarfSymbols struct {
	data *dwarf.Data
	// module names the binary in the frames it resolves.
	module string
	// inApp reports whether a resolved frame is the app's own code.
	inApp func(file string, n dieName) bool

	mu  sync.Mutex
	cus map[dwarf.Offset]*cuIndex
	// names maps a mangled linkage name to its demangled form, when the
	// upload carried them (Build reads the file's .names).
	names map[string]string
}

func newDWARFSymbols(data *dwarf.Data, module string, inApp func(string, dieName) bool) dwarfSymbols {
	return dwarfSymbols{data: data, module: module, inApp: inApp, cus: map[dwarf.Offset]*cuIndex{}}
}

// frames resolves a DWARF address to its frames, innermost (the inlined
// callee that holds the address) first; nil when no unit covers it.
func (d *dwarfSymbols) frames(pc uint64) []Frame {
	d.mu.Lock()
	defer d.mu.Unlock()
	r := d.data.Reader()
	cu, err := r.SeekPC(pc)
	if err != nil || cu == nil {
		return nil
	}
	idx, ok := d.cus[cu.Offset]
	if !ok {
		idx = indexCU(d.data, cu)
		d.cus[cu.Offset] = idx
	}
	if idx == nil {
		return nil
	}
	chain := idx.chain(pc)
	if len(chain) == 0 {
		return nil
	}
	// The innermost frame's position is the line table's at pc; each outer
	// frame's is where it called (or inlined) the frame inside it.
	file, line, col := "", 0, 0
	if idx.lines != nil {
		var le dwarf.LineEntry
		if err := idx.lines.SeekPC(pc, &le); err == nil && le.File != nil {
			file, line, col = le.File.Name, le.Line, le.Column
		}
	}
	out := make([]Frame, 0, len(chain))
	for i := len(chain) - 1; i >= 0; i-- {
		n := idx.nodes[chain[i]]
		nm := idx.name(n)
		f := Frame{
			Module: d.module, Function: d.displayName(nm), File: file, Line: line, Column: col,
			Symbolicated: true, Inlined: i > 0,
		}
		declFile := nm.declFile
		if declFile == "" {
			declFile = file
		}
		f.key = path.Base(declFile) + "#" + nm.keyName()
		f.InApp = d.inApp(file, nm)
		out = append(out, f)
		file, line, col = idx.file(n.callFile), n.callLine, n.callColumn
	}
	return out
}

// displayName is a function's name as a reader expects it: the demangled
// linkage name the upload carried, else the DWARF name qualified by its
// enclosing namespaces and types, else the linkage name.
func (d *dwarfSymbols) displayName(n dieName) string {
	if n.linkage != "" {
		if dm, ok := d.names[n.linkage]; ok && dm != "" {
			return dm
		}
	}
	if n.name != "" {
		if n.scope != "" {
			return n.scope + n.sep + n.name
		}
		return n.name
	}
	return n.linkage
}

// dieName is what names a function: its DWARF name, the names of the types
// and namespaces enclosing its declaration (joined by sep, the language's
// scope separator), and its linkage (mangled) name.
type dieName struct {
	name, scope, linkage string
	sep                  string
	declFile             string
}

// keyName uses the qualified DWARF name, which a specialization or an
// outlined copy shares with its source function (a linkage name does not).
func (n dieName) keyName() string {
	if n.name != "" {
		if n.scope != "" {
			return n.scope + n.sep + n.name
		}
		return n.name
	}
	return n.linkage
}

// fill takes from t what n lacks.
func (n dieName) fill(t dieName) dieName {
	if n.name == "" {
		n.name, n.scope, n.sep = t.name, t.scope, t.sep
	}
	if n.linkage == "" {
		n.linkage = t.linkage
	}
	if n.declFile == "" {
		n.declFile = t.declFile
	}
	return n
}

// cuIndex is the functions of one compile unit, as a tree of address ranges.
type cuIndex struct {
	nodes []dieNode
	// decls names every DIE that names something (for abstract_origin and
	// specification references).
	decls map[dwarf.Offset]dieName
	lines *dwarf.LineReader
	files []*dwarf.LineFile
	data  *dwarf.Data
}

type dieNode struct {
	ranges     [][2]uint64
	depth      int
	own        dieName
	ref        dwarf.Offset // abstract_origin or specification, 0 if none
	callFile   int
	callLine   int
	callColumn int
}

func (c *cuIndex) file(i int) string {
	if i < 0 || i >= len(c.files) || c.files[i] == nil {
		return ""
	}
	return c.files[i].Name
}

// name resolves a node's name through its abstract origin or specification.
func (c *cuIndex) name(n dieNode) dieName {
	nm := n.own
	if n.ref == 0 {
		return nm
	}
	d, ok := c.decls[n.ref]
	if !ok {
		if d, ok = c.readDecl(n.ref); !ok {
			return nm
		}
	}
	return nm.fill(d)
}

// readDecl reads a DIE outside this unit (a DW_FORM_ref_addr reference): its
// own name only, unqualified.
func (c *cuIndex) readDecl(off dwarf.Offset) (dieName, bool) {
	r := c.data.Reader()
	r.Seek(off)
	e, err := r.Next()
	if err != nil || e == nil {
		return dieName{}, false
	}
	n := dieName{linkage: linkageName(e)}
	n.name, _ = e.Val(dwarf.AttrName).(string)
	c.decls[off] = n
	return n, true
}

// chain is the indexes of the nodes whose ranges hold pc, outermost first.
func (c *cuIndex) chain(pc uint64) []int {
	var out []int
	for i, n := range c.nodes {
		for _, r := range n.ranges {
			if pc >= r[0] && pc < r[1] {
				out = append(out, i)
				break
			}
		}
	}
	// Nested ranges: depth orders them.
	sort.SliceStable(out, func(a, b int) bool { return c.nodes[out[a]].depth < c.nodes[out[b]].depth })
	return out
}

func linkageName(e *dwarf.Entry) string {
	if s, ok := e.Val(dwarf.AttrLinkageName).(string); ok {
		return s
	}
	// DW_AT_MIPS_linkage_name: what older compilers wrote.
	if s, ok := e.Val(dwarf.Attr(0x2007)).(string); ok {
		return s
	}
	return ""
}

// scopeTags are the DIEs whose names qualify the functions declared in them.
// A Swift module (DW_TAG_module) does not: Apple's tools show
// `Cart.checkout`, not `Shop.Cart.checkout`.
var scopeTags = map[dwarf.Tag]bool{
	dwarf.TagNamespace: true, dwarf.TagStructType: true, dwarf.TagClassType: true,
	dwarf.TagUnionType: true, dwarf.TagEnumerationType: true, dwarf.TagInterfaceType: true,
}

// cxxLanguages are the DW_AT_language values of C++ and Objective-C++
// units, whose names are qualified the way their tools print them
// (`shop::Cart::total`); every other language's with `.` (Swift's
// `Cart.checkout`).
var cxxLanguages = map[int64]bool{
	0x04: true, // DW_LANG_C_plus_plus
	0x11: true, // DW_LANG_ObjC_plus_plus
	0x19: true, // DW_LANG_C_plus_plus_03
	0x1a: true, // DW_LANG_C_plus_plus_11
	0x21: true, // DW_LANG_C_plus_plus_14
	0x2a: true, // DW_LANG_C_plus_plus_17
	0x2b: true, // DW_LANG_C_plus_plus_20
}

// scopeSeparator is how a unit's language joins a qualified name.
func scopeSeparator(cu *dwarf.Entry) string {
	if lang, ok := cu.Val(dwarf.AttrLanguage).(int64); ok && cxxLanguages[lang] {
		return "::"
	}
	return "."
}

// indexCU walks one compile unit and indexes its subprograms and inlined
// subroutines.
func indexCU(d *dwarf.Data, cu *dwarf.Entry) *cuIndex {
	idx := &cuIndex{decls: map[dwarf.Offset]dieName{}, data: d}
	if lr, err := d.LineReader(cu); err == nil && lr != nil {
		idx.lines = lr
		idx.files = lr.Files()
	}
	sep := scopeSeparator(cu)
	r := d.Reader()
	r.Seek(cu.Offset)
	if _, err := r.Next(); err != nil { // the unit itself
		return nil
	}
	// refs are the DIEs that take their name from another (an abstract
	// origin, a specification), resolved once every DIE is read.
	refs := map[dwarf.Offset]dwarf.Offset{}
	// scopes is the qualifier of each open parent's children.
	scopes := []string{""}
	for {
		e, err := r.Next()
		if err != nil || e == nil || e.Tag == dwarf.TagCompileUnit {
			break
		}
		if e.Tag == 0 {
			// The end of a parent's children.
			if len(scopes) > 1 {
				scopes = scopes[:len(scopes)-1]
			}
			continue
		}
		scope := scopes[len(scopes)-1]
		name, _ := e.Val(dwarf.AttrName).(string)
		n := dieName{name: name, scope: scope, sep: sep, linkage: linkageName(e)}
		if df, ok := e.Val(dwarf.AttrDeclFile).(int64); ok {
			n.declFile = idx.file(int(df))
		}
		if n.name != "" || n.linkage != "" {
			idx.decls[e.Offset] = n
		}
		var ref dwarf.Offset
		if v, ok := e.Val(dwarf.AttrAbstractOrigin).(dwarf.Offset); ok {
			ref = v
		} else if v, ok := e.Val(dwarf.AttrSpecification).(dwarf.Offset); ok {
			ref = v
		}
		if ref != 0 {
			refs[e.Offset] = ref
		}
		if e.Tag == dwarf.TagSubprogram || e.Tag == dwarf.TagInlinedSubroutine {
			if ranges, _ := d.Ranges(e); len(ranges) > 0 {
				node := dieNode{ranges: ranges, depth: len(scopes) - 1, own: n, ref: ref}
				if cf, ok := e.Val(dwarf.AttrCallFile).(int64); ok {
					node.callFile = int(cf)
				}
				if cl, ok := e.Val(dwarf.AttrCallLine).(int64); ok {
					node.callLine = int(cl)
				}
				if cc, ok := e.Val(dwarf.AttrCallColumn).(int64); ok {
					node.callColumn = int(cc)
				}
				idx.nodes = append(idx.nodes, node)
			}
		}
		if e.Children {
			child := scope
			if scopeTags[e.Tag] && name != "" {
				if child != "" {
					child += sep
				}
				child += name
			}
			scopes = append(scopes, child)
		}
	}
	// A DIE that refers on (an inlined subroutine to its abstract origin, that
	// to its declaration's specification) takes what it lacks from the DIE it
	// refers to. Chains are short; a few rounds settle every one of them.
	for round := 0; round < 4; round++ {
		changed := false
		for off, ref := range refs {
			target, ok := idx.decls[ref]
			if !ok {
				continue
			}
			own := idx.decls[off]
			merged := own.fill(target)
			if merged != own {
				idx.decls[off] = merged
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return idx
}
