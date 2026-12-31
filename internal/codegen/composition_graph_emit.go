// File: internal/codegen/composition_graph_emit.go
//
// GenerateGraph: discover the nodes and roots, reconcile the owned compose.go,
// check the graph for cycles, and emit the forge-owned graph_gen.go (the
// accessors, roots, Build/Run) and routes_gen.go (the per-audience route
// sets). Every shape error — a missing provider, an ambiguous match, a cycle,
// a root field nothing produces — fails generate with the node, field and
// type named, before anything is written.

package codegen

import (
	"bytes"
	"fmt"
	"go/format"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/checksums"
	"github.com/reliant-labs/forge/internal/config"
	"github.com/reliant-labs/forge/internal/connectmajor"
	"github.com/reliant-labs/forge/internal/migrationgit"
	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/session"
)

// GraphGenInput is GenerateGraph's input: the discovered component set.
type GraphGenInput struct {
	GenContext
	Services        []ServiceDef
	Packages        []BootstrapPackageData
	Workers         []BootstrapWorkerData
	Operators       []BootstrapOperatorData
	WebhookServices map[string]bool
	// Warnings receives advisory lines; nil is os.Stderr.
	Warnings io.Writer
	// Roots, when set, receives the roots as processes — the reach the
	// deploy config (config_gen.k's ROOTS) projects.
	Roots *[]GraphRoot
	// UntypedImports, when set, receives what GenerateGraph warns of when
	// a package it loaded could not import a module from outside the
	// project ("<pkg> could not import <module>"), so a caller that can
	// bring go.mod up to date can compose again.
	UntypedImports *[]string
	// Mixed generates only the adopted roots of a legacy project
	// (CompositionMixed): their constructors in MixedComposeFile, a graph of
	// exactly what they reach, and nothing the legacy composition owns
	// (mounts_services_gen.go stays, no service catalog is written).
	Mixed bool
}

// composeRel is the owned constructor file this graph reconciles:
// compose.go, or MixedComposeFile beside a legacy composition.
func (in GraphGenInput) composeRel() string {
	if in.Mixed {
		return filepath.Join("internal", "app", MixedComposeFile)
	}
	return filepath.Join("internal", "app", "compose.go")
}

func (in GraphGenInput) warnings() io.Writer {
	if in.Warnings != nil {
		return in.Warnings
	}
	return os.Stderr
}

// graphImport is one import line of a generated file.
type graphImport struct{ Alias, Path string }

// graphNodeView is a node as graph_gen.go.tmpl renders it.
type graphNodeView struct {
	Name, LogName, Type, Doc string
	HasLifecycle             bool
	LifecycleDoc             string
	NodeFields               string
	NilGuard                 bool
}

type graphRootFieldView struct{ Name, Type, Accessor string }

type graphRootView struct {
	Name, TypeName string
	// Short and Long are the root's own help (graphRoot.Short/Long).
	Short, Long string
	Generated   bool
	Fields      []graphRootFieldView
	ForceOrder  []graphRootFieldView
	// Lazy are the nodes the closure reaches only through a lazy edge (a
	// method value), forced after the fields so they are built at boot.
	Lazy []string
	Plan string
	// Reach is every node the root's closure holds, in start order.
	Reach []string
	// RPCServices is the canonical inventory of route sets in this closure.
	RPCServices []string
	// ServesProbes is true when a node in the closure serves g.Probes (the
	// API listener puts them in front of its edge). A root with none gets a
	// probe listener of its own on the server address, so every process
	// answers /healthz and /readyz.
	ServesProbes bool
	// ReachesDB is true when the closure reaches the database.
	ReachesDB bool
	// MigratePolicy is the root's `migrate=` option as declared ("" when it
	// declares none).
	MigratePolicy string
	// Migrate is true when the process applies the migrations before
	// building the root: migrate=apply, or, by default, a root whose closure
	// reaches the database.
	Migrate bool
	// AwaitMigrations is true when the process instead waits until another
	// has applied them (migrate=wait).
	AwaitMigrations bool
	// Command is the cobra command path that runs the root.
	Command []string
	// PlanNodes is Reach with each node's lifecycle: Plan<Root>().
	PlanNodes []graphPlanNodeView
	// Config is every config field the root reaches; HasConfig is false
	// when the project has no root config message to read reach against.
	Config    []ConfigLeaf
	HasConfig bool
	// Loads are the other configs the root's process loads (a subtree
	// config over its command, its command config), each with the fields of
	// it the root reaches.
	Loads []RootConfigLoad
}

// LoadVar is the local roots_gen.go loads a config into: ApiConfig →
// apiConfig.
func (l RootConfigLoad) LoadVar() string { return strings.ToLower(l.Message[:1]) + l.Message[1:] }

// graphConfigInputView is one config input on app.Graph (graph_gen.go).
type graphConfigInputView struct{ Name, Doc string }

type graphOperatorView struct{ Field, Type, Alias, Label string }

type graphOperatorsView struct {
	LeaderElectionID string
	Ops              []graphOperatorView
}

type graphGenView struct {
	Module string
	// ConfigImport is the import path of the project's config package.
	ConfigImport string
	Imports      []graphImport
	Nodes        []graphNodeView
	Roots        []graphRootView
	Operators    *graphOperatorsView
	// ProbeListener is true when some root serves no g.Probes of its own,
	// so graph_gen.go carries the probe listener Run<Root> adds for it.
	ProbeListener bool
	// ConfigInputs are the primary binary's configs beside the root config,
	// each an app.Graph field a process that loads it sets.
	ConfigInputs []graphConfigInputView
}

type routesServiceView struct {
	InventoryServiceData
	Type string
}

type routesAudienceView struct {
	Name, Audience string
	Default        bool
	Services       []routesServiceView
}

type routesGenView struct {
	Module         string
	ConnectImports []string
	Imports        []graphImport
	Services       []routesServiceView
	Audiences      []routesAudienceView
	// ConnectV2 renders the connect-go v2 wiring (connectrpc.com/connect/v2):
	// the project's go.mod selects it (internal/connectmajor). False, the zero
	// value, keeps every v1 render byte for byte.
	ConnectV2 bool
	// Mixed renders the file beside a legacy composition, whose mount
	// surface (mounts_services_gen.go) already declares Inventory and
	// MountOptions: the first is left out, the second is OptionsType's.
	Mixed bool
	// KeepOptions retains the options declaration even without routes or mounts.
	KeepOptions bool
}

// OptionsType is the per-service mount options type routes_gen.go declares.
func (v routesGenView) OptionsType() string {
	if v.Mixed {
		return "RouteOptions"
	}
	return "MountOptions"
}

// GenerateGraph emits the composition graph for a project in graph mode
// (GraphComposition): compose.go reconciled, graph_gen.go and routes_gen.go
// regenerated.
func GenerateGraph(in GraphGenInput) error {
	if err := os.MkdirAll(filepath.Join(in.ProjectDir, "internal", "app"), 0o755); err != nil {
		return err
	}
	m, err := assembleGraph(in)
	if err != nil {
		return err
	}
	if in.UntypedImports != nil {
		*in.UntypedImports = slices.Clone(m.u.untypedImports)
	}
	for _, w := range m.u.untypedImports {
		fmt.Fprintf(in.warnings(), "  ⚠️  %s, so the composition graph matched the nodes built from it by name, not type; if the module is meant to be there, run `go mod tidy` and `forge generate` again\n", w)
	}
	for _, w := range staleGraphMethods(m.compose, m.byName) {
		fmt.Fprintf(in.warnings(), "  ⚠️  %s\n", w)
	}
	if in.Mixed {
		for _, w := range m.unreachedMethodWarnings() {
			fmt.Fprintf(in.warnings(), "  ⚠️  %s\n", w)
		}
	}
	for _, w := range unresolvedGraphHelperWarnings(in.composeRel(), m.compose, m.built()) {
		fmt.Fprintf(in.warnings(), "  ⚠️  %s\n", w)
	}
	for _, w := range probesWarnings(in.composeRel(), m.probes, m.rootViews) {
		fmt.Fprintf(in.warnings(), "  ⚠️  %s\n", w)
	}
	// Beside a legacy composition everything the adopted roots do not
	// reach is left out by design, so it is not news.
	if w := m.unbuiltWarning(); w != "" && !in.Mixed {
		fmt.Fprintf(in.warnings(), "  ⚠️  %s\n", w)
	}
	if !in.Mixed {
		for _, r := range m.roots {
			if r.Adopt {
				fmt.Fprintf(in.warnings(), "  ⚠️  %s:%d: root %s declares adopt, which only generates a root beside a legacy Infra / NewComponents composition; this project has none, so remove it\n", r.File, r.Line, r.TypeName)
			}
		}
	}

	// graph_gen.go
	layout := config.GoLayoutFor(in.ProjectDir)
	gv := graphGenViewOf(in.ModulePath, layout.ConfigImport(in.ModulePath), m.built(), m.rootViews, m.opsView, m.opNodes)
	gv.ConfigInputs = m.configs.inputViews()
	graphSrc, err := renderGoTemplate("graph_gen.go.tmpl", gv)
	if err != nil {
		return err
	}
	routesView := m.routesView
	if in.Mixed {
		if routesView, err = m.mixedRoutes(in.ProjectDir); err != nil {
			return err
		}
	}
	routesSrc, err := renderGoTemplate("routes_gen.go.tmpl", routesView)
	if err != nil {
		return err
	}

	// Write: the generated pair, then the owned compose.go. Beside a
	// legacy composition the legacy mount surface is still in use.
	if !in.Mixed {
		RetireGenerated(in.ProjectDir, filepath.Join("internal", "app", "mounts_services_gen.go"), in.Checksums)
	}
	if err := writeForgeOwned(in.ProjectDir, filepath.Join("internal", "app", "graph_gen.go"), graphSrc, in.Checksums); err != nil {
		return fmt.Errorf("write internal/app/graph_gen.go: %w", err)
	}
	routesRel := filepath.Join("internal", "app", "routes_gen.go")
	if len(routesView.Services)+len(routesView.Audiences) == 0 && !routesView.KeepOptions {
		// Adopted roots that serve nothing and no owned options need no file.
		RetireGenerated(in.ProjectDir, routesRel, in.Checksums)
	} else if err := writeForgeOwned(in.ProjectDir, routesRel, routesSrc, in.Checksums); err != nil {
		return fmt.Errorf("write internal/app/routes_gen.go: %w", err)
	}
	if !m.disowned && m.compose != m.existing {
		if err := writeUserScaffold(filepath.Join(in.ProjectDir, in.composeRel()), []byte(m.compose)); err != nil {
			return fmt.Errorf("write %s: %w", filepath.ToSlash(in.composeRel()), err)
		}
	}
	if in.Roots != nil {
		*in.Roots = graphRoots(m.rootViews)
	}
	// The service catalog describes the whole process set, which beside a
	// legacy composition the adopted roots are not.
	if !in.Mixed {
		if err := emitGraphCatalog(in, m); err != nil {
			return fmt.Errorf("write service catalog: %w", err)
		}
	}
	// cmd/<bin>/cmd/roots_gen.go: one command per root.
	return emitRootCommands(in.ProjectDir, in.ModulePath, m.rootViews, m.groups, m.configs.inputViews(), m.configs.rootMessage(), in.Checksums, in.warnings())
}

// graphModel is the composition graph of one project as generate sees it:
// every node with its type and lifecycle, compose.go reconciled (in memory),
// the edges its value expressions draw, and the roots resolved. GenerateGraph
// renders it; `forge lint --graph` judges it.
type graphModel struct {
	nodes    []*graphNode
	byName   map[string]*graphNode
	compNode map[string]*graphNode // component FieldName → node
	u        *graphUniverse

	// composeFile is the constructor file, project-relative.
	composeFile string
	// existing is compose.go on disk, compose the reconciled file.
	existing, compose string
	disowned          bool
	edges, lazy       map[string][]string

	// unbuilt are the nodes left out of the emitted graph: no root reaches
	// them and forge cannot fill their Deps (composition_graph_reach.go).
	unbuilt map[string]unbuiltNode

	roots     []graphRoot
	rootViews []graphRootView
	// groups is the group commands' declared help, by command path.
	groups map[string]groupHelp
	// configs is every config the processes load (nil: no root config).
	configs *processConfigs

	routesView          routesGenView
	opsView             *graphOperatorsView
	opNodes             []*graphNode
	constructorProblems []unconstructibleComponent
	// probes traced each node's hand-offs of g.Probes; what it could not
	// follow is a warning (probesWarnings).
	probes *probesTracer
}

