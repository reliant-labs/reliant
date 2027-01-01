package symbolicate

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
)

// SourceMap is a JavaScript source map (revision 3): what a React Native
// bundle (Metro, Hermes bytecode with a composed map) was built from.
type SourceMap struct {
	// File is the generated file the map names (index.android.bundle), when
	// it names one.
	File    string
	sources []string
	// contents are the sources' text (sourcesContent), "" when absent.
	contents []string
	names    []string
	segments []smSegment // sorted by (genLine, genCol)
}

type smSegment struct {
	genLine, genCol int // 0-based
	src             int // -1: a segment mapping to no source
	srcLine, srcCol int // 0-based
	name            int // -1: none
}

type sourceMapJSON struct {
	Version    int       `json:"version"`
	File       string    `json:"file"`
	SourceRoot string    `json:"sourceRoot"`
	Sources    []string  `json:"sources"`
	Contents   []*string `json:"sourcesContent"`
	Names      []string  `json:"names"`
	Mappings   *string   `json:"mappings"`
	Sections   []struct {
		Offset struct {
			Line   int `json:"line"`
			Column int `json:"column"`
		} `json:"offset"`
		Map json.RawMessage `json:"map"`
	} `json:"sections"`
}

// ReadSourceMap parses a source map, an index map's sections flattened. A
// document that is no source map is refused with ErrNotDebugFile.
func ReadSourceMap(b []byte) (*SourceMap, error) {
	var doc sourceMapJSON
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, fmt.Errorf("%w: not a JSON source map: %v", ErrNotDebugFile, err)
	}
	if doc.Version != 3 || (doc.Mappings == nil && doc.Sections == nil) {
		return nil, fmt.Errorf("%w: not a revision 3 source map (no version 3 with mappings or sections)", ErrNotDebugFile)
	}
	sm := &SourceMap{File: doc.File}
	if err := sm.add(doc, 0, 0); err != nil {
		return nil, err
	}
	sort.SliceStable(sm.segments, func(i, j int) bool {
		a, b := sm.segments[i], sm.segments[j]
		if a.genLine != b.genLine {
			return a.genLine < b.genLine
		}
		return a.genCol < b.genCol
	})
	return sm, nil
}

func (sm *SourceMap) add(doc sourceMapJSON, lineOff, colOff int) error {
	if doc.Sections != nil {
		for _, s := range doc.Sections {
			var sub sourceMapJSON
			if err := json.Unmarshal(s.Map, &sub); err != nil {
				return fmt.Errorf("%w: a section of the index map is not a source map: %v", ErrNotDebugFile, err)
			}
			if err := sm.add(sub, lineOff+s.Offset.Line, colOff+s.Offset.Column); err != nil {
				return err
			}
		}
		return nil
	}
	srcBase, nameBase := len(sm.sources), len(sm.names)
	for i, s := range doc.Sources {
		if doc.SourceRoot != "" && !strings.Contains(s, "://") && !strings.HasPrefix(s, "/") {
			s = strings.TrimSuffix(doc.SourceRoot, "/") + "/" + s
		}
		sm.sources = append(sm.sources, s)
		content := ""
		if i < len(doc.Contents) && doc.Contents[i] != nil {
			content = *doc.Contents[i]
		}
		sm.contents = append(sm.contents, content)
	}
	sm.names = append(sm.names, doc.Names...)
	if doc.Mappings == nil {
		return nil
	}
	genLine, src, srcLine, srcCol, name := 0, 0, 0, 0, 0
	for _, line := range strings.Split(*doc.Mappings, ";") {
		genCol := 0 // columns restart at every generated line
		for _, seg := range strings.Split(line, ",") {
			if seg == "" {
				continue
			}
			vals, err := decodeVLQ(seg)
			if err != nil {
				return fmt.Errorf("%w: mappings: %v", ErrNotDebugFile, err)
			}
			genCol += vals[0]
			s := smSegment{genLine: genLine + lineOff, genCol: genCol, src: -1, name: -1}
			if genLine == 0 {
				s.genCol += colOff
			}
			if len(vals) >= 4 {
				src += vals[1]
				srcLine += vals[2]
				srcCol += vals[3]
				s.src, s.srcLine, s.srcCol = srcBase+src, srcLine, srcCol
				if len(vals) >= 5 {
					name += vals[4]
					s.name = nameBase + name
				}
			}
			sm.segments = append(sm.segments, s)
		}
		genLine++
	}
	return nil
}

const vlqChars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"

var vlqIndex = func() [256]int {
	var t [256]int
	for i := range t {
		t[i] = -1
	}
	for i := 0; i < len(vlqChars); i++ {
		t[vlqChars[i]] = i
	}
	return t
}()

func decodeVLQ(seg string) ([]int, error) {
	var out []int
	value, shift := 0, 0
	for i := 0; i < len(seg); i++ {
		d := vlqIndex[seg[i]]
		if d < 0 {
			return nil, fmt.Errorf("invalid base64 VLQ character %q", seg[i])
		}
		value += (d & 31) << shift
		if d&32 != 0 {
			shift += 5
			continue
		}
		if value&1 != 0 {
			out = append(out, -(value >> 1))
		} else {
			out = append(out, value>>1)
		}
		value, shift = 0, 0
	}
	if shift != 0 {
		return nil, errors.New("truncated base64 VLQ")
	}
	if len(out) == 0 {
		return nil, errors.New("empty segment")
	}
	return out, nil
}

