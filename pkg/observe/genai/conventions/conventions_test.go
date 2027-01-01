package conventions

import (
	"flag"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.opentelemetry.io/collector/pdata/pcommon"

	"github.com/reliant-labs/forge/pkg/observe/genai"
)

var update = flag.Bool("update", false, "rewrite kcl/genai_normalize_gen.k and kcl/genai_content_gen.k from the tables")

// Typed vectors use the same int64/double values as real collector spans.
func TestTypedVectors(t *testing.T) {
	for _, v := range TypedVectors() {
		t.Run(v.Name, func(t *testing.T) {
			attrs := pcommon.NewMap()
			if err := attrs.FromRaw(v.Input); err != nil {
				t.Fatal(err)
			}
			before := attrs.AsRaw()
			got := NormalizeAttributes(v.TraceID, before)
			if !reflect.DeepEqual(got, v.Want) {
				t.Fatalf("got %#v, want %#v", got, v.Want)
			}
			if !reflect.DeepEqual(before, v.Input) {
				t.Fatal("normalization mutated the input")
			}
			if twice := NormalizeAttributes(v.TraceID, got); !reflect.DeepEqual(twice, got) {
				t.Fatal("normalization is not idempotent")
			}
			if err := attrs.FromRaw(got); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(attrs.AsRaw(), v.Want) {
				t.Fatal("OTLP round trip changed attribute types")
			}
		})
	}
}

func TestTokenCopiesPreserveOTLPIntegers(t *testing.T) {
	// Above float64's exact range: converting through a double loses precision.
	const tokens int64 = 9007199254740993
	for _, r := range Rules() {
		if !strings.HasPrefix(r.Set, "gen_ai.usage.") || r.JSON != nil {
			continue // a JSON source is a double by then: TestJSONNumberRules
		}
		attrs := map[string]any{r.Copy: tokens}
		for _, c := range r.When {
			attrs[c.Key] = c.Equals
		}
		got := NormalizeAttributes("", attrs)
		if got[r.Set] != tokens {
			t.Errorf("%s -> %s: got %#v, want int64 %d", r.Copy, r.Set, got[r.Set], tokens)
		}
		// A direct OTTL attribute copy is type-preserving, not a string or
		// floating-point conversion. Check the actual emitted statement.
		if !strings.HasPrefix(statement(r), "set("+attr(r.Set)+", "+attr(r.Copy)+") where ") {
			t.Errorf("token copy converts its source: %s", statement(r))
		}
		// Canonical zero is present, not missing, and must win.
		attrs[r.Set] = int64(0)
		if got := NormalizeAttributes("", attrs); got[r.Set] != int64(0) {
			t.Errorf("overwrote canonical zero: %#v", got[r.Set])
		}
	}
}