// assembleGraph discovers, types, reconciles and resolves the graph, writing
// nothing. Every shape error — a missing provider, an ambiguous match, a
// cycle, a root field nothing produces — is returned.
func assembleGraph(in GraphGenInput) (*graphModel, error) {
	inject := InjectGenInput{GenContext: in.GenContext, Services: in.Services, Packages: in.Packages, Workers: in.Workers, Operators: in.Operators, Graph: true}
	comps, err := assembleBuildComponents(inject)
	if err != nil {
		return nil, err
	}
	comps, notComponents := composedComponents(in.ProjectDir, comps)
	if consumed := notAComponentConsumers(comps, notComponents); len(consumed) > 0 {
		return nil, notAComponentConsumedError(in.ProjectDir, consumed)
	}
	providers, roots, groups, err := discoverAppDeclsAndGroups(in.ProjectDir)
	if err != nil {
		return nil, err
	}
	comps, suppliedBy := providerSuppliedComponents(in.ProjectDir, in.ModulePath, comps, providers)
	constructorProblems := unconstructibleComponents(in.ProjectDir, comps)
	if in.Mixed {
		if roots = adoptedRoots(roots); len(roots) == 0 {
			return nil, fmt.Errorf("internal/app declares the legacy Infra / NewComponents composition and no root marked adopt, so there is no graph to generate beside it: mark a //forge:root struct `adopt` to generate it")
		}
	}

	// Nodes: components, providers, then the generated ones.
	m := &graphModel{composeFile: filepath.ToSlash(in.composeRel()), byName: map[string]*graphNode{}, compNode: map[string]*graphNode{}, groups: groups, constructorProblems: constructorProblems}
	add := func(n *graphNode) error {
		if prev, dup := m.byName[n.Name]; dup {
			return fmt.Errorf("the composition graph has two nodes named %s (%s and %s): every node needs its own accessor g.%s() — rename the provider func", n.Name, prev.Doc, n.Doc, n.Name)
		}
		if reservedGraphNames[n.Name] {
			return fmt.Errorf("a node named %s (%s) would collide with app.Graph's own %s — rename it", n.Name, n.Doc, n.Name)
		}
		m.byName[n.Name] = n
		m.nodes = append(m.nodes, n)
		return nil
	}
	for i := range comps {
		c := &comps[i]
		n := componentNode(in.ModulePath, c)
		// A component's optionality is its package's marker, never a
		// provider func's: provider nodes carry their own (graphProvider).
		n.Optional = componentOptional(in.ProjectDir, c)
		m.compNode[c.FieldName] = n
		if err := add(n); err != nil {
			return nil, err
		}
	}
	if err := addGraphProviderNodes(providers, add); err != nil {
		return nil, err
	}
	// Name the provider that took a package's place, so its doc (in
	// graph_gen.go and in every error naming the node) says why the
	// package has no node.
	for _, pkg := range slices.Sorted(maps.Keys(suppliedBy)) {
		if n := m.byName[suppliedBy[pkg]]; n != nil {
			n.Doc += fmt.Sprintf("; it supplies %s, which is therefore not a node of its own", pkg)
		}
	}
	if m.routesView, err = addGraphRouteNodes(in, m.compNode, add); err != nil {
		return nil, err
	}
	if m.opsView, m.opNodes, err = addGraphOperatorsNode(in.ModulePath, m.nodes, add); err != nil {
		return nil, err
	}

	// Config inputs: each of the primary binary's configs beside the root
	// config is an app.Graph field, so no node may take its name.
	m.configs = loadProcessConfigs(in.ProjectDir)
	if m.configs != nil {
		// What the owned process policy reads is every root's reach too.
		m.configs.process = runRootConfigReads(in.ProjectDir, m.configs.configInputs())
		m.configs.processForRoot = func(name string) nodeConfigReads {
			return runRootConfigReadsFor(in.ProjectDir, m.configs.configInputs(), name)
		}
	}
	for name := range m.configs.configInputs() {
		if n := m.byName[name]; n != nil {
			return nil, fmt.Errorf("a node named %s (%s) would collide with app.Graph's %s, the config proto/<project>/config/v1's %s message binds to the primary binary — rename the node", name, n.Doc, name, name)
		}
		if reservedGraphNames[name] {
			return nil, fmt.Errorf("config message %s is bound to the primary binary, so it is an app.Graph input of that name — which app.Graph already declares itself: rename the message", name)
		}
	}

	// Types: what each node produces, its Deps field types, its lifecycle.
	m.u = loadGraphUniverse(in.ProjectDir, comps)
	if m.u.fetchErr != nil {
		return nil, fmt.Errorf("the composition graph cannot be typed, because a Go module it imports could not be downloaded (%v, after %d attempts). "+
			"Without types forge cannot tell what each root reaches, and the graph it would write is wrong, not degraded — a server root that reaches no listener and no database — so nothing in internal/app was written. "+
			"Fix: check the network or GOPROXY (`go mod download` shows the failure on its own), then run `forge generate` again", m.u.fetchErr, graphLoadAttempts)
	}
	if m.u.exportErr != nil {
		return nil, fmt.Errorf("the composition graph cannot be typed, because the export data of a package it imports could not be read (%v, after %d attempts). "+
			"Without that package's types forge cannot tell what the nodes built from it are or which lifecycle methods they have, and the graph it would write is wrong, not degraded — a worker that no longer runs a relay — so nothing in internal/app was written. "+
			"Fix: the build cache lost or garbled the file (a cache trim or `go clean -cache` while generate ran, or a full disk); run `forge generate` again, and if it persists, `go clean -cache` first", m.u.exportErr, graphLoadAttempts)
	}
	if m.u.loadErr != nil {
		return nil, fmt.Errorf("the composition graph cannot be typed, because go could not load internal/app and the component packages (%v). "+
			"Without types forge cannot tell what each node is, which lifecycle methods it has or what each root reaches, and the graph it would write is wrong, not degraded — a server root that reaches no listener and no database — so nothing in internal/app was written. "+
			"Fix: %s", m.u.loadErr, m.u.loadErr.Fix())
	}
	m.u.typeNodes(m.nodes)
	if err := m.checkOptionalNilable(); err != nil {
		return nil, err
	}
	for _, n := range m.nodes {
		if n.Kind == nodeRoutes || n.Kind == nodeOperators {
			continue
		}
		if !n.NilGuard && (strings.HasPrefix(n.Type, "*") || n.Comp != nil && !strings.HasPrefix(n.Type, "*")) {
			// Untyped (mid-edit): a pointer, or a component's contract
			// interface, can be nil.
			n.NilGuard = true
		}
	}

	resolver := &graphResolver{
		module:       in.ModulePath,
		layout:       config.GoLayoutFor(in.ProjectDir),
		nodes:        m.nodes,
		byName:       m.byName,
		u:            m.u,
		blocks:       parseConfigBlocks(in.ProjectDir, in.ModulePath),
		configFields: parseConfigFields(in.ProjectDir),
		store:        parseStoreSeam(in.ProjectDir),
		configInputs: m.configs.configInputs(),
	}

	if err := m.wire(in, resolver, roots); err != nil {
		return nil, err
	}
	if err := m.validateReachedConstructors(roots); err != nil {
		return nil, err
	}
	if in.Mixed {
		if err := m.validateMixedReach(in.ProjectDir, providers); err != nil {
			return nil, err
		}
	}
	return m, nil
}

// wire reconciles compose.go against the typed nodes (or, when disowned,
// reads it as is), reads the edges its value expressions draw, and resolves
// the roots over them: declared, else the default. A node no root reaches
// whose Deps do not resolve is left out (composition_graph_reach.go).
func (m *graphModel) wire(in GraphGenInput, resolver *graphResolver, roots []graphRoot) error {
	scope := func(draft string, problems []graphProblem) (map[string]unbuiltNode, error) {
		// Constructor shape is another construction problem, not proof that
		// every directory in a role catalogue belongs to an explicit root.
		if err := m.checkConstructorReach(roots, draft); err != nil {
			return nil, err
		}
		allProblems := slices.Concat(problems, m.constructorGraphProblems())
		if in.Mixed {
			// Beside a legacy composition the graph is the adopted
			// roots' closure and nothing more.
			return m.outOfMixedReach(roots, draft, allProblems)
		}
		if len(allProblems) == 0 {
			return nil, nil
		}
		return m.outOfReach(roots, draft, allProblems)
	}
	f, err := reconcileGraphComposeFile(in, m.nodes, resolver, scope)
	if err != nil {
		return err
	}
	m.existing, m.compose, m.disowned, m.unbuilt = f.existing, f.compose, f.disowned, f.unbuilt
	built := m.built()
	m.edges, m.lazy = graphComposeEdgesLazy(m.compose, built)
	if cycle := graphCycle(built, m.edges); cycle != nil {
		return graphCycleError(cycle)
	}

	// Roots.
	m.roots = roots
	if len(m.roots) == 0 {
		m.roots = []graphRoot{defaultGraphRoot(built, m.edges)}
	}
	if err := checkRootCommands(m.roots); err != nil {
		return err
	}
	if err := checkGroupHelp(m.groups, m.roots); err != nil {
		return err
	}
	if m.rootViews, err = graphRootViews(m.roots, built, m.u, m.edges, m.lazy); err != nil {
		return err
	}
	if err := checkRootOnlyReach(m.rootViews, built, m.edges); err != nil {
		return err
	}
	m.probes = newProbesTracer(m.u)
	markRootReach(m.rootViews, graphComposeInputReads(m.compose, built, m.probes), m.byName, m.u)
	return markProcessConfig(m.rootViews, m.configs, graphComposeInputConfigReads(m.compose, built, m.configs.inputNames()))
}

// addGraphProviderNodes adds one node per provider func an owned
// internal/app file declares.
func addGraphProviderNodes(providers []graphProvider, add func(*graphNode) error) error {
	for _, p := range providers {
		typeImports, unknown := typeExprImports(p.Result, p.Imports)
		if len(unknown) > 0 {
			return fmt.Errorf("%s: New%s returns %s, whose package %q the file does not import", p.File, p.Name, p.Result, unknown[0])
		}
		n := &graphNode{
			Name: p.Name, LogName: logName(p.Name), Kind: nodeProvider,
			Doc:  fmt.Sprintf("the %s provider (New%s, %s)", p.Name, p.Name, p.File),
			Type: p.Result, Imports: typeImports,
			Ctor: "New" + p.Name, DepsType: p.Name + "Deps", Fallible: p.Fallible,
			Deps: p.Deps, DepsKeys: p.DepsKeys, DepsFound: true,
			SrcImports: p.Imports, Pos: p.Pos,
			File: p.File, Line: p.Line, Standby: p.Standby, AuthAudience: p.Audience,
			RootOnly: p.RootOnly, Optional: p.Optional,
		}
		if err := add(n); err != nil {
			return err
		}
	}
	return nil
}

