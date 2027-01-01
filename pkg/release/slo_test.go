package release

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func validSlo() ShapeSlo {
	return ShapeSlo{Workload: "api", Name: "checkout-availability", Service: "api", Kind: SloKindAvailability,
		Target: 0.999, WindowDays: 28, MinRequests: 100, Procedures: []string{"/shop.v1.CheckoutService/*"}}
}

func errorBudget(mode DeliveryMode, slos ...string) *ShapeErrorBudget {
	return &ShapeErrorBudget{Mode: mode, Slos: slos, BlockOn: []string{"critical"}, Freeze: ErrorBudgetFreezeFeatures, OnThin: ErrorBudgetOnThinPass}
}

func TestShapeSloValidate(t *testing.T) {
	latency := validSlo()
	latency.Kind, latency.LatencyThreshold = SloKindLatency, "2.5s"
	if err := ValidateSlos([]ShapeSlo{validSlo(), latency}, nil); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Errorf("one key twice: %v", err)
	}
	latency.Name = "checkout-latency"
	if err := ValidateSlos([]ShapeSlo{validSlo(), latency}, nil); err != nil {
		t.Fatalf("valid SLOs: %v", err)
	}
	for name, edit := range map[string]func(*ShapeSlo){
		"target 1":             func(s *ShapeSlo) { s.Target = 1 },
		"target low":           func(s *ShapeSlo) { s.Target = 0.5 },
		"window":               func(s *ShapeSlo) { s.WindowDays = 90 },
		"name":                 func(s *ShapeSlo) { s.Name = "Checkout" },
		"workload":             func(s *ShapeSlo) { s.Workload = "API" },
		"no service":           func(s *ShapeSlo) { s.Service = "" },
		"kind":                 func(s *ShapeSlo) { s.Kind = "throughput" },
		"procedure":            func(s *ShapeSlo) { s.Procedures = []string{"shop.v1.CheckoutService"} },
		"selected and exclude": func(s *ShapeSlo) { s.ExcludeProcedures = s.Procedures },
		"availability bound":   func(s *ShapeSlo) { s.LatencyThreshold = "1s" },
		"off-bucket latency":   func(s *ShapeSlo) { s.Kind, s.LatencyThreshold = SloKindLatency, "300ms" },
		"negative min":         func(s *ShapeSlo) { s.MinRequests = -1 },
	} {
		s := validSlo()
		edit(&s)
		if err := ValidateSlos([]ShapeSlo{s}, nil); err == nil {
			t.Errorf("%s: accepted %+v", name, s)
		}
	}
	for _, bound := range []string{"5ms", "75ms", "250ms", "1s", "2.5s", "7500ms", "10s"} {
		s := validSlo()
		s.Kind, s.LatencyThreshold = SloKindLatency, bound
		if err := ValidateSlos([]ShapeSlo{s}, nil); err != nil {
			t.Errorf("bound %s: %v", bound, err)
		}
	}
}

func TestErrorBudgetSelectsAndValidates(t *testing.T) {
	b := errorBudget(DeliveryAudit, "api/*", "web/latency")
	for key, want := range map[string]bool{"api/availability": true, "api/latency": true, "web/latency": true, "web/availability": false, "apix/latency": false} {
		if got := b.Selects(key); got != want {
			t.Errorf("Selects(%q) = %v", key, got)
		}
	}
	if !errorBudget(DeliveryAudit, "*").Selects("any/thing") {
		t.Error("* selects every SLO")
	}
	slos := []ShapeSlo{validSlo(), {Workload: "web", Name: "latency"}}
	if got := b.SelectedSlos(slos); len(got) != 2 {
		t.Errorf("SelectedSlos = %v", got)
	}
	if !b.Blocks("critical") || b.Blocks("warning") {
		t.Error("Blocks")
	}
	if SloGateName("api/availability") != "@forge/slo/api/availability" || ValidateRequiredGateName(SloGateName("api/availability")) == nil {
		t.Error("an SLO's gate is a ledger name no caller can record")
	}

	p := DefaultDeliveryPolicy()
	for name, eb := range map[string]*ShapeErrorBudget{
		"mode":          {Mode: "strict", Slos: []string{"*"}, Freeze: "features", OnThin: "pass"},
		"no slo":        {Mode: DeliveryAudit, Freeze: "features", OnThin: "pass"},
		"selector":      {Mode: DeliveryAudit, Slos: []string{"api"}, Freeze: "features", OnThin: "pass"},
		"twice":         {Mode: DeliveryAudit, Slos: []string{"*", "*"}, Freeze: "features", OnThin: "pass"},
		"min_remaining": {Mode: DeliveryAudit, Slos: []string{"*"}, MinRemaining: 1, Freeze: "features", OnThin: "pass"},
		"block_on":      {Mode: DeliveryAudit, Slos: []string{"*"}, BlockOn: []string{"page"}, Freeze: "features", OnThin: "pass"},
		"freeze":        {Mode: DeliveryAudit, Slos: []string{"*"}, Freeze: "none", OnThin: "pass"},
		"on_thin":       {Mode: DeliveryAudit, Slos: []string{"*"}, Freeze: "all", OnThin: "skip"},
	} {
		p.ErrorBudget = eb
		if err := p.ValidateDeliveryControls(); err == nil {
			t.Errorf("%s: accepted %+v", name, eb)
		}
	}
	p.ErrorBudget = errorBudget(DeliveryEnforce, "api/availability")
	if err := p.ValidateDeliveryControls(); err != nil {
		t.Fatal(err)
	}
	if err := ValidateSlos([]ShapeSlo{validSlo()}, &p); err == nil || !strings.Contains(err.Error(), "names no SLO") {
		t.Errorf("a selector naming no declared SLO: %v", err)
	}
	p.ErrorBudget.Slos = []string{"api/checkout-availability"}
	if err := ValidateSlos([]ShapeSlo{validSlo()}, &p); err != nil {
		t.Error(err)
	}
	p.ErrorBudget.Slos = []string{"web/*"}
	if err := ValidateSlos([]ShapeSlo{validSlo()}, &p); err == nil {
		t.Error("a workload selector naming no workload with SLOs was accepted")
	}
}

