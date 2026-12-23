package promread

// THE PROMQL BUILDER. PromQL has no bind parameters, so every value a query
// carries (a service name, a release version, a namespace, a declared
// selector's value) is quoted by Quote, the one escaping function, and every
// label and metric name is validated against the Prometheus name grammar
// before it is written. A metric is always selected by its __name__ matcher,
// so a name with a ':' (vLLM's) needs no special case.

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// labelNameRE is the Prometheus data model's label name grammar (the legacy
// one every server accepts).
var labelNameRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// metricNameRE is the metric name grammar: a label name that may hold ':'.
var metricNameRE = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)

// ValidLabelName reports whether s is a label name a selector may carry.
// Names starting with "__" are reserved to Prometheus and are not.
func ValidLabelName(s string) bool {
	return labelNameRE.MatchString(s) && !strings.HasPrefix(s, "__")
}

// ValidMetricName reports whether s is a metric name.
func ValidMetricName(s string) bool { return metricNameRE.MatchString(s) }

// Quote renders s as a PromQL double-quoted string literal. PromQL unquotes a
// string as Go does, so strconv.Quote's output reads back as exactly s, and
// no input can end the literal early.
func Quote(s string) string { return strconv.Quote(s) }

// Matcher operators.
const (
	OpEq  = "="
	OpNeq = "!="
	// OpRe is a regex match. Only forge's own fixed patterns use it (a
	// status class), never a declared value.
	OpRe = "=~"
)

// Matcher is one label matcher: a validated name, an operator and a value
// that is always quoted.
type Matcher struct {
	Name  string
	Op    string
	Value string
}

// Eq matches series whose label name equals value; with value "", series
// without the label.
func Eq(name, value string) Matcher { return Matcher{Name: name, Op: OpEq, Value: value} }

// Neq matches series whose label name differs from value; with value "",
// series that carry the label.
func Neq(name, value string) Matcher { return Matcher{Name: name, Op: OpNeq, Value: value} }

// Re matches series whose label name fully matches the RE2 pattern. The
// pattern is quoted like any value; callers pass only fixed patterns.
func Re(name, pattern string) Matcher { return Matcher{Name: name, Op: OpRe, Value: pattern} }

func (m Matcher) String() string { return m.Name + m.Op + Quote(m.Value) }

// Selector is a set of matchers ANDed together, written in the order given.
type Selector []Matcher

// SelectorOf builds a selector from label = value pairs (a declared
// selector), sorted by name so the query text is stable. A name that is not a
// label name, or an empty value, is an error: an empty value would match
// series WITHOUT the label.
func SelectorOf(pairs map[string]string) (Selector, error) {
	names := make([]string, 0, len(pairs))
	for k := range pairs {
		names = append(names, k)
	}
	sort.Strings(names)
	s := make(Selector, 0, len(names))
	for _, k := range names {
		if !ValidLabelName(k) {
			return nil, fmt.Errorf("selector key %q is not a label name", k)
		}
		if pairs[k] == "" {
			return nil, fmt.Errorf("selector %s has an empty value", k)
		}
		s = append(s, Eq(k, pairs[k]))
	}
	return s, nil
}

// With returns s with ms appended (s itself is not changed).
func (s Selector) With(ms ...Matcher) Selector {
	out := make(Selector, 0, len(s)+len(ms))
	return append(append(out, s...), ms...)
}

// Validate checks every matcher's name and operator.
func (s Selector) Validate() error {
	for _, m := range s {
		if !ValidLabelName(m.Name) {
			return fmt.Errorf("%q is not a label name", m.Name)
		}
		if m.Op != OpEq && m.Op != OpNeq && m.Op != OpRe {
			return fmt.Errorf("matcher %s: operator %q is not =, != or =~", m.Name, m.Op)
		}
	}
	return nil
}

// Metric renders the selector of metric name under s:
// `{__name__="name",a="x"}`. It is an error when name is not a metric name or
// a matcher is invalid.
func Metric(name string, s Selector) (string, error) {
	if !ValidMetricName(name) {
		return "", fmt.Errorf("%q is not a metric name", name)
	}
	if err := s.Validate(); err != nil {
		return "", err
	}
	parts := make([]string, 0, len(s)+1)
	parts = append(parts, "__name__="+Quote(name))
	for _, m := range s {
		parts = append(parts, m.String())
	}
	return "{" + strings.Join(parts, ",") + "}", nil
}

// MetricMatching renders a selector of every metric whose name fully matches
// the RE2 pattern, under s: the alias probe's `{__name__=~"vllm:.*"}`.
func MetricMatching(pattern string, s Selector) (string, error) {
	if err := s.Validate(); err != nil {
		return "", err
	}
	parts := []string{"__name__=~" + Quote(pattern)}
	for _, m := range s {
		parts = append(parts, m.String())
	}
	return "{" + strings.Join(parts, ",") + "}", nil
}

// Range renders a range duration in whole seconds, at least one: `[900s]`.
func Range(d time.Duration) string {
	s := int64(d / time.Second)
	if s < 1 {
		s = 1
	}
	return "[" + strconv.FormatInt(s, 10) + "s]"
}

// By renders a `by (a, b)` clause over validated label names.
func By(labels ...string) (string, error) {
	for _, l := range labels {
		if !ValidLabelName(l) {
			return "", fmt.Errorf("%q is not a label name", l)
		}
	}
	return "by (" + strings.Join(labels, ", ") + ")", nil
}