// graphRootViews resolves each root's fields against the nodes and renders
// it, refusing two roots of one name.
func graphRootViews(roots []graphRoot, nodes []*graphNode, u *graphUniverse, edges, lazy map[string][]string) ([]graphRootView, error) {
	var rootViews []graphRootView
	seenRoot := map[string]string{}
	for i := range roots {
		r := &roots[i]
		if prev, dup := seenRoot[r.Name]; dup {
			return nil, fmt.Errorf("%s:%d: two roots are named %q (%s and %s)", r.File, r.Line, r.Name, prev, r.TypeName)
		}
		seenRoot[r.Name] = r.TypeName
		if !r.Generated {
			if err := resolveRootFields(r, nodes, u); err != nil {
				return nil, err
			}
		}
		v := rootViewLazy(r, edges, lazy)
		// Only route-set membership proves a handler is mounted. A worker
		// may reach the same handler as an in-process dependency.
		seenRPC := map[string]bool{}
		for _, name := range v.Reach {
			for _, n := range nodes {
				if n.Name != name || n.Kind != nodeRoutes {
					continue
				}
				for _, svc := range n.Services {
					if svc != nil && svc.RPCService != "" {
						seenRPC[svc.RPCService] = true
					}
				}
			}
		}
		for rpc := range seenRPC {
			v.RPCServices = append(v.RPCServices, rpc)
		}
		sort.Strings(v.RPCServices)
		v.Command = r.Command
		v.MigratePolicy = r.Migrate
		rootViews = append(rootViews, v)
	}
	return rootViews, nil
}

// graphGenViewOf is graph_gen.go's view: every node, the roots, the
// operators, and the imports their types need.
func graphGenViewOf(module, configImport string, nodes []*graphNode, rootViews []graphRootView, opsView *graphOperatorsView, opNodes []*graphNode) graphGenView {
	byName := make(map[string]*graphNode, len(nodes))
	for _, n := range nodes {
		byName[n.Name] = n
	}
	// A left-out manager cannot register its catalogue: emitting its types
	// and registrations would import the very helpers scope left out.
	if byName["Operators"] == nil {
		opsView = nil
	}
	gv := graphGenView{Module: module, ConfigImport: configImport, Roots: make([]graphRootView, len(rootViews)), Operators: opsView}
	for i, rv := range rootViews {
		if !rv.ServesProbes {
			gv.ProbeListener = true
		}
		rv.PlanNodes = planNodes(rv, byName)
		gv.Roots[i] = rv
	}
	nodeImports := map[string]string{}
	for _, n := range nodes {
		for a, p := range n.Imports {
			nodeImports[a] = p
		}
		gv.Nodes = append(gv.Nodes, nodeView(n))
	}
	if opsView != nil {
		for _, op := range opNodes {
			nodeImports[op.Comp.Alias] = module + "/" + op.Comp.ImportPath
		}
	}
	gv.Imports = sortedImports(nodeImports, "context", "fmt", "log/slog", "strings", "github.com/reliant-labs/forge/pkg/appkit/operatorkit",
		"github.com/reliant-labs/forge/pkg/graphkit", "github.com/reliant-labs/forge/pkg/lifecyclekit",
		"github.com/reliant-labs/forge/pkg/serverkit", configImport)
	return gv
}

// reconcileGraphComposeFile reads internal/app/compose.go and, unless it is
// disowned, reconciles it against nodes. It returns the file as read, the
// reconciled source, and whether it is disowned (then the two are equal).
//
// The reconcile measures only the nodes' own constructions. compose.go is
// owned and only ever added to, so it can keep constructing a project package
// that is no longer a node — marked //forge:external-component or
// //forge:not-a-component, or out of discovery altogether. Go still fixes that
// literal's keys to the package's Deps struct, so a removed field breaks the
// build there exactly as it would for a node (#747): those keys are dropped
// too, and the construction itself is reported, never deleted.
//
// A key that does not resolve goes to scope with the draft the resolved keys
// make: scope returns the nodes to leave out — none of them reached by a root
// — or the error to fail with, and the file is reconciled again without them.
// A nil scope fails on any problem.
func reconcileGraphComposeFile(in GraphGenInput, nodes []*graphNode, resolver *graphResolver, scope reachScope) (graphComposeFile, error) {
	composeRel := in.composeRel()
	composeAbs := filepath.Join(in.ProjectDir, composeRel)
	raw, rerr := os.ReadFile(composeAbs)
	if rerr != nil && !os.IsNotExist(rerr) {
		return graphComposeFile{}, fmt.Errorf("read %s: %w", filepath.ToSlash(composeRel), rerr)
	}
	f := graphComposeFile{existing: string(raw)}
	if disownedFilePresent(in.Checksums, composeRel, composeAbs) {
		f.compose, f.disowned = f.existing, true
		// Disowning forbids reconciliation, not analysis of the owned
		// expressions. Apply construction scope to those exact bytes too.
		if scope != nil {
			var err error
			if f.unbuilt, err = scope(f.compose, nil); err != nil {
				return graphComposeFile{}, err
			}
		}
		return f, nil
	}
	out, problems, err := reconcileGraphCompose(f.existing, nodes, resolver)
	if err != nil {
		return graphComposeFile{}, err
	}
	if len(problems) > 0 || scope != nil {
		if scope == nil {
			return graphComposeFile{}, graphProblemsError(problems)
		}
		if f.unbuilt, err = scope(out, problems); err != nil {
			return graphComposeFile{}, err
		}
		// The same resolver over fewer nodes: every node kept resolved in
		// the draft, and resolves the same way again.
		if out, problems, err = reconcileGraphCompose(f.existing, withoutNodes(nodes, f.unbuilt), resolver); err != nil {
			return graphComposeFile{}, err
		}
		if len(problems) > 0 {
			return graphComposeFile{}, graphProblemsError(problems)
		}
	}
	stale := graphStaleConstructionData(in, nodes)
	out, _ = composeDropStaleDepsKeys(out, stale)
	for _, w := range composeStaleConstructions(out, stale) {
		fmt.Fprintf(in.warnings(), "  ⚠️  %s\n", w)
	}
	f.compose = out
	return f, nil
}

// graphComposeFile is compose.go as generate reconciles it: the file as read,
// the reconciled source (equal when disowned), and the nodes left out.
type graphComposeFile struct {
	existing, compose string
	disowned          bool
	unbuilt           map[string]unbuiltNode
}

// graphStaleConstructionData is the view composeDropStaleDepsKeys and
// composeStaleConstructions take of the graph: the component nodes, with the
// Deps keys each one's literal is measured against.
func graphStaleConstructionData(in GraphGenInput, nodes []*graphNode) InjectGenData {
	data := InjectGenData{Module: in.ModulePath, ProjectDir: in.ProjectDir, Graph: true}
	for _, n := range nodes {
		if n.Comp == nil {
			continue
		}
		data.Order = append(data.Order, InjectComponentData{
			Alias: n.Comp.Alias, ImportPath: n.Comp.ImportPath,
			DepsFound: n.DepsFound, DepsKeys: n.DepsKeys,
		})
	}
	return data
}

// addGraphRouteNodes adds one route-set node per audience the services
// declare (the user audience always), and returns routes_gen.go's view.
func addGraphRouteNodes(in GraphGenInput, compNode map[string]*graphNode, add func(*graphNode) error) (routesGenView, error) {
	rows, connectImports, err := inventoryRows(InventoryGenInput{GenContext: in.GenContext, Services: in.Services, Packages: in.Packages, Workers: in.Workers, Operators: in.Operators, WebhookServices: in.WebhookServices})
	if err != nil {
		return routesGenView{}, err
	}
	routesView := routesGenView{Module: in.ModulePath, ConnectImports: connectImports, ConnectV2: in.connectV2(), Mixed: in.Mixed}
	byAudience := map[string][]routesServiceView{"user": nil}
	routesImports := map[string]string{}
	for _, row := range rows {
		cn := compNode[row.FieldName]
		if cn == nil {
			continue // a not-a-component handler: nothing to mount
		}
		for _, svc := range in.Services {
			if svc.Name == row.ProtoServiceName {
				cn.RPCService = svc.Package + "." + svc.Name
				break
			}
		}
		sv := routesServiceView{InventoryServiceData: row, Type: cn.Type}
		routesView.Services = append(routesView.Services, sv)
		byAudience[row.Audience] = append(byAudience[row.Audience], sv)
		for a, p := range cn.Imports {
			routesImports[a] = p
		}
	}
	for _, a := range sortedAudiences(byAudience) {
		name := audienceRoutesName(a)
		av := routesAudienceView{Name: name, Audience: a, Default: a == "user", Services: byAudience[a]}
		routesView.Audiences = append(routesView.Audiences, av)
		if err := add(routesNode(av, routesView.OptionsType(), routesImports, compNode)); err != nil {
			return routesGenView{}, err
		}
	}
	routesView.Imports = sortedRoutesImports(routesImports)
	return routesView, nil
}