// A shape with SLOs and an error budget validates, records both
// canonically (sorted), and an env that declares neither encodes as it did
// before them.
func TestShapeRecordsSlosAndErrorBudget(t *testing.T) {
	b := validSlo()
	b.Workload, b.Procedures = "admin", []string{"/b.v1.B/Get", "/a.v1.A/*"}
	p := DefaultDeliveryPolicy()
	p.ErrorBudget = errorBudget(DeliveryAudit, "api/*", "admin/*")
	s := Shape{Kind: EnvSelfManaged, Slos: []ShapeSlo{validSlo(), b}, DeliveryPolicy: &p}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	c := s.Canonical()
	if c.Slos[0].Workload != "admin" || !slices.Equal(c.Slos[0].Procedures, []string{"/a.v1.A/*", "/b.v1.B/Get"}) {
		t.Errorf("not canonical: %+v", c.Slos)
	}
	if !slices.Equal(c.DeliveryPolicy.ErrorBudget.Slos, []string{"admin/*", "api/*"}) || c.DeliveryPolicy.IsDefault() {
		t.Errorf("error budget: %+v", c.DeliveryPolicy.ErrorBudget)
	}
	raw, _ := json.Marshal(Shape{Kind: EnvSelfManaged}.Canonical())
	if strings.Contains(string(raw), "slos") || strings.Contains(string(raw), "error_budget") {
		t.Errorf("a shape without SLOs carries their keys: %s", raw)
	}
}

// An enforcing error budget is refused to a reader that does not judge it,
// never stripped; in audit it reaches a reader that decodes it and is
// stripped (with the SLOs) for one that does not.
func TestErrorBudgetIsAFeature(t *testing.T) {
	p := DefaultDeliveryPolicy()
	p.ErrorBudget = errorBudget(DeliveryEnforce, "*")
	shape := Shape{Kind: EnvSelfManaged, Slos: []ShapeSlo{validSlo()}, DeliveryPolicy: &p}

	decodes := &BundleReader{Features: BundleDocFeatures()}
	if err := decodes.CheckErrorBudget(shape); err == nil || !strings.Contains(err.Error(), CapabilityEnforcesErrorBudget) {
		t.Errorf("a decode-only reader: %v", err)
	}
	judges := &BundleReader{Features: append(BundleDocFeatures(), CapabilityEnforcesErrorBudget)}
	if err := judges.CheckErrorBudget(shape); err != nil {
		t.Errorf("a judging reader: %v", err)
	}
	var none *BundleReader
	if err := none.CheckErrorBudget(shape); err != nil {
		t.Errorf("forge's own ledger: %v", err)
	}
	p.ErrorBudget.Mode = DeliveryAudit
	if err := decodes.CheckErrorBudget(shape); err != nil {
		t.Errorf("audit to a decode-only reader: %v", err)
	}
	if got := decodes.LimitShape(shape); got.DeliveryPolicy == nil || got.DeliveryPolicy.ErrorBudget == nil || len(got.Slos) != 1 {
		t.Errorf("a reader that decodes them lost them: %+v", got)
	}
	old := &BundleReader{Features: slices.DeleteFunc(BundleDocFeatures(), func(f string) bool { return f == BundleFeatureSlos })}
	got := old.LimitShape(shape)
	if got.Slos != nil || got.DeliveryPolicy != nil {
		t.Errorf("a reader without shape-slos was sent SLOs or a budget over none: slos %v policy %+v", got.Slos, got.DeliveryPolicy)
	}
	if shape.DeliveryPolicy.ErrorBudget == nil || len(shape.Slos) != 1 {
		t.Error("LimitShape mutated its input")
	}
}
