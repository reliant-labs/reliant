package securityreport

import (
	"encoding/json"
	"fmt"
	"sort"
)

// Component is one package of the SBOM, with what the license and pin
// judgements read.
type Component struct {
	Package
	// Licenses are the license ids, names or expressions the SBOM records
	// for it, as written; empty when it records none.
	Licenses []string
	// Locations are the files it was found in.
	Locations []string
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

// ParseCycloneDX reads the packages of a CycloneDX JSON SBOM. Components
// that are not packages (syft lists each manifest it read as a `file`
// component) are left out.
func ParseCycloneDX(sbom []byte) ([]Component, error) {
	var doc cdxDocument
	if err := json.Unmarshal(sbom, &doc); err != nil {
		return nil, fmt.Errorf("read the SBOM: %w", err)
	}
	if doc.BOMFormat != "CycloneDX" {
		return nil, fmt.Errorf("read the SBOM: not a CycloneDX document (bomFormat %q)", doc.BOMFormat)
	}
	out := make([]Component, 0, len(doc.Components))
	for _, c := range doc.Components {
		if c.Type == "file" || c.Name == "" {
			continue
		}
		comp := Component{Package: Package{Name: c.Name, Version: c.Version, PURL: c.PURL}}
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
		out = append(out, comp)
	}
	return out, nil
}

// isLocationProperty reports whether a syft property names one of the
// component's locations (syft:location:<n>:path).
func isLocationProperty(name string) bool {
	const prefix, suffix = "syft:location:", ":path"
	return len(name) > len(prefix)+len(suffix) && name[:len(prefix)] == prefix && name[len(name)-len(suffix):] == suffix
}

// SBOMCoverageOf counts the components per package type.
func SBOMCoverageOf(components []Component, tool string) SBOMCoverage {
	cov := SBOMCoverage{ScannerCoverage: ScannerCoverage{Status: StatusRan}, Tool: tool, Packages: len(components), Ecosystems: map[string]int{}}
	for _, c := range components {
		t := c.Type
		if t == "" {
			t = "unknown"
		}
		cov.Ecosystems[t]++
	}
	return cov
}