// sortedRoutesImports is routes_gen.go's service imports, without what the
// template imports itself.
func sortedRoutesImports(byAlias map[string]string) []graphImport {
	return sortedImports(byAlias, "fmt", "log/slog", "net/http", "strings", "connectrpc.com/connect", "connectrpc.com/connect/v2",
		"github.com/reliant-labs/forge/pkg/middleware", "github.com/reliant-labs/forge/pkg/mountkit",
		"github.com/reliant-labs/forge/pkg/mountkit/inventory", "github.com/reliant-labs/forge/pkg/authn")
}

// mixedRoutes is routesView without what the adopted roots leave out: the
// route sets none of them reaches, and the services in no route set kept.
// Beside a legacy composition those are the legacy mount surface's to serve. A
// route set the project's own internal/app code names is kept, reached or not:
// a root declared before it is adopted types its fields and Deps with it.
func (m *graphModel) mixedRoutes(projectDir string) (routesGenView, error) {
	built, err := m.namedRoutes(projectDir)
	if err != nil {
		return routesGenView{}, err
	}
	for _, n := range m.built() {
		built[n.Name] = true
	}
	for _, av := range m.routesView.Audiences {
		if built[av.Name] {
			for _, sv := range av.Services {
				built[m.compNode[sv.FieldName].Name] = true
			}
		}
	}
	view := m.routesView
	view.KeepOptions = built[view.OptionsType()]
	view.Services, view.Audiences, view.ConnectImports = nil, nil, nil
	byAlias, connect := map[string]string{}, map[string]bool{}
	for _, sv := range m.routesView.Services {
		cn := m.compNode[sv.FieldName]
		if cn == nil || !built[cn.Name] {
			continue
		}
		view.Services = append(view.Services, sv)
		connect[sv.ConnectImport] = true
		maps.Copy(byAlias, cn.Imports)
	}
	for _, av := range m.routesView.Audiences {
		if built[av.Name] {
			view.Audiences = append(view.Audiences, av)
		}
	}
	view.ConnectImports = slices.Sorted(maps.Keys(connect))
	view.Imports = sortedRoutesImports(byAlias)
	return view, nil
}

// sortedAudiences is byAudience's keys, the user audience first.
func sortedAudiences(byAudience map[string][]routesServiceView) []string {
	audiences := make([]string, 0, len(byAudience))
	for a := range byAudience {
		audiences = append(audiences, a)
	}
	sort.Slice(audiences, func(i, j int) bool {
		if (audiences[i] == "user") != (audiences[j] == "user") {
			return audiences[i] == "user"
		}
		return audiences[i] < audiences[j]
	})
	return audiences
}

// routesNode is one audience's route set as a graph node: a Deps field per
// service it mounts, plus Logger and Options.
func routesNode(av routesAudienceView, optionsType string, routesImports map[string]string, compNode map[string]*graphNode) *graphNode {
	n := &graphNode{
		Name: av.Name, LogName: logName(av.Name), Kind: nodeRoutes, Audience: av.Audience,
		Doc:  fmt.Sprintf("the %s-audience route set (routes_gen.go)", av.Audience),
		Type: "*" + av.Name, Ctor: "New" + av.Name, DepsType: av.Name + "Deps", Fallible: true,
		DepsKeys: map[string]bool{"Logger": true, "Options": true}, DepsFound: true,
		SrcImports: routesImports,
	}
	for _, sv := range av.Services {
		n.Deps = append(n.Deps, DepsField{Name: sv.FieldName, Type: sv.Type})
		n.DepsKeys[sv.FieldName] = true
		n.Services = append(n.Services, compNode[sv.FieldName])
	}
	n.Deps = append(n.Deps, DepsField{Name: "Logger", Type: "*slog.Logger"}, DepsField{Name: "Options", Type: optionsType})
	return n
}

// addGraphOperatorsNode adds the controller-manager node when the project has
// operators, and returns graph_gen.go's view of it and the operator nodes.
func addGraphOperatorsNode(module string, nodes []*graphNode, add func(*graphNode) error) (*graphOperatorsView, []*graphNode, error) {
	var opNodes []*graphNode
	for _, n := range nodes {
		if n.Role == "internal/operators" {
			opNodes = append(opNodes, n)
		}
	}
	if len(opNodes) == 0 {
		return nil, nil, nil
	}
	opsView := &graphOperatorsView{LeaderElectionID: leaderElectionID(module)}
	n := &graphNode{
		Name: "Operators", LogName: "operators", Kind: nodeOperators,
		Doc:  "the controller manager running every operator (graph_gen.go)",
		Type: "*Operators", Ctor: "NewOperators", DepsType: "OperatorsDeps", Fallible: true,
		DepsKeys: map[string]bool{"Logger": true, "ServerCfg": true}, DepsFound: true,
		Lifecycle: lifecycle{Run: "Run"}, NilGuard: true,
		SrcImports: map[string]string{},
	}
	for _, op := range opNodes {
		n.Deps = append(n.Deps, DepsField{Name: op.Name, Type: op.Type})
		n.DepsKeys[op.Name] = true
		for a, p := range op.Imports {
			n.SrcImports[a] = p
		}
		opsView.Ops = append(opsView.Ops, graphOperatorView{Field: op.Name, Type: op.Type, Alias: op.Comp.Alias, Label: op.Comp.Name})
	}
	n.Deps = append(n.Deps, DepsField{Name: "Logger", Type: "*slog.Logger"}, DepsField{Name: "ServerCfg", Type: "serverkit.Config"})
	if err := add(n); err != nil {
		return nil, nil, err
	}
	return opsView, opNodes, nil
}

// reservedGraphNames are app.Graph's own members, which no node may shadow.
var reservedGraphNames = map[string]bool{
	"Ctx": true, "Cfg": true, "Log": true, "ServerCfg": true, "Probes": true, "Built": true,
}

// componentNode is a discovered component as a graph node.
func componentNode(module string, c *BuildComponent) *graphNode {
	importPath := module + "/" + c.ImportPath
	typ := c.compFieldType
	if typ == "" {
		typ = "*" + c.Alias + ".Service"
	}
	ctor := c.compConstructor
	if ctor == "" {
		ctor = DefaultConstructorName
	}
	role := map[string]string{
		"internal/handlers":  "handler",
		"internal":           "package",
		"internal/workers":   "worker",
		"internal/operators": "operator",
	}[c.compRoleRoot]
	if role == "" {
		role = "component"
	}
	return &graphNode{
		Name: c.FieldName, LogName: logName(c.FieldName), Kind: nodeComponent,
		Doc:  fmt.Sprintf("the %s %s (%s)", c.Name, role, c.ImportPath),
		Type: typ, Imports: map[string]string{c.Alias: importPath},
		Ctor: c.Alias + "." + ctor, DepsType: c.Alias + ".Deps", DepsImport: importPath,
		Fallible: c.compFallible, Wrapped: c.compWrapped, MiddlewareCtor: c.compMiddlewareCtor,
		Deps: c.Deps, DepsKeys: c.DepsKeys, DepsFound: c.DepsFound,
		Comp: c, Role: c.compRoleRoot,
	}
}

// nodeView renders a node for graph_gen.go.
func nodeView(n *graphNode) graphNodeView {
	v := graphNodeView{Name: n.Name, LogName: n.LogName, Type: n.Type, Doc: n.Doc, NilGuard: n.NilGuard}
	l := n.Lifecycle
	if !l.any() {
		return v
	}
	v.HasLifecycle = true
	var fields, doc []string
	for _, f := range []struct{ phase, method string }{{"Run", l.Run}, {"Drain", l.Drain}, {"Close", l.Close}, {"Ready", l.Ready}} {
		if f.method == "" {
			continue
		}
		fields = append(fields, f.phase+": c."+f.method)
		if f.phase == f.method {
			doc = append(doc, f.phase)
		} else {
			doc = append(doc, f.phase+" ("+f.method+")")
		}
	}
	v.NodeFields = strings.Join(fields, ", ")
	v.LifecycleDoc = strings.Join(doc, ", ")
	return v
}