// A JSON source adds its member's number with the type it names, and only
// when the attribute is a JSON object whose member is a number: what OTTL's
// IsDouble guard over ParseJSON admits.
func TestJSONNumberRules(t *testing.T) {
	var n int
	for _, r := range Rules() {
		if r.JSON == nil {
			continue
		}
		n++
		base := map[string]any{}
		for _, c := range r.When {
			base[c.Key] = c.Equals
		}
		with := func(src any) map[string]any {
			attrs := maps.Clone(base)
			attrs[r.JSON.Attr] = src
			return NormalizeAttributes("", attrs)
		}
		object := `{"` + r.JSON.Key + `": 1234}`
		var want any = int64(1234)
		if r.JSON.As == NumberDouble {
			want = float64(1234)
		}
		if got := with(object)[r.Set]; got != want {
			t.Errorf("%s from %s[%s]: got %#v, want %#v", r.Set, r.JSON.Attr, r.JSON.Key, got, want)
		}
		if r.JSON.As == NumberInt {
			// OTTL's Int truncates a double toward zero.
			if got := with(`{"` + r.JSON.Key + `": 12.9}`)[r.Set]; got != int64(12) {
				t.Errorf("%s: 12.9 became %#v, want int64 12", r.Set, got)
			}
		}
		for _, src := range []any{
			`{"` + r.JSON.Key + `": "1234"}`, `{"` + r.JSON.Key + `": null}`, `{"` + r.JSON.Key + `": {"n": 1}}`,
			`{"other": 1}`, `[1234]`, `null`, `1234`, `not json`, ``, int64(1234),
		} {
			if got, ok := with(src)[r.Set]; ok {
				t.Errorf("%s from %s = %#v: added %#v, want nothing", r.Set, r.JSON.Attr, src, got)
			}
		}
		if len(r.JSON.OnlyKeys) != 0 {
			for _, key := range []string{"other", "input_audio", "input,output"} {
				if got, ok := with(`{"` + r.JSON.Key + `":1234,"` + key + `":1}`)[r.Set]; ok {
					t.Errorf("%s: unknown category %s added %#v", r.Set, key, got)
				}
			}
		}
		for _, key := range r.JSON.Add {
			for _, bad := range []string{`null`, `"20"`, `true`, `{}`, `[]`} {
				if got, ok := with(`{"` + r.JSON.Key + `":1234,"` + key + `":` + bad + `}`)[r.Set]; ok {
					t.Errorf("%s: nonnumeric detail %s=%s added %#v", r.Set, key, bad, got)
				}
			}
			if got := with(`{"` + r.JSON.Key + `":12.9,"` + key + `":0.9}`)[r.Set]; got != int64(13) {
				t.Errorf("%s: must add before truncating, got %#v", r.Set, got)
			}
		}
		strs := map[string]string{r.JSON.Attr: object}
		for _, c := range r.When {
			strs[c.Key] = c.Equals
		}
		if got := Normalize("", strs)[r.Set]; got != "1234" {
			t.Errorf("%s: the string-only Normalize got %q, want \"1234\"", r.Set, got)
		}
		attrs := maps.Clone(base)
		attrs[r.JSON.Attr] = object
		attrs[r.Set] = int64(0)
		if got := NormalizeAttributes("", attrs)[r.Set]; got != int64(0) {
			t.Errorf("%s: overwrote a canonical zero with %#v", r.Set, got)
		}
	}
	if n == 0 {
		t.Fatal("no JSON rules")
	}
}

