package symbolicate

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// R8Mapping is an R8 or ProGuard mapping file (mapping.txt): what a release
// build of an Android app renamed, and where its inlined code came from.
//
//	com.example.Cart -> a.b:
//	# {"id":"sourceFile","fileName":"Cart.kt"}
//	    int total -> a
//	    1:3:void checkout(int):10:12 -> a
//	    4:4:int com.example.Money.add(int,int):5:5 -> b
//	    4:4:void pay():30 -> b
//
// A member line with an obfuscated line range maps the lines of that range to
// the original ones; consecutive lines with the same range and obfuscated
// name are one position's inline chain, the inlined callee first.
type R8Mapping struct {
	// classes by obfuscated name.
	classes map[string]*r8Class
	// original names, for "is this class the app's" without a rename.
	originals map[string]*r8Class
}

type r8Class struct {
	original, obfuscated string
	file                 string
	members              []r8Member
}

type r8Member struct {
	obfuscated string
	// The original method, with the class it was declared in when that is
	// not the mapped class (an inlined method of another class).
	class, method string
	// obfStart..obfEnd is the obfuscated line range; zero for a member
	// with none.
	obfStart, obfEnd   int
	origStart, origEnd int
	// group numbers the inline chains: members of one chain share it.
	group int
}

// ReadR8Mapping parses a mapping file. A file with no class mapping line is
// refused with ErrNotDebugFile.
func ReadR8Mapping(r io.Reader) (*R8Mapping, error) {
	m := &R8Mapping{classes: map[string]*r8Class{}, originals: map[string]*r8Class{}}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	var cur *r8Class
	group, lastKey := 0, ""
	for sc.Scan() {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "#") {
			if cur != nil {
				var meta struct {
					ID       string `json:"id"`
					FileName string `json:"fileName"`
				}
				if json.Unmarshal([]byte(strings.TrimSpace(trimmed[1:])), &meta) == nil && meta.ID == "sourceFile" {
					cur.file = meta.FileName
				}
			}
			continue
		}
		if line[0] != ' ' && line[0] != '\t' {
			// `original -> obfuscated:`
			orig, obf, ok := strings.Cut(strings.TrimSuffix(trimmed, ":"), " -> ")
			if !ok {
				cur = nil
				continue
			}
			cur = &r8Class{original: strings.TrimSpace(orig), obfuscated: strings.TrimSpace(obf)}
			m.classes[cur.obfuscated] = cur
			m.originals[cur.original] = cur
			lastKey = ""
			continue
		}
		if cur == nil {
			continue
		}
		mem, ok := parseR8Member(trimmed)
		if !ok {
			continue
		}
		key := fmt.Sprintf("%s:%d:%d", mem.obfuscated, mem.obfStart, mem.obfEnd)
		if mem.obfStart == 0 || key != lastKey {
			group++
		}
		lastKey = key
		mem.group = group
		cur.members = append(cur.members, mem)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(m.classes) == 0 {
		return nil, fmt.Errorf("%w: no `original -> obfuscated:` class line: not an R8 or ProGuard mapping file", ErrNotDebugFile)
	}
	return m, nil
}

// parseR8Member reads `[a:b:]type [class.]method(args)[:c[:d]] -> obf`. A
// field (`type name -> obf`, no parenthesis) is not a member of a stack.
func parseR8Member(s string) (r8Member, bool) {
	lhs, obf, ok := strings.Cut(s, " -> ")
	if !ok {
		return r8Member{}, false
	}
	mem := r8Member{obfuscated: strings.TrimSpace(obf)}
	open := strings.Index(lhs, "(")
	closeIdx := strings.LastIndex(lhs, ")")
	if open < 0 || closeIdx < open {
		return r8Member{}, false
	}
	head, tail := lhs[:open], lhs[closeIdx+1:]
	// head: [a:b:]returnType [class.]method
	if parts := strings.SplitN(head, ":", 3); len(parts) == 3 {
		mem.obfStart, _ = strconv.Atoi(parts[0])
		mem.obfEnd, _ = strconv.Atoi(parts[1])
		head = parts[2]
	}
	sp := strings.LastIndex(head, " ")
	if sp < 0 {
		return r8Member{}, false
	}
	qual := head[sp+1:]
	if dot := strings.LastIndex(qual, "."); dot >= 0 {
		mem.class, mem.method = qual[:dot], qual[dot+1:]
	} else {
		mem.method = qual
	}
	// tail: [:c[:d]]
	if t := strings.TrimPrefix(tail, ":"); t != tail {
		c, d, hasEnd := strings.Cut(t, ":")
		mem.origStart, _ = strconv.Atoi(c)
		mem.origEnd = mem.origStart
		if hasEnd {
			mem.origEnd, _ = strconv.Atoi(d)
		}
	} else if mem.obfStart > 0 {
		// `a:b:void m() -> x`: the lines were not changed.
		mem.origStart, mem.origEnd = mem.obfStart, mem.obfEnd
	}
	return mem, true
}