// defaultGraphRoot is the generated root when none is declared: every node
// with a Run method that no other node depends on, providers first (in
// declaration order), then workers, then the operators' manager.
func defaultGraphRoot(nodes []*graphNode, edges map[string][]string) graphRoot {
	consumed := map[string]bool{}
	for _, ds := range edges {
		for _, d := range ds {
			consumed[d] = true
		}
	}
	rank := func(n *graphNode) int {
		switch {
		case n.Kind == nodeProvider:
			return 0
		case n.Role == "internal/workers":
			return 2
		case n.Kind == nodeOperators:
			return 3
		}
		return 1
	}
	var sinks []*graphNode
	for _, n := range nodes {
		if n.Lifecycle.Run != "" && !consumed[n.Name] {
			sinks = append(sinks, n)
		}
	}
	sort.SliceStable(sinks, func(i, j int) bool {
		if rank(sinks[i]) != rank(sinks[j]) {
			return rank(sinks[i]) < rank(sinks[j])
		}
		if sinks[i].Kind == nodeProvider {
			return sinks[i].Pos < sinks[j].Pos
		}
		return sinks[i].Name < sinks[j].Name
	})
	r := graphRoot{Name: "server", TypeName: "Server", Generated: true, Command: []string{"server"}}
	for _, n := range sinks {
		r.Fields = append(r.Fields, graphRootField{Name: n.Name, Type: n.Type, Node: n})
	}
	return r
}

// resolveRootFields resolves each field of a declared root to the node it
// holds, by type.
func resolveRootFields(r *graphRoot, nodes []*graphNode, u *graphUniverse) error {
	for i := range r.Fields {
		f := &r.Fields[i]
		cands := u.producersOf(u.rootFieldType(r.TypeName, f.Name), "", nodes)
		if len(cands) == 0 {
			for _, n := range nodes {
				if n.Type == f.Type {
					cands = append(cands, n)
				}
			}
		}
		switch len(cands) {
		case 1:
			f.Node = cands[0]
		case 0:
			return fmt.Errorf("%s:%d: root %s field %s (%s): no node produces that type — add a provider func `func New<X>(<X>Deps) (%s, error)` to internal/app, or type the field as a node's own type", r.File, r.Line, r.TypeName, f.Name, f.Type, f.Type)
		default:
			names := make([]string, len(cands))
			for j, c := range cands {
				names[j] = c.Name + " (" + c.Type + ")"
			}
			return fmt.Errorf("%s:%d: root %s field %s (%s) could be any of %s — type the field as exactly one node's type (instance identity is the Go type)", r.File, r.Line, r.TypeName, f.Name, f.Type, strings.Join(names, ", "))
		}
	}
	return nil
}

// rootView renders a root: its fields, the order Build forces them in, and
// the start order its closure gets, from compose.go's edges.
func rootView(r *graphRoot, edges map[string][]string) graphRootView {
	return rootViewLazy(r, edges, nil)
}

// rootViewLazy is rootView for a graph with lazy edges (a method value
// g.X in compose.go): Build also forces every node its closure reaches
// lazily, so a lazily-used node is constructed at boot, never on first use.
func rootViewLazy(r *graphRoot, edges, lazy map[string][]string) graphRootView {
	v := graphRootView{Name: r.Name, TypeName: r.TypeName, Short: r.Short, Long: r.Long, Generated: r.Generated}
	for _, f := range r.Fields {
		v.Fields = append(v.Fields, graphRootFieldView{Name: f.Name, Type: f.Type, Accessor: f.Node.Name})
	}
	for i := len(v.Fields) - 1; i >= 0; i-- {
		v.ForceOrder = append(v.ForceOrder, v.Fields[i])
	}
	// The same walk Build makes: fields last to first, each node's
	// dependencies (in compose.go's order) before it.
	var order []string
	done := map[string]bool{}
	logNameToNode := map[string]string{}
	var visit func(string)
	visit = func(n string) {
		if done[n] {
			return
		}
		done[n] = true
		for _, d := range edges[n] {
			visit(d)
		}
		logNameToNode[logName(n)] = n
		order = append(order, logName(n))
	}
	for _, f := range v.ForceOrder {
		visit(f.Accessor)
	}
	// Lazy targets of the closure, until nothing new is reached.
	for j := 0; j < len(order); j++ {
		for _, l := range lazy[logNameToNode[order[j]]] {
			if !done[l] {
				v.Lazy = append(v.Lazy, l)
				visit(l)
			}
		}
	}
	for _, ln := range order {
		v.Reach = append(v.Reach, logNameToNode[ln])
	}
	if len(order) == 0 {
		v.Plan = "(nothing)"
	} else {
		v.Plan = strings.Join(order, " → ")
	}
	return v
}

// graphCycleError names a dependency cycle by its edges.
func graphCycleError(cycle []string) error {
	var steps []string
	for i := 0; i+1 < len(cycle); i++ {
		steps = append(steps, fmt.Sprintf("new%s (compose.go) calls g.%s()", cycle[i], cycle[i+1]))
	}
	return fmt.Errorf("the composition graph has a dependency cycle: %s\n\n  %s\n\nA node cannot be constructed before itself. Break one edge by making it lazy: type that Deps field as a func returning the dependency (`Peer func() *peer.Service`). forge wires it to the accessor's method value — `Peer: g.Peer,`, no call — so it is resolved on first use, after both nodes exist, and draws no construction edge (an existing key is yours: change its value to the method value yourself)",
		strings.Join(cycle, " → "), strings.Join(steps, "\n  "))
}

// staleGraphMethods lists compose.go constructor methods for nodes the
// project no longer has.
func staleGraphMethods(compose string, byName map[string]*graphNode) []string {
	var out []string
	names := composeMethodNames(compose)
	have := map[string]bool{}
	for _, x := range names {
		have[x] = true
	}
	for _, x := range names {
		if _, ok := byName[x]; !ok {
			msg := fmt.Sprintf("internal/app/compose.go: new%s constructs a node the project no longer has — delete the method", x)
			if n := renamedGraphNode(x, byName, have); n != nil {
				msg = fmt.Sprintf("internal/app/compose.go: new%s constructs a node the project no longer has — %s is now node %s: rename the method to new%s (or delete it and let generate write one)", x, n.Comp.ImportPath, n.Name, n.Name)
			}
			out = append(out, msg)
		}
	}
	sort.Strings(out)
	return out
}

// renamedGraphNode is the component node a stale
// new<X> most likely meant — a component with no compose.go method whose
// package leaf, or node name suffix, is <X> case-insensitively (a nested
// package's node is <Parent><Leaf>, so newAutomationtokens meant
// newCredentialsAutomationtokens). nil unless exactly one matches.
func renamedGraphNode(x string, byName map[string]*graphNode, have map[string]bool) *graphNode {
	lx := strings.ToLower(x)
	var hit *graphNode
	for name, n := range byName {
		if have[name] || n.Kind != nodeComponent || n.Comp == nil {
			continue
		}
		leaf := strings.ToLower(n.Comp.ImportPath[strings.LastIndex(n.Comp.ImportPath, "/")+1:])
		if leaf != lx && !strings.HasSuffix(strings.ToLower(name), lx) {
			continue
		}
		if hit != nil {
			return nil
		}
		hit = n
	}
	return hit
}

// renderGoTemplate renders a project template and gofmts it.
func renderGoTemplate(name string, data any) ([]byte, error) {
	src, err := templates.ProjectTemplates().Render(name, data)
	if err != nil {
		return nil, fmt.Errorf("render %s: %w", name, err)
	}
	out, err := format.Source(src)
	if err != nil {
		return nil, fmt.Errorf("format %s (a forge bug — please report it): %w\n%s", name, err, src)
	}
	return out, nil
}

