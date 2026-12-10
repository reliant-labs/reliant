package manifest

import (
	"fmt"
	"strings"
)

// McpParamStep is one step of an mcp.tools.<tool>.params path: a property
// name, and whether the path then steps into that property's array items.
type McpParamStep struct {
	Name  string
	Items bool
}

// ParseMcpParamPath parses a param override's key: property names joined by
// ".", where a name followed by "[]" steps into that array's items
// ("attachments[].content" is attachments, its items, then content). The last
// step names the property overridden and never steps into items.
func ParseMcpParamPath(path string) ([]McpParamStep, error) {
	if path == "" {
		return nil, fmt.Errorf("param path is empty")
	}
	parts := strings.Split(path, ".")
	steps := make([]McpParamStep, 0, len(parts))
	for i, p := range parts {
		s := McpParamStep{Name: p}
		if name, ok := strings.CutSuffix(p, "[]"); ok {
			s = McpParamStep{Name: name, Items: true}
		}
		switch {
		case s.Name == "":
			return nil, fmt.Errorf("param path %q: empty property name", path)
		case strings.ContainsAny(s.Name, "[]"):
			return nil, fmt.Errorf("param path %q: %q is not a property name (\"[]\" only ends one)", path, p)
		case s.Items && i == len(parts)-1:
			return nil, fmt.Errorf("param path %q must end at a property, not an array's items", path)
		}
		steps = append(steps, s)
	}
	return steps, nil
}
