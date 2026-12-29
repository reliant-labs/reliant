package promread

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestQuoteReadsBackAsTheValue(t *testing.T) {
	for _, s := range []string{"", "api", `a"b`, `back\slash`, "line\nbreak", `"} or vector(1) #`, "✓ unicode", "\x00\xff"} {
		q := Quote(s)
		got, err := strconv.Unquote(q)
		if err != nil || got != s {
			t.Errorf("Quote(%q) = %s, unquotes to %q, %v", s, q, got, err)
		}
	}
}

// FuzzQuote: no value ends the literal early or reads back as anything but
// itself, so a value can never inject PromQL.
func FuzzQuote(f *testing.F) {
	for _, s := range []string{"", `"`, `\`, "\n", `"} or vector(1) #`, "\x80"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		q := Quote(s)
		if len(q) < 2 || q[0] != '"' || q[len(q)-1] != '"' {
			t.Fatalf("Quote(%q) = %s is not one double-quoted literal", s, q)
		}
		if strings.ContainsAny(q, "\n\r") {
			t.Fatalf("Quote(%q) = %s holds a raw line break", s, q)
		}
		// Every inner '"' is escaped: the literal cannot end before its last byte.
		inner := q[1 : len(q)-1]
		for i := 0; i < len(inner); i++ {
			if inner[i] == '\\' {
				i++
				continue
			}
			if inner[i] == '"' {
				t.Fatalf("Quote(%q) = %s ends early at byte %d", s, q, i+1)
			}
		}
		if got, err := strconv.Unquote(q); err != nil || got != s {
			t.Fatalf("Quote(%q) = %s reads back as %q, %v", s, q, got, err)
		}
	})
}

func TestSelectorOfValidatesAndSorts(t *testing.T) {
	s, err := SelectorOf(map[string]string{"cluster": "eu", "app": `x"y`})
	if err != nil {
		t.Fatal(err)
	}
	m, err := Metric("vllm:e2e_request_latency_seconds_count", s.With(Eq("service_name", "opt")))
	if err != nil {
		t.Fatal(err)
	}
	want := `{__name__="vllm:e2e_request_latency_seconds_count",app="x\"y",cluster="eu",service_name="opt"}`
	if m != want {
		t.Errorf("Metric = %s, want %s", m, want)
	}
	for _, bad := range []map[string]string{
		{"a=~\".*\"} or vector(1) #": "x"},
		{"__name__": "x"},
		{"cluster": ""},
		{"1abc": "x"},
	} {
		if _, err := SelectorOf(bad); err == nil {
			t.Errorf("SelectorOf(%v) accepted", bad)
		}
	}
}

func TestMetricRefusesWhatIsNotAName(t *testing.T) {
	if _, err := Metric(`up} or vector(1`, nil); err == nil {
		t.Error("a metric name that is not one was accepted")
	}
	if _, err := Metric("up", Selector{{Name: "a b", Op: OpEq, Value: "x"}}); err == nil {
		t.Error("a matcher name that is not a label name was accepted")
	}
	if _, err := Metric("up", Selector{{Name: "a", Op: "!~", Value: ".*"}}); err == nil {
		t.Error("an operator forge does not write was accepted")
	}
	if got, _ := Metric("up", Selector{Re("code", "5..")}); got != `{__name__="up",code=~"5.."}` {
		t.Errorf("Re = %s", got)
	}
	if got, _ := MetricMatching("vllm:.*", Selector{Eq("a", "x")}); got != `{__name__=~"vllm:.*",a="x"}` {
		t.Errorf("MetricMatching = %s", got)
	}
	if got, _ := Metric("up", Selector{Neq("service_version", "")}); got != `{__name__="up",service_version!=""}` {
		t.Errorf("Neq empty = %s", got)
	}
}

func TestRangeAndBy(t *testing.T) {
	if r := Range(15 * time.Minute); r != "[900s]" {
		t.Errorf("Range = %s", r)
	}
	if r := Range(10 * time.Millisecond); r != "[1s]" {
		t.Errorf("a sub-second range is one second: %s", r)
	}
	if b, err := By("le", "service_name"); err != nil || b != "by (le, service_name)" {
		t.Errorf("By = %s, %v", b, err)
	}
	if _, err := By("a)"); err == nil {
		t.Error("By accepted a name that is not a label name")
	}
}
