package licensegate

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Component is one package of an SBOM, with what the license judgement reads.
type Component struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	PURL    string `json:"purl,omitempty"`
	// Type is syft's package type (go-module, npm, python, swift,
	// github-action, ...), "" when the SBOM records none.
	Type string `json:"type,omitempty"`
	// Licenses are the license ids, names or expressions the SBOM records
	// for it, as written; empty when it records none.
	Licenses []string `json:"licenses,omitempty"`
	// Locations are the files it was found in, sorted.
	Locations []string `json:"locations,omitempty"`
}

// Expression is the component's licenses as one SPDX expression: the one
// it records, or every one it records joined by AND (each is a license the
// package is under, so each must be acceptable). "" when it records none.
func (c Component) Expression() string {
	switch len(c.Licenses) {
	case 0:
		return ""
	case 1:
		return c.Licenses[0]
	}
	parts := make([]string, len(c.Licenses))
	for i, license := range c.Licenses {
		parts[i] = "(" + license + ")"
	}
	return strings.Join(parts, " AND ")
}

// redistributed reports whether the component is something the project
// redistributes. A workflow's `uses:` (syft's github-action and
// github-action-workflow packages) is not: its license is not the project's
// concern.
func (c Component) redistributed() bool {
	return c.Type != "github-action" && c.Type != "github-action-workflow"
}

// cdxDocument is the part of a CycloneDX JSON document syft writes that this
// package reads.
type cdxDocument struct {
	BOMFormat  string         `json:"bomFormat"`
	Components []cdxComponent `json:"components"`
}

type cdxComponent struct {
	Type       string        `json:"type"`
	Name       string        `json:"name"`
	Version    string        `json:"version"`
	PURL       string        `json:"purl"`
	Licenses   []cdxLicense  `json:"licenses"`
	Properties []cdxProperty `json:"properties"`
	BOMRef     string        `json:"bom-ref"`
	// Components are the components nested under this one (CycloneDX
	// component.components), to any depth.
	Components []cdxComponent `json:"components"`
}

type cdxLicense struct {
	License *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"license"`
	Expression string `json:"expression"`
}

type cdxProperty struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ParseCycloneDX reads the packages of a CycloneDX JSON SBOM: the root
// components and every component nested under one (component.components, to
// any depth), parents before their children, each level in document order.
// Components that are not packages (syft lists each manifest it read as a
// `file` component) are left out, but what a `file` component contains is
// still read: the file is left out, not its children. A license entry is
// read as its expression, else its SPDX id, else its free-text name.
//
// A component that appears more than once with the same non-empty bom-ref
// and reads identically (name, version, purl, type, licenses, locations) is
// returned once: CycloneDX lets one component be listed in several places,
// and counting it twice would double its finding and its count. Components
// with no bom-ref are never merged, and two that share a bom-ref but read
// differently are both kept, so a repeated reference can never hide a
// license from the judgement.
//
// The walk is iterative, so nesting depth costs no stack; a document nested
// deeper than encoding/json decodes (10000 levels) is refused as unreadable
// rather than read partially.
func ParseCycloneDX(sbom []byte) ([]Component, error) {
	var doc cdxDocument
	if err := json.Unmarshal(sbom, &doc); err != nil {
		return nil, fmt.Errorf("read the SBOM: %w", err)
	}
	if doc.BOMFormat != "CycloneDX" {
		return nil, fmt.Errorf("read the SBOM: not a CycloneDX document (bomFormat %q)", doc.BOMFormat)
	}
	out := make([]Component, 0, len(doc.Components))
	// seen maps a bom-ref to the components read under it.
	seen := map[string][]Component{}
	// stack holds the sibling lists still to read, the next one on top; a
	// list is read front to back, and a component's children are read
	// before its later siblings.
	stack := [][]cdxComponent{doc.Components}
	for len(stack) > 0 {
		top := len(stack) - 1
		if len(stack[top]) == 0 {
			stack = stack[:top]
			continue
		}
		c := stack[top][0]
		stack[top] = stack[top][1:]
		if len(c.Components) > 0 {
			stack = append(stack, c.Components)
		}
		if c.Type == "file" || c.Name == "" {
			continue
		}
		comp := c.read()
		if c.BOMRef != "" {
			if duplicate(seen[c.BOMRef], comp) {
				continue
			}
			seen[c.BOMRef] = append(seen[c.BOMRef], comp)
		}
		out = append(out, comp)
	}
	return out, nil
}

// read is the package the component describes, nested components excluded.
func (c cdxComponent) read() Component {
	comp := Component{Name: c.Name, Version: c.Version, PURL: c.PURL}
	for _, l := range c.Licenses {
		switch {
		case l.Expression != "":
			comp.Licenses = append(comp.Licenses, l.Expression)
		case l.License != nil && l.License.ID != "":
			comp.Licenses = append(comp.Licenses, l.License.ID)
		case l.License != nil && l.License.Name != "":
			comp.Licenses = append(comp.Licenses, l.License.Name)
		}
	}
	for _, p := range c.Properties {
		switch {
		case p.Name == "syft:package:type":
			comp.Type = p.Value
		case isLocationProperty(p.Name):
			comp.Locations = append(comp.Locations, p.Value)
		}
	}
	sort.Strings(comp.Locations)
	return comp
}

// duplicate reports whether read already holds a component that reads
// exactly like comp.
func duplicate(read []Component, comp Component) bool {
	for _, r := range read {
		if r.Name == comp.Name && r.Version == comp.Version && r.PURL == comp.PURL && r.Type == comp.Type &&
			slices.Equal(r.Licenses, comp.Licenses) && slices.Equal(r.Locations, comp.Locations) {
			return true
		}
	}
	return false
}

// isLocationProperty reports whether a syft property names one of the
// component's locations (syft:location:<n>:path).
func isLocationProperty(name string) bool {
	const prefix, suffix = "syft:location:", ":path"
	return len(name) > len(prefix)+len(suffix) && name[:len(prefix)] == prefix && name[len(name)-len(suffix):] == suffix
}
