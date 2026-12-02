// Copyright (c) 2026 Reliant Labs

package gtm

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/reliant-labs/reliant/internal/store"
)

// The default CRM connectors every org starts with, as data: one JSON file
// each in crmseeds/, seeded disabled into gtm_crm_connectors on the org's
// first read (ensureCRMConnectors). Each names the public sources it was
// built from. A person enables, edits or replaces one; another CRM is
// another row, with no release. Bump a seed's version when its file
// changes: a seeded row nobody edited is then refreshed.

//go:embed crmseeds/*.json
var crmSeedFiles embed.FS

// crmSeed is one default connector.
type crmSeed struct {
	Key                 string          `json:"key"`
	Version             int32           `json:"version"`
	Name                string          `json:"name"`
	Kind                string          `json:"kind"`
	ServerOrIntegration string          `json:"server_or_integration"`
	CRMSystem           string          `json:"crm_system"`
	Sources             []string        `json:"sources"`
	Mapping             json.RawMessage `json:"mapping"`
	InstructionsMD      string          `json:"instructions_md"`
}

var (
	reCRMServer = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	reCRMSystem = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)
)

// defaultCRMConnectors are the seeds, by key; loadCRMSeeds checks each as
// a person's save would (a test holds them valid).
var defaultCRMConnectors = mustLoadCRMSeeds()

func mustLoadCRMSeeds() []crmSeed {
	seeds, err := loadCRMSeeds(crmSeedFiles)
	if err != nil {
		panic(err)
	}
	return seeds
}

func loadCRMSeeds(fsys fs.FS) ([]crmSeed, error) {
	names, err := fs.Glob(fsys, "crmseeds/*.json")
	if err != nil {
		return nil, fmt.Errorf("crm seeds: %w", err)
	}
	out := make([]crmSeed, 0, len(names))
	for _, n := range names {
		b, err := fs.ReadFile(fsys, n)
		if err != nil {
			return nil, fmt.Errorf("crm seed %s: %w", n, err)
		}
		var s crmSeed
		if err := json.Unmarshal(b, &s); err != nil {
			return nil, fmt.Errorf("crm seed %s: %w", n, err)
		}
		if err := checkCRMSeed(s); err != nil {
			return nil, fmt.Errorf("crm seed %s: %w", n, err)
		}
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out, nil
}

func checkCRMSeed(s crmSeed) error {
	switch {
	case s.Key == "" || s.Version < 1 || s.Name == "" || len(s.Sources) == 0:
		return fmt.Errorf("key, version, name and sources are required")
	case CRMConnectorKind(s.Kind) != CRMConnectorMCP && CRMConnectorKind(s.Kind) != CRMConnectorIntegration:
		return fmt.Errorf("unknown kind %q", s.Kind)
	case !reCRMServer.MatchString(s.ServerOrIntegration) || !reCRMSystem.MatchString(s.CRMSystem):
		return fmt.Errorf("server_or_integration or crm_system is malformed")
	case len(s.InstructionsMD) > MaxCRMInstructionsLen:
		return fmt.Errorf("instructions are too long")
	}
	m, err := ParseCRMMapping(string(s.Mapping))
	if err != nil {
		return err
	}
	return checkCRMTools(CRMConnectorKind(s.Kind), s.ServerOrIntegration, m)
}

// seededCRMConnectorRow is the row seed d writes for orgID: disabled.
func seededCRMConnectorRow(orgID string, d crmSeed, now time.Time) *store.GtmCrmConnector {
	return &store.GtmCrmConnector{
		ID: ulid.Make().String(), OrgID: orgID, Name: d.Name, Kind: d.Kind, ServerOrIntegration: d.ServerOrIntegration,
		CrmSystem: d.CRMSystem, Mapping: compactCRMJSON(d.Mapping), InstructionsMd: d.InstructionsMD,
		Source: string(CRMConnectorSeed), SeedKey: d.Key, SeedVersion: d.Version, Revision: 1, CreatedAt: now, UpdatedAt: now,
	}
}

// compactCRMJSON is a mapping as stored: parsed and re-encoded.
func compactCRMJSON(raw json.RawMessage) json.RawMessage {
	m, err := ParseCRMMapping(string(raw))
	if err != nil {
		return json.RawMessage(`{}`)
	}
	b, err := json.Marshal(m)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return b
}
