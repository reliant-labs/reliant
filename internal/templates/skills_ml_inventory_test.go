package templates

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/mldiscover"
)

// TestMLSkillsDeclareTheTestedInventory evaluates the inventory section of
// the deploy/training and deploy/ray skills through forge's KCL module and
// holds the forge.InventoryObject declarations it yields to
// internal/mldiscover TestedInventory, the one source `forge ml discover`
// writes them from and pkg/deploy's collector goldens and size guards
// render: a field a skill adds or drops, or a max it changes, fails here
// until the source says the same.
func TestMLSkillsDeclareTheTestedInventory(t *testing.T) {
	if testing.Short() {
		t.Skip("evaluates the skills' KCL; runs in task test")
	}
	t.Parallel()
	requireKCLRender(t)
	for skill, kinds := range map[string][]string{
		"training": {mldiscover.KindKueue, mldiscover.KindKubeflowTrainer},
		"ray":      {mldiscover.KindKubeRay},
	} {
		t.Run(skill, func(t *testing.T) {
			t.Parallel()
			got := skillInventoryObjects(t, skill)
			var want []mldiscover.InventoryObject
			seen := map[string]bool{}
			for _, k := range kinds {
				for _, o := range mldiscover.InventoryObjectsFor(k) {
					if !seen[o.Resource] {
						seen[o.Resource] = true
						want = append(want, o)
					}
				}
			}
			byResource := func(objs []mldiscover.InventoryObject) map[string]string {
				out := map[string]string{}
				for _, o := range objs {
					b, err := json.Marshal(o)
					if err != nil {
						t.Fatal(err)
					}
					out[o.Resource] = string(b)
				}
				return out
			}
			g, w := byResource(got), byResource(want)
			for r, wj := range w {
				switch gj, ok := g[r]; {
				case !ok:
					t.Errorf("deploy/%s does not declare %s:\nwant %s", skill, r, wj)
				case gj != wj:
					t.Errorf("deploy/%s declares %s unlike internal/mldiscover TestedInventory:\n got %s\nwant %s", skill, r, gj, wj)
				}
			}
			for r := range g {
				if _, ok := w[r]; !ok {
					t.Errorf("deploy/%s declares %s, which internal/mldiscover TestedInventory does not hold", skill, r)
				}
			}
		})
	}
}

var (
	kclAssignedRE = regexp.MustCompile(`(?m)^(_[A-Za-z0-9_]+)\s*=`)
	kclPrivateRE  = regexp.MustCompile(`(^|[^.A-Za-z0-9_])(_[A-Za-z0-9_]+)`)
)

// skillInventoryObjects evaluates the first python block of a deploy skill's
// "What Reliant sees: the inventory" section and returns the objects its
// _obs declares on the agent's Kubernetes inventory. A name the block uses
// but another section defines (the scrapes it wires beside) is bound to [].
func skillInventoryObjects(t *testing.T, skill string) []mldiscover.InventoryObject {
	t.Helper()
	path := filepath.Join("project", "skills", "forge", "deploy", skill, "SKILL.md")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	i := strings.Index(src, "## What Reliant sees: the inventory")
	if i < 0 {
		t.Fatalf("%s has no \"## What Reliant sees: the inventory\" section", path)
	}
	const fence = "```python\n"
	start := strings.Index(src[i:], fence)
	if start < 0 {
		t.Fatalf("%s: the inventory section has no python block", path)
	}
	block := src[i+start+len(fence):]
	end := strings.Index(block, "\n```")
	if end < 0 {
		t.Fatalf("%s: the inventory section's python block is not closed", path)
	}
	block = block[:end+1]
	defined := map[string]bool{}
	for _, m := range kclAssignedRE.FindAllStringSubmatch(block, -1) {
		defined[m[1]] = true
	}
	var free []string
	for _, m := range kclPrivateRE.FindAllStringSubmatch(block, -1) {
		if !defined[m[2]] {
			defined[m[2]] = true
			free = append(free, m[2]+" = []")
		}
	}
	sort.Strings(free)
	k := filepath.Join(t.TempDir(), "inventory.k")
	body := "import forge\n\n" + strings.Join(free, "\n") + "\n" + block +
		"\nskill_inventory_objects = _obs.agent.kubernetes_inventory.objects\n"
	if err := os.WriteFile(k, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runKCL(t, k)
	if err != nil {
		t.Fatalf("evaluate the deploy/%s skill's inventory section: %s\n%s", skill, kclDiagnostics(err), body)
	}
	var doc struct {
		Objects []mldiscover.InventoryObject `json:"skill_inventory_objects"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || len(doc.Objects) == 0 {
		t.Fatalf("the deploy/%s skill's inventory section declares no objects (%v):\n%s", skill, err, out)
	}
	return doc.Objects
}