// sortedImports is m as import lines, minus the paths the template imports
// itself.
func sortedImports(m map[string]string, fixed ...string) []graphImport {
	skip := map[string]bool{}
	for _, p := range fixed {
		skip[p] = true
	}
	out := make([]graphImport, 0, len(m))
	for a, p := range m {
		if skip[p] {
			continue
		}
		out = append(out, graphImport{Alias: a, Path: p})
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path || out[i].Path == out[j].Path && out[i].Alias < out[j].Alias
	})
	return out
}

// providersGraphData is providers-graph.go.tmpl's input.
type providersGraphData struct {
	Module string
	// ConfigImport and MiddlewareImport are the import paths of the
	// project's config and middleware packages.
	ConfigImport, MiddlewareImport string
	HasDatabase, RESTEnabled       bool
	ConfigFields                   map[string]bool
	// AuthConfigType and BrokerConfigType are the config-package types auth.go
	// and login_broker.go read (configDeclaring; "" is Config), and
	// NoBrokerConfig is true when no config declares the broker's fields.
	AuthConfigType, BrokerConfigType string
	NoBrokerConfig                   bool
	// NoProjectAuthInterceptor: the project's middleware package declares no
	// NewAuthInterceptor (projectDeclaresAuthInterceptor).
	NoProjectAuthInterceptor bool
	// ClaimsEnricher: the project's middleware package declares the
	// ClaimsEnricher seam (and AuthDeps.Enrich beside it), so UserAuthDeps
	// can take an enricher component. A middleware.go scaffolded before the
	// seam existed has neither, and naming them would not compile.
	ClaimsEnricher bool
	// DevSessionCookie: the project's AuthDeps has DevSessionCookie (the
	// plain-named session cookie read in development only), and the auth
	// config has Environment to decide it from.
	DevSessionCookie bool
	// Sessions: the project has a database and a login broker, so native
	// sign-in keeps its sessions server-side (the Sessions provider,
	// forge/pkg/session) in the auth_sessions table.
	Sessions bool
	// ConnectV2 renders the connect-go v2 wiring (connectrpc.com/connect/v2):
	// the project's go.mod selects it (internal/connectmajor). False, the zero
	// value, keeps every v1 render byte for byte.
	ConnectV2 bool
}

// configTypeDeclares reports whether the config typeName — "" is the root
// config, whose fields are rootFields — declares goName at its own top level
// (the same reading configDeclaringIn makes of a command config). UserAuth
// reads AuthDeps.DevSessionCookie's Environment from the config SetupAuth
// takes, which a binary_config project's command config may or may not
// declare.
func configTypeDeclares(messages []ConfigMessage, typeName string, rootFields map[string]bool, goName string) bool {
	if typeName == "" {
		return rootFields[goName]
	}
	for _, m := range messages {
		if m.Name != typeName {
			continue
		}
		for _, f := range m.Fields {
			if f.GoName == goName {
				return true
			}
		}
	}
	return false
}

// projectDevSessionCookieDecl matches AuthDeps.DevSessionCookie.
var projectDevSessionCookieDecl = regexp.MustCompile(`(?m)^\s*DevSessionCookie\s+bool\b`)

// projectAuthInterceptorDecl matches the auth interceptor the scaffolded
// middleware.go in the project's middleware package declares; projectAuthInterceptorV2Decl its
// connect-go v2 form.
var (
	projectAuthInterceptorDecl   = regexp.MustCompile(`(?m)^func NewAuthInterceptor\(`)
	projectAuthInterceptorV2Decl = regexp.MustCompile(`(?m)^func NewAuthInterceptorV2\(`)
)

// projectDeclaresAuthInterceptor reports whether the project's middleware package
// declares NewAuthInterceptor — forge's scaffold does, a project with a
// middleware package of its own may not, and providers.go's UserAuth then
// builds forge's authn interceptor instead of calling a function that is not
// there. A project with no middleware package yet is about to get forge's.
func projectDeclaresAuthInterceptor(projectDir string) bool {
	return projectMiddlewareDeclares(projectDir, projectAuthInterceptorDecl)
}

// projectDeclaresAuthInterceptorFor is projectDeclaresAuthInterceptor for the
// connect-go major the providers target: a v2 project's UserAuth calls
// NewAuthInterceptorV2, which only a middleware.go born on v2 (or ported to
// it) declares.
func projectDeclaresAuthInterceptorFor(projectDir string, v2 bool) bool {
	if v2 {
		return projectMiddlewareDeclares(projectDir, projectAuthInterceptorV2Decl)
	}
	return projectDeclaresAuthInterceptor(projectDir)
}

// projectClaimsEnricherDecl matches the enricher seam the scaffolded
// middleware.go in the project's middleware package declares.
var projectClaimsEnricherDecl = regexp.MustCompile(`(?m)^type ClaimsEnricher interface\b`)

// projectDeclaresClaimsEnricher reports whether the project's middleware package
// declares the ClaimsEnricher seam; like projectDeclaresAuthInterceptor, a
// project with no middleware package yet is about to get forge's, which does.
func projectDeclaresClaimsEnricher(projectDir string) bool {
	return projectMiddlewareDeclares(projectDir, projectClaimsEnricherDecl)
}

// projectMiddlewareDeclares reports whether a non-generated file of the
// project's middleware package matches decl, or the package is not scaffolded yet.
func projectMiddlewareDeclares(projectDir string, decl *regexp.Regexp) bool {
	dir := config.GoLayoutFor(projectDir).MiddlewarePath(projectDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return true
	}
	scaffolded := false
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		if !strings.HasSuffix(n, "_gen.go") {
			scaffolded = true
		}
		if src, err := os.ReadFile(filepath.Join(dir, n)); err == nil && decl.Match(src) {
			return true
		}
	}
	return !scaffolded
}

// GenerateGraphProviders scaffolds a graph-mode project's owned
// internal/app/providers.go (the default providers: the database pool and
// ORM, the outbound HTTP client, the user audience's authenticator, chain and
// API listener, pprof) and auth.go, each exactly once. major is the
// connect-go major the providers are born on (zero: projectDir's go.mod's).
//
// signIn is features.sign_in. Off, providers.go is born with no login broker
// wiring and no Sessions provider (so no auth_sessions migration either),
// even when the config declares the broker's fields.
func GenerateGraphProviders(modulePath, databaseDriver, projectDir string, major connectmajor.Major, signIn bool) error {
	hasDB := databaseDriver != ""
	// auth.go and login_broker.go read the config that declares their
	// fields — a command config's, in a binary_config project — or none.
	authConfig, hasJWT := configDeclaring(projectDir, jwtConfigFields)
	if _, err := GenerateAuthSetupData(projectDir, AuthSetupTemplateData{Module: modulePath, Graph: true, HasDatabase: hasDB, AuthConfigType: authConfig, NoJWTConfig: !hasJWT}); err != nil {
		return err
	}
	content, data, err := renderGraphProviders(modulePath, databaseDriver, projectDir, major, signIn)
	if err != nil {
		return err
	}
	wrote, err := writeForgeScaffoldOnce(projectDir, graphProvidersRel, content)
	if err != nil {
		return fmt.Errorf("write internal/app/providers.go: %w", err)
	}
	if wrote && data.Sessions {
		// The Sessions provider just born reads auth_sessions: its table
		// is born with it, as a migration the project owns from here on.
		if err := writeSessionsMigration(projectDir); err != nil {
			return err
		}
	}
	return nil
}

// graphProvidersRel is the owned providers file, relative to the project.
var graphProvidersRel = filepath.Join("internal", "app", "providers.go")