// Class is the original name of an obfuscated class, or the name itself when
// the mapping does not rename it.
func (m *R8Mapping) Class(obfuscated string) string {
	if c, ok := m.classes[obfuscated]; ok {
		return c.original
	}
	return obfuscated
}

// retrace resolves one Java frame: the original frames it stands for,
// inlined callees first. ok is false when the mapping does not name the
// frame's class.
func (m *R8Mapping) retrace(f rawFrame) ([]Frame, bool) {
	c, ok := m.classes[f.class]
	if !ok {
		return nil, false
	}
	var cands []r8Member
	for _, mem := range c.members {
		if mem.obfuscated == f.method {
			cands = append(cands, mem)
		}
	}
	// R8 rewrites every file to `SourceFile`; only sourceFile metadata says
	// what it was.
	file := c.file
	if len(cands) == 0 {
		// The class was renamed and the method was not (or is not listed).
		fr := javaFrame(c.original, f.method, file, f.line)
		return []Frame{fr}, true
	}
	// The chain at the line: members whose obfuscated range holds it. With
	// no line (or no ranges), every candidate group is possible; the first
	// is taken, as retrace does when it cannot disambiguate.
	var chain []r8Member
	if f.line > 0 {
		for _, mem := range cands {
			if mem.obfStart > 0 && f.line >= mem.obfStart && f.line <= mem.obfEnd {
				if len(chain) > 0 && chain[0].group != mem.group {
					break
				}
				chain = append(chain, mem)
			}
		}
	}
	if len(chain) == 0 {
		g := cands[0].group
		for _, mem := range cands {
			if mem.group == g {
				chain = append(chain, mem)
			}
		}
	}
	out := make([]Frame, 0, len(chain))
	for i, mem := range chain {
		class := c.original
		fileOf := file
		if mem.class != "" {
			class = mem.class
			fileOf = ""
			if oc, ok := m.originals[class]; ok {
				fileOf = oc.file
			}
		}
		fr := javaFrame(class, mem.method, fileOf, mem.originalLine(f.line))
		fr.Inlined = i < len(chain)-1
		out = append(out, fr)
	}
	return out, true
}

// originalLine maps an obfuscated line through the member's ranges.
func (mem r8Member) originalLine(line int) int {
	switch {
	case mem.origStart == 0:
		return 0
	case mem.obfStart == 0 || line < mem.obfStart:
		return mem.origStart
	case mem.origEnd-mem.origStart == mem.obfEnd-mem.obfStart:
		return mem.origStart + (line - mem.obfStart)
	}
	// A range mapped onto one original line, or onto a range of another
	// size: the original start is the best answer there is.
	return mem.origStart
}

// javaFrame is a resolved Java frame.
func javaFrame(class, method, file string, line int) Frame {
	return Frame{
		Function: class + "." + method, File: file, Line: line, Symbolicated: true,
		InApp: javaInApp(class), key: class + "#" + method,
	}
}

// javaSystemPrefixes are the packages that are never an app's own code.
var javaSystemPrefixes = []string{
	"java.", "javax.", "jdk.", "sun.", "com.sun.", "kotlin.", "kotlinx.", "android.", "androidx.",
	"com.android.", "com.google.android.", "dalvik.", "libcore.", "org.json.", "org.xmlpull.",
	"okhttp3.", "okio.", "retrofit2.", "io.opentelemetry.", "com.facebook.react.", "com.facebook.hermes.",
}

func javaInApp(class string) bool {
	for _, p := range javaSystemPrefixes {
		if strings.HasPrefix(class, p) {
			return false
		}
	}
	return true
}
