package core

import "time"

// PublishedWorkflow is one workflow in an org's published catalog
// (internal/workflowcatalog): the name a run starts by.
type PublishedWorkflow struct {
	OrgID string
	Name  string
	// LatestVersion is the newest version published (deprecated or not).
	LatestVersion int
	CreatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// PublishedWorkflowVersion is one immutable version of a published workflow:
// its bundle of workflows and presets, as the run-time resolver reads them.
type PublishedWorkflowVersion struct {
	ID         string
	OrgID      string
	Name       string
	Version    int
	BundleHash string
	// WorkflowsJSON is a config.StoredWorkflow JSON array; PresetsJSON a
	// config.StoredPreset one, nil for none.
	WorkflowsJSON string
	PresetsJSON   *string
	// MachineRequirements is what a run of it needs a machine for; empty
	// when it can run with no machine.
	MachineRequirements []string
	SizeBytes           int
	Description         string
	IdempotencyKey      string
	PublishedBy         string
	CreatedAt           time.Time
	DeprecatedAt        *time.Time
	DeprecatedBy        string
	DeprecationReason   string
}

// Deprecated reports whether the version was deprecated.
func (v *PublishedWorkflowVersion) Deprecated() bool { return v != nil && v.DeprecatedAt != nil }

// PublishedWorkflowLabel is a promote label pointing at one version.
type PublishedWorkflowLabel struct {
	OrgID     string
	Name      string
	Label     string
	Version   int
	UpdatedBy string
	UpdatedAt time.Time
}