// resolve maps a generated position (0-based line and column) to its
// original source, line and column (1-based) and the function that holds it:
// the last segment at or before the column on that line. ok is false when no
// segment covers it.
//
// A map's names are the identifiers AT a position (the callee of a call, the
// Error of a throw), not the function the position is in, so the function is
// read from the original source when the map carries it (sourcesContent):
// the nearest enclosing function, method or arrow function declaration.
// Without the source the position's own name stands in, else none.
// fromSource is true when the name was read from the source ("" there means
// top-level code).
func (sm *SourceMap) resolve(line, col int) (source string, srcLine, srcCol int, name string, fromSource, ok bool) {
	i := sort.Search(len(sm.segments), func(i int) bool {
		s := sm.segments[i]
		return s.genLine > line || (s.genLine == line && s.genCol > col)
	})
	if i == 0 {
		return "", 0, 0, "", false, false
	}
	s := sm.segments[i-1]
	if s.genLine != line || s.src < 0 || s.src >= len(sm.sources) {
		return "", 0, 0, "", false, false
	}
	if content := sm.contents[s.src]; content != "" {
		name, fromSource = enclosingFunction(content, s.srcLine, s.srcCol), true
	} else if s.name >= 0 && s.name < len(sm.names) {
		name = sm.names[s.name]
	}
	return sm.sources[s.src], s.srcLine + 1, s.srcCol + 1, name, fromSource, true
}

// jsDeclRE are the declarations that open a named function body, matched
// against the text just before the body's `{` (or an arrow's `=>`).
var jsDeclRE = []*regexp.Regexp{
	// function name(...) {   async function* name<T>(...): T {
	regexp.MustCompile(`function\s*\*?\s*([A-Za-z_$][\w$]*)\s*(?:<[^>]*>)?\s*\([^()]*(?:\([^()]*\)[^()]*)*\)\s*(?::[^{]*)?$`),
	// name = (...) => {   name: async (x): T => {   const name = x => {
	regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*[:=]\s*(?:async\s*)?(?:\([^()]*(?:\([^()]*\)[^()]*)*\)|[A-Za-z_$][\w$]*)\s*(?::[^=]*)?=>\s*$`),
	// name = function (...) {
	regexp.MustCompile(`([A-Za-z_$][\w$]*)\s*[:=]\s*(?:async\s*)?function\b[^{]*$`),
	// a method: name(...) {   async name(...): T {   get name() {
	regexp.MustCompile(`(?:^|[\s;{}])(?:(?:public|private|protected|static|async|override|readonly|get|set)\s+)*\*?([A-Za-z_$][\w$]*)\s*(?:<[^>]*>)?\s*\([^()]*(?:\([^()]*\)[^()]*)*\)\s*(?::[^{;]*)?$`),
}

// jsNotFunctions are keywords a method pattern would mistake for a name.
var jsNotFunctions = map[string]bool{"if": true, "for": true, "while": true, "switch": true, "catch": true, "with": true, "return": true, "function": true}

// enclosingFunction is the name of the function that holds the 0-based
// (line, col) of src: scanning back for the `{` that opens the innermost
// enclosing block and testing the text before it, block by block outwards.
// Braces in strings and comments can mislead it; it is a reader's aid and a
// grouping key, and an unnamed position yields "".
func enclosingFunction(src string, line, col int) string {
	pos := offsetOf(src, line, col)
	if pos < 0 {
		return ""
	}
	depth := 0
	for i := pos - 1; i >= 0; i-- {
		switch src[i] {
		case '}':
			depth++
		case '{':
			if depth > 0 {
				depth--
				continue
			}
			head := src[max(0, i-300):i]
			if nl := strings.LastIndexAny(head, ";"); nl >= 0 {
				head = head[nl+1:]
			}
			head = strings.TrimRight(head, " \t\r\n")
			for _, re := range jsDeclRE {
				if m := re.FindStringSubmatch(head); m != nil && !jsNotFunctions[m[1]] {
					return m[1]
				}
			}
		}
	}
	return ""
}

// offsetOf is the byte offset of a 0-based (line, col) in src, -1 past it.
func offsetOf(src string, line, col int) int {
	off := 0
	for l := 0; l < line; l++ {
		nl := strings.IndexByte(src[off:], '\n')
		if nl < 0 {
			return -1
		}
		off += nl + 1
	}
	if off+col > len(src) {
		return -1
	}
	return off + col
}

// normalizeSource is a source path as a reader expects it: the webpack and
// Metro prefixes and the leading `./` gone.
func normalizeSource(s string) string {
	for _, p := range []string{"webpack:///", "webpack://", "file://"} {
		s = strings.TrimPrefix(s, p)
	}
	s = strings.TrimPrefix(s, "./")
	return path.Clean(s)
}

// jsInApp reports whether a resolved source is the app's own code.
func jsInApp(source string) bool {
	return source != "" && !strings.Contains(source, "node_modules/") && !strings.HasPrefix(source, "[") &&
		!strings.HasPrefix(source, "__prelude__")
}
