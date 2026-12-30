// Package catalog embeds the curated integration manifests and resolves
// `uses: <integration>/<action>@<major>` references against them.
//
//forge:exclude-contract: embed-only: the curated manifests (//go:embed) and pure resolution of uses references over them; no I/O beyond the embedded FS, nothing to substitute
package catalog

import (
	"embed"
	"fmt"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/integrations/manifest"
)

// A manifest is <id>/manifest.yaml, alone or with fragments in <id>/actions,
// events and schemas (manifest.LoadFS); the patterns take every YAML file one
// and two levels down and leave the Go test files out.
//
//go:embed */*.yaml */*/*.yaml
var embedded embed.FS

// Action is a resolved action with the manifest it belongs to.
type Action struct {
	Manifest *reliantv1.IntegrationManifest
	Spec     *reliantv1.ActionSpec
}

// Catalog indexes manifests by id and version.
type Catalog struct {
	manifests []*reliantv1.IntegrationManifest
	byKey     map[string]*reliantv1.IntegrationManifest
	// agentOnly is every agent-only action by its agent tool's name. Workflow
	// validation asks for one per tool node, and manifest.AgentOnly reads the
	// manifest's whole tool snapshot for each action it is asked about.
	agentOnly map[string]*Action
}

var (
	once    sync.Once
	loaded  atomic.Bool
	builtin *Catalog
	loadErr error
)

// Builtin returns the embedded catalog, loading it on first use.
func Builtin() (*Catalog, error) {
	once.Do(func() {
		loaded.Store(true)
		var ms []*reliantv1.IntegrationManifest
		ms, loadErr = manifest.LoadFS(embedded, manifest.TrustCurated)
		if loadErr == nil {
			builtin = New(ms)
		}
	})
	return builtin, loadErr
}

// Loaded reports whether this process has loaded the embedded catalog, which
// takes most of a second and 12 MiB. A daemon must not load it at its start, nor
// for a call that has nothing to do with the integrations: their tools run on
// the server.
func Loaded() bool { return loaded.Load() }

// MustBuiltin is Builtin for init-time callers; a broken embedded manifest is
// a build defect (the load-all test catches it first).
func MustBuiltin() *Catalog {
	c, err := Builtin()
	if err != nil {
		panic(fmt.Sprintf("integrations catalog: %v", err))
	}
	return c
}

// New indexes the given manifests, which must not change afterwards.
func New(ms []*reliantv1.IntegrationManifest) *Catalog {
	c := &Catalog{
		manifests: ms,
		byKey:     map[string]*reliantv1.IntegrationManifest{},
		agentOnly: map[string]*Action{},
	}
	for _, m := range ms {
		c.byKey[key(m.GetId(), m.GetVersion())] = m
		for _, a := range m.GetActions() {
			if !manifest.AgentOnly(m, a) {
				continue
			}
			// The first action of a name keeps it.
			tool := manifest.ToolName(m, a)
			if _, dup := c.agentOnly[tool]; !dup {
				c.agentOnly[tool] = &Action{Manifest: m, Spec: a}
			}
		}
	}
	return c
}

func key(id string, version int32) string { return id + "@" + strconv.Itoa(int(version)) }

// Manifests lists every manifest, sorted by id then version.
func (c *Catalog) Manifests() []*reliantv1.IntegrationManifest { return c.manifests }

// Manifest returns the manifest for id at a major version.
func (c *Catalog) Manifest(id string, version int32) (*reliantv1.IntegrationManifest, error) {
	m, ok := c.byKey[key(id, version)]
	if !ok {
		return nil, fmt.Errorf("unknown integration %s@%d", id, version)
	}
	return m, nil
}

var usesPattern = regexp.MustCompile(`^([a-z][a-z0-9_]*)/([a-z][a-z0-9_]*(?:\.[a-z][a-z0-9_]*)*)@([0-9]+)$`)

// ParseUses splits "<integration>/<action>@<major>".
func ParseUses(uses string) (integration, action string, version int32, err error) {
	m := usesPattern.FindStringSubmatch(uses)
	if m == nil {
		return "", "", 0, fmt.Errorf("uses %q must look like <integration>/<action>@<major>, e.g. http/request@1", uses)
	}
	v, convErr := strconv.ParseInt(m[3], 10, 32)
	if convErr != nil || v < 1 {
		return "", "", 0, fmt.Errorf("uses %q: major version must be >= 1", uses)
	}
	return m[1], m[2], int32(v), nil
}

// Resolve finds the action named by a uses reference.
func (c *Catalog) Resolve(uses string) (*Action, error) {
	integration, action, version, err := ParseUses(uses)
	if err != nil {
		return nil, err
	}
	m, ok := c.byKey[key(integration, version)]
	if !ok {
		return nil, fmt.Errorf("unknown integration %s@%d in uses %q", integration, version, uses)
	}
	for _, a := range m.GetActions() {
		if a.GetId() == action {
			return &Action{Manifest: m, Spec: a}, nil
		}
	}
	return nil, fmt.Errorf("integration %s@%d has no action %q", integration, version, action)
}

// AgentOnlyError refuses an agent-only action (manifest.AgentOnly) where a
// workflow wrote it as a step: an action node's uses, or a tool node's tool.
// MCP-backed tools are agent tools only.
type AgentOnlyError struct {
	// Ref is what the workflow wrote: a uses reference or a tool name.
	Ref    string
	Action *Action
}

func (e *AgentOnlyError) Error() string {
	m := e.Action.Manifest
	integration := m.GetDisplayName()
	if integration == "" {
		integration = m.GetId()
	}
	tool := manifest.ToolName(m, e.Action.Spec)
	hint := fmt.Sprintf("give an agent node the %s tool instead", tool)
	if e.Ref == tool {
		hint = "give it to an agent node's tools instead"
	}
	return fmt.Sprintf("%s is an agent tool from %s's MCP server and can't be used as a workflow step; %s", e.Ref, integration, hint)
}

// ResolveStep is Resolve for a workflow action node: it also refuses an
// agent-only action with an *AgentOnlyError.
func (c *Catalog) ResolveStep(uses string) (*Action, error) {
	a, err := c.Resolve(uses)
	if err != nil {
		return nil, err
	}
	if manifest.AgentOnly(a.Manifest, a.Spec) {
		return nil, &AgentOnlyError{Ref: uses, Action: a}
	}
	return a, nil
}

// AgentOnlyTool reports the agent-only action whose agent tool is named tool,
// so a workflow tool node naming it can be refused with an *AgentOnlyError.
func (c *Catalog) AgentOnlyTool(tool string) (*AgentOnlyError, bool) {
	a, ok := c.agentOnly[tool]
	if !ok {
		return nil, false
	}
	return &AgentOnlyError{Ref: tool, Action: &Action{Manifest: a.Manifest, Spec: a.Spec}}, true
}
