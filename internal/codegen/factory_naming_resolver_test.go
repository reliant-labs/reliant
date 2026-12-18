package codegen

import "testing"

func TestRequestFactoryFallbacksAreInjective(t *testing.T) {
	taken := map[string]bool{"NewCreateWidgetRequest": true, "ForgeNewCreateWidgetRequest": true, "NewCreateWidgetRequest2": true, "Forge2_NewCreateWidgetRequest": true}
	g, _ := dropCollidingFactories(factoryGroup{creates: []createRequestSpec{
		{funcName: "NewCreateWidgetRequest"}, {funcName: "NewCreateWidgetRequest2"},
	}}, taken)
	seen := map[string]bool{}
	for _, s := range g.creates {
		for _, n := range requestFactoryNames(s) {
			if seen[n] || taken[n] {
				t.Fatalf("duplicate declaration %s", n)
			}
			seen[n] = true
		}
	}
	if g.creates[0].funcName != resolveRequestFactoryName("NewCreateWidgetRequest", taken) || g.creates[1].funcName != resolveRequestFactoryName("NewCreateWidgetRequest2", taken) {
		t.Fatal("caller and emitter disagree")
	}
}

func TestResolveRequestFactoryName(t *testing.T) {
	for _, tc := range []struct {
		name  string
		taken map[string]bool
		want  string
	}{
		{"free keeps the historical name", nil, "NewCreateWidgetRequest"},
		{"occupied by a type", map[string]bool{"NewCreateWidgetRequest": true}, "ForgeNewCreateWidgetRequest"},
		{"its helper constant is occupied", map[string]bool{"createWidgetRequestParentSQL": true}, "ForgeNewCreateWidgetRequest"},
		{"the fallback is occupied too", map[string]bool{"NewCreateWidgetRequest": true, "ForgeNewCreateWidgetRequest": true}, "Forge2_NewCreateWidgetRequest"},
		{"and its numbered fallback", map[string]bool{"NewCreateWidgetRequest": true, "ForgeNewCreateWidgetRequest": true, "Forge2_NewCreateWidgetRequest": true}, "Forge3_NewCreateWidgetRequest"},
	} {
		if got := resolveRequestFactoryName("NewCreateWidgetRequest", tc.taken); got != tc.want {
			t.Errorf("%s: got %s, want %s", tc.name, got, tc.want)
		}
	}
}