// Every golden vector is what Normalize makes of its input.
func TestNormalizeSatisfiesTheGoldenVectors(t *testing.T) {
	vs := Vectors()
	if len(vs) == 0 {
		t.Fatal("no golden vectors")
	}
	for _, v := range vs {
		t.Run(v.Name, func(t *testing.T) {
			got := Normalize(v.TraceID, v.Input)
			if !reflect.DeepEqual(got, v.Want) {
				t.Errorf("Normalize:\n got %v\nwant %v\nadded %v", got, v.Want, added(v.Input, got))
			}
		})
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func added(in, out map[string]string) map[string]string {
	m := map[string]string{}
	for k, v := range out {
		if _, ok := in[k]; !ok {
			m[k] = v
		}
	}
	return m
}

// Normalisation is additive: every input attribute survives with its value,
// and the input map itself is never modified.
func TestNormalizeIsAdditive(t *testing.T) {
	for _, v := range Vectors() {
		before := maps.Clone(v.Input)
		got := Normalize(v.TraceID, v.Input)
		if !reflect.DeepEqual(v.Input, before) {
			t.Errorf("%s: Normalize modified its input", v.Name)
		}
		for k, want := range v.Input {
			if got[k] != want {
				t.Errorf("%s: %s = %q after normalisation, want the original %q", v.Name, k, got[k], want)
			}
		}
	}
}

// Normalising twice is normalising once: a span that passes two collectors
// (an agent and the gateway) is not changed by the second.
func TestNormalizeIsIdempotent(t *testing.T) {
	for _, v := range Vectors() {
		once := Normalize(v.TraceID, v.Input)
		if twice := Normalize(v.TraceID, once); !reflect.DeepEqual(once, twice) {
			t.Errorf("%s: a second pass changed the span:\n once %v\ntwice %v", v.Name, once, twice)
		}
	}
}

// Every rule adds a canonical key: a name package genai declares. A rule
// that set a convention's own name would be a rename, which this table must
// never do.
func TestEveryRuleSetsACanonicalKey(t *testing.T) {
	canonical := map[string]bool{
		genai.AttrConvention: true, genai.AttrOperationName: true, genai.AttrProviderName: true,
		genai.AttrRequestModel: true, genai.AttrResponseModel: true,
		genai.AttrUsageInputTokens: true, genai.AttrUsageOutputTokens: true,
		genai.AttrUsageCacheReadInputTokens: true, genai.AttrUsageCacheCreationInputTokens: true,
		genai.AttrUsageReasoningOutputTokens: true, genai.AttrCostUSD: true,
		genai.AttrAgentName: true, genai.AttrToolName: true, genai.AttrToolCallID: true,
		genai.AttrNodeID: true, genai.AttrWorkflowName: true, genai.AttrRunID: true,
		genai.AttrConversationID: true, genai.AttrUserID: true,
	}
	for i, r := range Rules() {
		if !canonical[r.Set] {
			t.Errorf("rule %d sets %q, which is not a canonical genai key", i, r.Set)
		}
		if n := btoi(r.Copy != "") + btoi(r.Value != "") + btoi(r.JSON != nil); n != 1 {
			t.Errorf("rule %d (%s): exactly one of Copy, JSON and Value must be set, got %d", i, r.Set, n)
		}
		if r.JSON != nil && (r.JSON.Attr == "" || r.JSON.Key == "" || (r.JSON.As != NumberInt && r.JSON.As != NumberDouble)) {
			t.Errorf("rule %d (%s): a JSON source names its attribute, its key and NumberInt or NumberDouble: %+v", i, r.Set, *r.JSON)
		}
		if r.Unverified && r.Note == "" {
			t.Errorf("rule %d (%s): an unverified rule says what is unverified in Note", i, r.Set)
		}
	}
}

// Every rule that reads a convention's generic keys is confined to spans of
// that convention, so a browser span's session.id is never a conversation.
func TestGenericKeysAreReadOnlyOnTheirConvention(t *testing.T) {
	generic := map[string]bool{"session.id": true, "agent.name": true, "tool.name": true,
		"tool_call.id": true, "graph.node.id": true}
	for i, r := range Rules() {
		if !generic[r.Copy] {
			continue
		}
		if !slices.ContainsFunc(r.When, func(c Cond) bool { return c.Key == genai.AttrConvention && c.Equals != "" }) {
			t.Errorf("rule %d copies the generic %q without a convention condition", i, r.Copy)
		}
	}
}

// The table is plain names and values: nothing a KCL, YAML or OTTL string
// would have to escape.
func TestTheTableNeedsNoEscaping(t *testing.T) {
	plain := regexp.MustCompile(`^[A-Za-z0-9_.:@$-]+$`)
	for i, r := range Rules() {
		strs := []string{r.Set, r.Copy, r.Value}
		if r.JSON != nil {
			strs = append(strs, r.JSON.Attr, r.JSON.Key)
		}
		for _, s := range strs {
			if s != "" && !plain.MatchString(s) {
				t.Errorf("rule %d: %q needs escaping", i, s)
			}
		}
		for _, c := range r.When {
			for _, s := range []string{c.Key, c.Equals} {
				if s != "" && !plain.MatchString(s) {
					t.Errorf("rule %d: condition %q needs escaping", i, s)
				}
			}
		}
	}
}

// One statement per rule, each guarded so it only ever adds.
func TestOTTLStatements(t *testing.T) {
	stmts := OTTL()
	var expanded []Rule
	for _, r := range Rules() {
		n := 1
		if r.JSON != nil {
			n <<= len(r.JSON.Add)
		}
		for range n {
			expanded = append(expanded, r)
		}
	}
	if len(stmts) != len(expanded) {
		t.Fatalf("%d statements for %d expanded rules", len(stmts), len(expanded))
	}
	for i, s := range stmts {
		r := expanded[i]
		guard := `attributes["` + r.Set + `"] == nil`
		if !strings.HasPrefix(s, `set(attributes["`+r.Set+`"], `) || !strings.Contains(s, guard) {
			t.Errorf("statement %d does not guard its own key: %s", i, s)
		}
		if strings.ContainsAny(s, `'\`) {
			t.Errorf("statement %d holds a quote or backslash: %s", i, s)
		}
	}
	want := `set(attributes["gen_ai.request.model"], attributes["llm.model_name"]) where attributes["gen_ai.request.model"] == nil and attributes["llm.model_name"] != nil and attributes["forge.ai.convention"] == "openinference"`
	if !slices.Contains(stmts, want) {
		t.Errorf("no statement\n%s", want)
	}
	want = `set(attributes["gen_ai.usage.input_tokens"], Int(ParseJSON(attributes["langfuse.observation.usage_details"])["prompt_tokens"])) where attributes["gen_ai.usage.input_tokens"] == nil and attributes["langfuse.observation.usage_details"] != nil and attributes["forge.ai.convention"] == "langfuse" and IsDouble(ParseJSON(attributes["langfuse.observation.usage_details"])["prompt_tokens"])`
	if !slices.Contains(stmts, want) {
		t.Errorf("no statement\n%s", want)
	}
	want = `set(attributes["forge.ai.cost.usd"], Double(ParseJSON(attributes["langfuse.observation.cost_details"])["total"])) where attributes["forge.ai.cost.usd"] == nil and attributes["langfuse.observation.cost_details"] != nil and attributes["forge.ai.convention"] == "langfuse" and IsDouble(ParseJSON(attributes["langfuse.observation.cost_details"])["total"])`
	if !slices.Contains(stmts, want) {
		t.Errorf("no statement\n%s", want)
	}
	want = `set(attributes["forge.ai.run.id"], trace_id.string) where attributes["forge.ai.run.id"] == nil and attributes["forge.ai.convention"] == "openllmetry" and attributes["traceloop.workflow.name"] != nil`
	if !slices.Contains(stmts, want) {
		t.Errorf("no statement\n%s", want)
	}
}

// OTTL evaluates a where clause's conditions left to right and stops at the
// first false one, so every condition that parses an attribute must come
// after the cheap ones: the target's == nil, the source's != nil and the
// convention. Otherwise ParseJSON(nil) errors on every span that lacks the
// attribute, and a gateway running with error_mode ignore logs a warning per
// span for a rule that simply does not apply.
func TestOTTLChecksCheapConditionsBeforeParsing(t *testing.T) {
	parsed := regexp.MustCompile(`ParseJSON\((attributes\["[^"]+"\])\)`)
	for i, s := range OTTL() {
		_, where, ok := strings.Cut(s, " where ")
		if !ok {
			t.Fatalf("statement %d has no where clause: %s", i, s)
		}
		conds := strings.Split(where, " and ")
		first := slices.IndexFunc(conds, func(c string) bool { return strings.Contains(c, "ParseJSON(") })
		if first < 0 {
			continue
		}
		for _, c := range conds[first:] {
			if !strings.Contains(c, "ParseJSON(") {
				t.Errorf("statement %d checks %q after a parse:\n%s", i, c, s)
			}
		}
		if !strings.HasSuffix(conds[0], " == nil") {
			t.Errorf("statement %d does not check its target first:\n%s", i, s)
		}
		seen := map[string]bool{}
		for _, m := range parsed.FindAllStringSubmatch(where, -1) {
			if !seen[m[1]] && !slices.Contains(conds[:first], m[1]+" != nil") {
				t.Errorf("statement %d parses %s before checking it is set:\n%s", i, m[1], s)
			}
			seen[m[1]] = true
		}
		if !slices.ContainsFunc(conds[:first], func(c string) bool { return strings.HasPrefix(c, `attributes["forge.ai.convention"] == `) }) {
			t.Errorf("statement %d parses before checking the convention:\n%s", i, s)
		}
	}
}

// kcl/genai_normalize_gen.k is OTTL() for the KCL module, so a collector
// config written in KCL (the hosted gateway's) is generated from this
// table. `go test ./pkg/observe/genai/conventions -run TestKCLStatements -update`
// rewrites it.
func TestKCLStatementsMatchTheTable(t *testing.T) {
	path := filepath.Join("..", "..", "..", "..", "kcl", "genai_normalize_gen.k")
	want := kclFile()
	if *update {
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Errorf("%s is stale: run go test ./pkg/observe/genai/conventions -run TestKCLStatements -update", path)
	}
}
