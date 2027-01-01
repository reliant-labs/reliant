package codegen

import (
	"slices"
	"strings"
	"testing"
)

// helperComposeSrc is a compose.go whose constructors reach nodes and config
// only through helpers: a *Graph method (itself through another, and through
// a closure), a package-level func handed the graph, a method value, and a
// pair of helpers that call each other.
const helperComposeSrc = `package app

func (g *Graph) newPay() (*pay.Service, error) {
	return pay.New(pay.Deps{Key: g.Cfg.Stripe.SecretKey})
}

func (g *Graph) newTick() (*tick.Worker, error) {
	return tick.New(tick.Deps{Interval: g.Cfg.Tick.Interval}), nil
}

func (g *Graph) newStore() (*Store, error) { return NewStore(StoreDeps{}) }

func (g *Graph) newWorker() (*Worker, error) {
	client, err := g.payClient()
	if err != nil {
		return nil, err
	}
	return NewWorker(WorkerDeps{Pay: client, Ticks: tickerOf(g), Store: g.lazyStore})
}

// payClient reaches Pay through another helper, inside a closure.
func (g *Graph) payClient() (*pay.Service, error) {
	get := func() *pay.Service { return g.pay() }
	return get(), nil
}

func (gr *Graph) pay() *pay.Service { _ = gr.ping(); return gr.Pay() }

// ping and pong call each other: the walk ends.
func (g *Graph) ping() int { return g.pong() }
func (g *Graph) pong() int { return g.ping() + len(g.Cfg.GetDatabaseUrl()) }

func (g *Graph) lazyStore() *Store { return g.Store() }

func tickerOf(graph *Graph) *tick.Worker { return graph.Tick() }
`

func helperNodes() []*graphNode {
	return []*graphNode{{Name: "Pay"}, {Name: "Tick"}, {Name: "Store"}, {Name: "Worker"}}
}

// A constructor's edges include the accessors every helper it reaches calls,
// transitively: a *Graph method, a closure in one, a func handed the graph;
// a helper named as a method value draws lazy edges.
func TestGraphComposeEdges_FollowGraphHelpers(t *testing.T) {
	edges, lazy := graphComposeEdgesLazy(helperComposeSrc, helperNodes())
	got := slices.Clone(edges["Worker"])
	slices.Sort(got)
	if strings.Join(got, ",") != "Pay,Tick" {
		t.Errorf("Worker's edges = %v, want Pay (g.payClient → g.pay → g.Pay) and Tick (tickerOf(g))", edges["Worker"])
	}
	if !slices.Equal(lazy["Worker"], []string{"Store"}) {
		t.Errorf("Worker's lazy edges = %v, want Store (the method value g.lazyStore)", lazy["Worker"])
	}
}

// What a helper reads of the config is its constructor's read.
func TestGraphComposeConfigReads_FollowGraphHelpers(t *testing.T) {
	reads := graphComposeConfigReads(helperComposeSrc, helperNodes())
	if r := reads["Worker"]; r == nil || !r.fields["DatabaseUrl"] {
		t.Errorf("Worker reads %+v, want DatabaseUrl (g.payClient → g.pay → g.ping → g.pong)", r)
	}
}

// The reported defect: a root whose node reaches a provider only through a
// Graph helper method reaches the config that provider reads, so its
// workload's env carries it (roots_gen.go, config_gen.k's ROOTS).
func TestRootConfig_ReachesConfigReadThroughAGraphHelper(t *testing.T) {
	nodes := helperNodes()
	edges, lazy := graphComposeEdgesLazy(helperComposeSrc, nodes)
	root := &graphRoot{Name: "worker", Command: []string{"worker"}, Fields: []graphRootField{{Name: "Worker", Type: "*Worker", Node: nodes[3]}}}
	views := []graphRootView{rootViewLazy(root, edges, lazy)}
	mustMarkRootConfig(t, views, &processConfigs{root: fixtureConfigModel()}, graphComposeConfigReads(helperComposeSrc, nodes))
	got := paths(views[0].Config)
	for _, want := range []string{"stripe.secret_key", "tick.interval", "database_url"} {
		if !slices.Contains(got, want) {
			t.Errorf("worker reaches %v, missing %s", got, want)
		}
	}
}

// A helper forge cannot read is named in a warning, never dropped silently;
// a graph reached only through helpers it can read warns about nothing.
func TestUnresolvedGraphHelperWarnings(t *testing.T) {
	if w := unresolvedGraphHelperWarnings("internal/app/compose.go", helperComposeSrc, helperNodes()); len(w) != 0 {
		t.Fatalf("every helper is readable, yet: %v", w)
	}
	src := `package app

func (g *Graph) newWorker() (*Worker, error) {
	a := g.elsewhere()
	return NewWorker(WorkerDeps{Pay: a, Ticks: ext.Ticker(g)})
}

func (g *Graph) newPay() (*pay.Service, error) {
	h := g
	return h.Pay(), nil
}

func (g *Graph) newTick() (*tick.Worker, error) { return tick.New(tick.Deps{Log: g.Log}), nil }
`
	w := unresolvedGraphHelperWarnings("internal/app/compose.go", src, helperNodes())
	if len(w) != 2 {
		t.Fatalf("warnings = %q", w)
	}
	for _, want := range []string{"newPay", "g used as a value"} {
		if !strings.Contains(w[0], want) {
			t.Errorf("warning %q lacks %q", w[0], want)
		}
	}
	for _, want := range []string{"newWorker", "g.elsewhere(), a Graph method compose.go does not declare", "g handed to ext.Ticker", "roots_gen.go"} {
		if !strings.Contains(w[1], want) {
			t.Errorf("warning %q lacks %q", w[1], want)
		}
	}
}
