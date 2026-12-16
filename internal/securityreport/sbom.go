package securityreport

import (
	"github.com/reliant-labs/forge/pkg/licensegate"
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

// ParseCycloneDX reads the packages of a CycloneDX JSON SBOM
// (licensegate.ParseCycloneDX, the reader every license judgement shares),
// nested components (component.components, any depth) included.
// Components that are not packages (syft lists each manifest it read as a
// `file` component) are left out.
func ParseCycloneDX(sbom []byte) ([]Component, error) {
	read, err := licensegate.ParseCycloneDX(sbom)
	if err != nil {
		return nil, err
	}
	out := make([]Component, len(read))
	for i, c := range read {
		out[i] = Component{
			Package:  Package{Name: c.Name, Version: c.Version, PURL: c.PURL, Type: c.Type},
			Licenses: c.Licenses, Locations: c.Locations,
		}
	}
	return out, nil
}

// licenseComponent is the component as the license judgement reads it.
func (c Component) licenseComponent() licensegate.Component {
	return licensegate.Component{
		Name: c.Name, Version: c.Version, PURL: c.PURL, Type: c.Type,
		Licenses: c.Licenses, Locations: c.Locations,
	}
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
