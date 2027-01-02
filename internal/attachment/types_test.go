// Copyright (c) 2027 Reliant Labs
package attachment

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

// A type added to the constants and not to Types would go untested on every
// path that saves attachments.
func TestTypesListsEveryDeclaredType(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "filetypes.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	listed := map[string]bool{}
	for _, typ := range Types() {
		listed[string(typ)] = true
	}
	declared := 0
	ast.Inspect(file, func(n ast.Node) bool {
		spec, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		if typ, ok := spec.Type.(*ast.Ident); !ok || typ.Name != "AttachmentType" {
			return true
		}
		for _, v := range spec.Values {
			value, err := strconv.Unquote(v.(*ast.BasicLit).Value)
			if err != nil {
				t.Fatal(err)
			}
			declared++
			if !listed[value] {
				t.Errorf("Types() does not list %q", value)
			}
		}
		return true
	})
	if declared != len(Types()) {
		t.Errorf("%d types declared, Types() lists %d", declared, len(Types()))
	}
}

func TestSupportedExtensionsNamesVideos(t *testing.T) {
	supported := ", " + SupportedExtensions() + ","
	for ext := range VideoExtensions {
		if !strings.Contains(supported, ", "+ext+",") {
			t.Errorf("SupportedExtensions() leaves out %s", ext)
		}
	}
}