// renderGraphProviders renders the providers.go GenerateGraphProviders
// would birth for this project and sign-in state, without writing it.
func renderGraphProviders(modulePath, databaseDriver, projectDir string, major connectmajor.Major, signIn bool) ([]byte, providersGraphData, error) {
	v2 := GenContext{ProjectDir: projectDir, ConnectMajor: major}.connectV2()
	hasDB := databaseDriver != ""
	authConfig, _ := configDeclaring(projectDir, jwtConfigFields)
	brokerConfig, hasBroker := "", false
	if signIn {
		brokerConfig, hasBroker = configDeclaring(projectDir, brokerConfigFields)
	}
	configFields := DefaultConfigFieldNames()
	msgs, err := ParseConfigProtosFromDir(filepath.Join(projectDir, "proto", "config"))
	if err == nil && len(msgs) > 0 {
		configFields = RootConfigFieldNames(msgs, projectDir)
	}
	layout := config.GoLayoutFor(projectDir)
	data := providersGraphData{Module: modulePath, ConfigImport: layout.ConfigImport(modulePath), MiddlewareImport: layout.MiddlewareImport(modulePath), HasDatabase: hasDB, RESTEnabled: projectAPIRESTEnabled(projectDir), ConfigFields: configFields,
		AuthConfigType: authConfig, BrokerConfigType: brokerConfig, NoBrokerConfig: !hasBroker,
		NoProjectAuthInterceptor: !projectDeclaresAuthInterceptorFor(projectDir, v2), ClaimsEnricher: projectDeclaresClaimsEnricher(projectDir),
		DevSessionCookie: projectMiddlewareDeclares(projectDir, projectDevSessionCookieDecl) && configTypeDeclares(msgs, authConfig, configFields, "Environment"),
		ConnectV2:        v2,
		Sessions:         hasDB && hasBroker && loginBrokerTakesSessions(projectDir)}
	content, err := templates.ProjectTemplates().Render("providers-graph.go.tmpl", data)
	if err != nil {
		return nil, data, fmt.Errorf("render providers-graph.go.tmpl: %w", err)
	}
	return content, data, nil
}

// loginBrokerTakesSessions reports whether the project's login_broker.go
// declares what the Sessions wiring calls. A broker scaffolded before
// server-side sessions does not, and it is the project's file, so providers.go
// is born with the wiring that broker takes. A project with none yet is about
// to get forge's, which does.
func loginBrokerTakesSessions(projectDir string) bool {
	src, err := os.ReadFile(filepath.Join(projectDir, "internal", "app", "login_broker.go"))
	if err != nil {
		return true
	}
	return bytes.Contains(src, []byte("func SessionRefresher(")) && bytes.Contains(src, []byte("func WithSessions("))
}

// GrowSignInProviders gives a project's providers.go the login broker's
// wiring (the Sessions provider and the /auth/* mount) and writes the
// auth_sessions migration, for a project born without browser sign-in whose
// config now declares the broker's fields (a mobile frontend scaffolded into
// a backend-only project, or the author declaring them).
//
// providers.go is the project's file, so it is rewritten only when it is
// byte-for-byte the one forge birthed without sign-in: an edited one is left
// alone (`forge project rescaffold internal/app/providers.go` is then the
// way), and one that already carries the wiring is a no-op. changed reports
// that the file was rewritten.
func GrowSignInProviders(modulePath, databaseDriver, projectDir string, major connectmajor.Major) (changed bool, err error) {
	path := filepath.Join(projectDir, graphProvidersRel)
	current, err := os.ReadFile(path)
	if err != nil {
		return false, nil // not born yet: generate births it with the wiring
	}
	with, data, err := renderGraphProviders(modulePath, databaseDriver, projectDir, major, true)
	if err != nil {
		return false, err
	}
	if !data.Sessions && data.NoBrokerConfig {
		return false, nil // the config declares no broker fields yet
	}
	without, _, err := renderGraphProviders(modulePath, databaseDriver, projectDir, major, false)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(current, canonicalizeUserGo(path, without)) {
		return false, nil
	}
	checksums.RecordPreWriteAbs(path)
	if err := atomicfile.WriteFile(path, canonicalizeUserGo(path, with), 0o644); err != nil {
		return false, fmt.Errorf("write internal/app/providers.go: %w", err)
	}
	if data.Sessions {
		if err := writeSessionsMigration(projectDir); err != nil {
			return false, err
		}
	}
	return true, nil
}

// AdminListenerFile is the owned file holding a graph-mode project's admin
// listener provider (app-admin-listener.go.tmpl).
const AdminListenerFile = "admin_listener.go"

// adminListenerData is app-admin-listener.go.tmpl's input.
type adminListenerData struct {
	MiddlewareImport string
	ConnectV2        bool
}

// DeclaresAdminActions reports whether any rpc of services declares
// `(forge.v1.method).admin`.
func DeclaresAdminActions(services []ServiceDef) bool {
	for _, s := range services {
		for _, m := range s.Methods {
			if m.Admin != nil {
				return true
			}
		}
	}
	return false
}

// GenerateGraphAdminListener scaffolds a graph-mode project's owned
// internal/app/admin_listener.go — the AdminListener provider, which the
// default root then runs beside the API listener — once the project declares
// its first admin action, and never otherwise: a project with none has no
// admin listener to build, bind or route. Like providers.go it is written
// exactly once (a deleted copy stays deleted), and it reports whether this
// run wrote it. major is the connect-go major it is born on.
func GenerateGraphAdminListener(modulePath, projectDir string, services []ServiceDef, major connectmajor.Major) (bool, error) {
	if !DeclaresAdminActions(services) {
		return false, nil
	}
	data := adminListenerData{
		MiddlewareImport: config.GoLayoutFor(projectDir).MiddlewareImport(modulePath),
		ConnectV2:        GenContext{ProjectDir: projectDir, ConnectMajor: major}.connectV2(),
	}
	content, err := templates.ProjectTemplates().Render("app-admin-listener.go.tmpl", data)
	if err != nil {
		return false, fmt.Errorf("render app-admin-listener.go.tmpl: %w", err)
	}
	wrote, err := writeForgeScaffoldOnce(projectDir, filepath.Join("internal", "app", AdminListenerFile), content)
	if err != nil {
		return false, fmt.Errorf("write internal/app/%s: %w", AdminListenerFile, err)
	}
	return wrote, nil
}

// sessionsTableRE finds a migration that already creates auth_sessions.
var sessionsTableRE = regexp.MustCompile(`(?i)create\s+table\s+(if\s+not\s+exists\s+)?("?[a-z_0-9]+"?\.)?"?auth_sessions"?\b`)

// writeSessionsMigration writes the next-numbered
// <version>_create_auth_sessions.up.sql holding forge/pkg/session's
// SchemaSQL, unless a migration already creates the table. It runs only when
// providers.go is scaffolded with the Sessions provider, so a project that
// deletes the migration does not get it back.
func writeSessionsMigration(projectDir string) error {
	dir := filepath.Join(projectDir, config.MigrationsDirIn(projectDir))
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			if src, err := os.ReadFile(filepath.Join(dir, e.Name())); err == nil && sessionsTableRE.Match(src) {
				return nil
			}
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	version, err := migrationgit.Next(dir)
	if err != nil {
		return fmt.Errorf("number the auth_sessions migration: %w", err)
	}
	body := "-- forge:backward-compatible — a new table no older release reads.\n" +
		"-- Server-side sign-in sessions (forge/pkg/session.SchemaSQL): the browser's cookie\n" +
		"-- holds an opaque id; each row holds that session's tokens, sealed under a key\n" +
		"-- derived from the id, so a copy of this table signs no one in.\n" +
		"-- This migration is YOURS from birth: forge writes it once and never rewrites\n" +
		"-- it. Evolve the table with a NEW migration.\n\n" + session.SchemaSQL +
		"\n-- Sign-in handoffs (forge/pkg/session.HandoffSchemaSQL): the one-time requests and codes\n" +
		"-- a signed-in session hands to a desktop app or sibling host, sealed the same way.\n" +
		"-- Unused (and empty) until handoff_redirects turns the handoff on.\n\n" + session.HandoffSchemaSQL
	path := filepath.Join(dir, version+"_create_auth_sessions.up.sql")
	if err := atomicfile.WriteFile(path, []byte(body), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	fmt.Printf("  ✅ Scaffolded %s (server-side sign-in sessions — yours)\n", filepath.Join(config.MigrationsDirIn(projectDir), filepath.Base(path)))
	return nil
}
