package testreport_test

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/pkg/testreport"
)

const vitestOneCase = `"testResults":[{"name":"/w/a.test.ts","status":"passed","assertionResults":[{"ancestorTitles":["a"],"title":"b","status":"passed","duration":2}]}]`

// The keys come in any order, and what the parser does not read is skipped
// whatever its shape, before and after the results.
func TestParseVitest_SkipsWhatItDoesNotRead(t *testing.T) {
	for name, doc := range map[string]string{
		"results only":           `{` + vitestOneCase + `}`,
		"coverage map after":     `{"numTotalTests":1,` + vitestOneCase + `,"coverageMap":{"/w/a.ts":{"s":{"0":1},"l":[[1,2],{}]}}}`,
		"coverage map before":    `{"coverageMap":{"testResults":[1]},` + vitestOneCase + `}`,
		"scalars and nulls":      `{"success":true,"startTime":1.5,"snapshot":null,"x":"y",` + vitestOneCase + `}`,
		"empty containers":       `{"a":{},"b":[],` + vitestOneCase + `}`,
		"unread keys in a file":  `{"testResults":[{"startTime":1,"meta":{"a":[1]},"name":"/w/a.test.ts","assertionResults":[{"ancestorTitles":["a"],"title":"b","status":"passed","meta":{},"tags":[]}]}]}`,
		"another case of letter": `{"TestResults":[{"name":"/w/a.test.ts","assertionResults":[{"ancestorTitles":["a"],"title":"b","status":"passed"}]}]}`,
	} {
		r, err := testreport.ParseResults(strings.NewReader(doc), testreport.ResultsOptions{Format: testreport.FormatVitest, Root: "/w"})
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(r.Cases) != 1 || r.Cases[0].ID.String() != "ts:a.test.ts:a > b" || r.Totals.Passed != 1 {
			t.Errorf("%s: cases %+v, totals %+v", name, r.Cases, r.Totals)
		}
	}
	r, err := testreport.ParseResults(strings.NewReader(`{"numTotalTests":0}`), testreport.ResultsOptions{Format: testreport.FormatVitest})
	if err != nil || len(r.Cases) != 0 {
		t.Errorf("a run of no tests = %+v, %v", r, err)
	}
}

func TestParseVitest_RefusesWhatIsNoReport(t *testing.T) {
	opts := testreport.ResultsOptions{Format: testreport.FormatVitest}
	for name, doc := range map[string]string{
		"no results":                 `{"success":true}`,
		"null results":               `{"testResults":null}`,
		"results of another shape":   `{"testResults":{}}`,
		"a list":                     `[]`,
		"null":                       `null`,
		"not JSON":                   `nope`,
		"cut off in the results":     `{"testResults":[{"name":"a"`,
		"cut off after the results":  `{` + vitestOneCase,
		"cut off in a skipped value": `{` + vitestOneCase + `,"coverageMap":{"a":[1`,
		"nested without end":         `{"x":` + strings.Repeat("[", 20000),
	} {
		_, err := testreport.ParseResults(strings.NewReader(doc), opts)
		if err == nil || errors.Is(err, testreport.ErrNoInput) {
			t.Errorf("%s: err = %v, want a refusal that is not ErrNoInput", name, err)
		}
	}
	if _, err := testreport.ParseResults(strings.NewReader(" \n"), opts); !errors.Is(err, testreport.ErrNoInput) {
		t.Errorf("an empty input: %v, want ErrNoInput", err)
	}
	opts.Limits.MaxInputBytes = 200
	var le *testreport.LimitError
	doc := `{` + vitestOneCase + `,"coverageMap":{"a":"` + strings.Repeat("x", 1000) + `"}}`
	if _, err := testreport.ParseResults(strings.NewReader(doc), opts); !errors.As(err, &le) {
		t.Errorf("an input over the limit: %v, want a LimitError", err)
	}
}

// A report with coverage on is mostly its coverage map. Parsing it must not
// hold the document: a caller that parses under a memory limit ran out of it.
func TestParseVitest_DoesNotHoldTheCoverageMap(t *testing.T) {
	const files = 4000 // of about 8 KiB: 32 MiB
	entry := `{"s":{` + strings.TrimSuffix(strings.Repeat(`"1":1234,`, 900), ",") + `}}`
	var before, during runtime.MemStats
	i := 0
	coverage := readerFunc(func(p []byte) (int, error) {
		if i == files {
			runtime.GC()
			runtime.ReadMemStats(&during)
			return 0, io.EOF
		}
		sep := ","
		if i == 0 {
			sep = ""
		}
		n := copy(p, fmt.Sprintf(`%s"/w/f%d.ts":%s`, sep, i, entry))
		if n < len(entry) {
			return 0, io.ErrShortBuffer // one read holds one entry
		}
		i++
		return n, nil
	})
	doc := io.MultiReader(strings.NewReader(`{`+vitestOneCase+`,"coverageMap":{`), coverage, strings.NewReader(`}}`))
	runtime.GC()
	runtime.ReadMemStats(&before)
	r, err := testreport.ParseResults(doc, testreport.ResultsOptions{Format: testreport.FormatVitest})
	if err != nil || len(r.Cases) != 1 {
		t.Fatalf("parse = %+v, %v", r, err)
	}
	if held := int64(during.HeapAlloc) - int64(before.HeapAlloc); held > 4<<20 {
		t.Errorf("the parser held %d KiB at the end of a %d KiB coverage map", held>>10, files*len(entry)>>10)
	}
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }
