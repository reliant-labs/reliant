package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/forge/pkg/profilequery"
)

func fakeProfileRunner(services, rows string) (profileRunner, *[]string) {
	var seen []string
	return func(_ context.Context, sql string, params map[string]string) ([]byte, error) {
		seen = append(seen, sql)
		if strings.Contains(sql, "GROUP BY service") {
			return []byte(services), nil
		}
		return []byte(rows), nil
	}, &seen
}

const cliRows = `{"frames":["main.main","main.work"],"unit":"nanoseconds","value":"500"}` + "\n"

func TestObserveProfileFoldedForTheOnlyProfiledService(t *testing.T) {
	run, _ := fakeProfileRunner(`{"service":"api","rows":"9"}`+"\n", cliRows)
	var out, errb bytes.Buffer
	err := runObsProfile(context.Background(), &out, &errb, obsProfileOpts{sampleType: "cpu", since: time.Hour, format: "folded"}, run)
	if err != nil {
		t.Fatal(err)
	}
	if out.String() != "main.main;main.work 500\n" {
		t.Errorf("output = %q", out.String())
	}
}

func TestObserveProfileAsksWhichServiceWhenSeveralSentProfiles(t *testing.T) {
	run, _ := fakeProfileRunner(`{"service":"api","rows":"9"}`+"\n"+`{"service":"worker","rows":"3"}`+"\n", cliRows)
	err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, obsProfileOpts{sampleType: "cpu", since: time.Hour, format: "folded"}, run)
	if err == nil || !strings.Contains(err.Error(), "api, worker") {
		t.Errorf("want an error naming both services, got %v", err)
	}
}

func TestObserveProfileSaysWhyWhenThereIsNothing(t *testing.T) {
	run, _ := fakeProfileRunner("", "")
	err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, obsProfileOpts{sampleType: "cpu", since: time.Hour, format: "folded"}, run)
	if err == nil || !strings.Contains(err.Error(), "no service has sent profiles") {
		t.Errorf("got %v", err)
	}
	err = runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, obsProfileOpts{service: "api", sampleType: "cpu", since: time.Hour, format: "folded"}, run)
	if err == nil || !strings.Contains(err.Error(), "no profile samples") {
		t.Errorf("got %v", err)
	}
}

func TestObserveProfileSQLFlagRunsNothing(t *testing.T) {
	run := func(context.Context, string, map[string]string) ([]byte, error) {
		return nil, errors.New("must not run")
	}
	var out bytes.Buffer
	err := runObsProfile(context.Background(), &out, &bytes.Buffer{}, obsProfileOpts{service: "api", sampleType: "cpu", since: time.Hour, format: "pprof", printSQL: true}, run)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "profile_samples_1m") || !strings.Contains(out.String(), `{svc} = "api"`) {
		t.Errorf("--sql output = %s", out.String())
	}
}

func TestObserveProfileRejectsBadInput(t *testing.T) {
	run, _ := fakeProfileRunner("", "")
	for name, o := range map[string]obsProfileOpts{
		"bad format":         {service: "a", sampleType: "cpu", since: time.Hour, format: "svg"},
		"span without trace": {service: "a", sampleType: "cpu", since: time.Hour, format: "folded", span: "ab"},
		"empty range":        {service: "a", sampleType: "cpu", since: 0, format: "folded"},
		"bad from":           {service: "a", sampleType: "cpu", since: time.Hour, format: "folded", from: "yesterday"},
	} {
		if err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, o, run); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestObserveProfileByTraceNeedsNoService(t *testing.T) {
	run, seen := fakeProfileRunner("", cliRows)
	var out bytes.Buffer
	err := runObsProfile(context.Background(), &out, &bytes.Buffer{}, obsProfileOpts{trace: "0af7651916cd43dd8448eb211c80319c", sampleType: "cpu", since: time.Hour, format: "folded"}, run)
	if err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 1 || !strings.Contains((*seen)[0], "otel_profiles") {
		t.Errorf("a trace export should make exactly one raw-tier query, saw %v", *seen)
	}
}

// snapshotRunner answers the snapshots listing with list and any other
// statement with stacks, recording every statement and its parameters.
type snapshotRunner struct {
	list, stacks string
	sqls         []string
	params       []map[string]string
}

func (r *snapshotRunner) run(_ context.Context, sql string, params map[string]string) ([]byte, error) {
	r.sqls = append(r.sqls, sql)
	r.params = append(r.params, params)
	if sql == profilequery.SnapshotsSQL {
		return []byte(r.list), nil
	}
	return []byte(r.stacks), nil
}

// 2026-12-17T03:28:39.981202217Z and 2026-12-17T01:28:20.416514168Z.
const snapshotRows = `{"profile_id":"0c704e14bc11f1ee9b44c7757a835f84","time_ns":"1797478119981202217","pod":"w-cvfw5","env":"prod","unit":"bytes","total":"305522094","stacks":"186","trigger":""}
{"profile_id":"60ce66e4a09f29d64bac1b7180271423","time_ns":"1797470900416514168","pod":"w-cvfw5","env":"prod","unit":"bytes","total":"86567053","stacks":"155","trigger":"memory_pressure"}
`

const snapshotStacks = `{"stack":"main.main;testreport.Merge;testreport.addBlock","unit":"bytes","value":"206494992"}
{"stack":"main.main;other","unit":"bytes","value":"99027102"}
`

// --pod with --before on the live heap reads the one snapshot nearest
// before T, names it on stderr, and reads exactly that snapshot's stacks.
func TestObserveProfilePodBeforeReadsTheSnapshotNearestBefore(t *testing.T) {
	r := &snapshotRunner{list: snapshotRows, stacks: snapshotStacks}
	var out, errb bytes.Buffer
	o := obsProfileOpts{service: "w", sampleType: "inuse_space", since: time.Hour, format: "folded", pod: "w-cvfw5", before: "2026-12-17T03:32:51Z"}
	if err := runObsProfile(context.Background(), &out, &errb, o, r.run); err != nil {
		t.Fatal(err)
	}
	if len(r.sqls) != 2 || r.sqls[0] != profilequery.SnapshotsSQL || r.sqls[1] != profilequery.SnapshotStacksSQL {
		t.Fatalf("statements = %v", r.sqls)
	}
	before := time.Date(2026, 12, 17, 3, 32, 51, 0, time.UTC)
	if p := r.params[0]; p["pod"] != "w-cvfw5" || p["to"] != fmt.Sprint(before.Unix()+1) || p["from"] != fmt.Sprint(before.Unix()+1-24*3600) {
		t.Errorf("listing params = %v", p)
	}
	if p := r.params[1]; p["ids"] != "['0c704e14bc11f1ee9b44c7757a835f84']" || p["from"] != "1797478119" || p["to"] != "1797478120" {
		t.Errorf("stacks params = %v", p)
	}
	if want := "main.main;testreport.Merge;testreport.addBlock 206494992\nmain.main;other 99027102\n"; out.String() != want {
		t.Errorf("output = %q", out.String())
	}
	for _, want := range []string{"2026-12-17T03:28:39.981202217Z", "pod w-cvfw5", "4m11s before 2026-12-17T03:32:51Z", "profile 0c704e14bc11f1ee9b44c7757a835f84", "305522094 bytes, interval"} {
		if !strings.Contains(errb.String(), want) {
			t.Errorf("stderr = %q, want %q", errb.String(), want)
		}
	}
}

// With no snapshot before T, the error says how to list them.
func TestObserveProfilePodBeforeWithNoSnapshot(t *testing.T) {
	r := &snapshotRunner{}
	o := obsProfileOpts{service: "w", sampleType: "inuse_space", since: time.Hour, format: "folded", pod: "w-cvfw5", before: "2026-12-17T03:32:51Z"}
	err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, o, r.run)
	if err == nil || !strings.Contains(err.Error(), "--snapshots") || len(r.sqls) != 1 {
		t.Errorf("err = %v after %d statements", err, len(r.sqls))
	}
}

// --snapshots lists inuse_space by default, one JSON object per line,
// oldest first, in the shape a workflow parses.
func TestObserveProfileSnapshotsListing(t *testing.T) {
	r := &snapshotRunner{list: snapshotRows}
	var out bytes.Buffer
	o := obsProfileOpts{service: "w", sampleType: "cpu", since: 6 * time.Hour, format: "pprof", snapshots: true, to: "2026-12-17T06:00:00Z"}
	if err := runObsProfile(context.Background(), &out, &bytes.Buffer{}, o, r.run); err != nil {
		t.Fatal(err)
	}
	if len(r.sqls) != 1 || r.params[0]["type"] != "inuse_space" || r.params[0]["pod"] != "" {
		t.Errorf("statements %v, params %v", r.sqls, r.params)
	}
	want := `{"time":"2026-12-17T01:28:20.416514168Z","pod":"w-cvfw5","env":"prod","type":"inuse_space","total":86567053,"unit":"bytes","stacks":155,"profile_id":"60ce66e4a09f29d64bac1b7180271423","trigger":"memory_pressure"}
{"time":"2026-12-17T03:28:39.981202217Z","pod":"w-cvfw5","env":"prod","type":"inuse_space","total":305522094,"unit":"bytes","stacks":186,"profile_id":"0c704e14bc11f1ee9b44c7757a835f84","trigger":"interval"}
`
	if out.String() != want {
		t.Errorf("output =\n%s\nwant\n%s", out.String(), want)
	}
	// A gauge --type given is listed; an accumulated one is refused.
	o.typeSet, o.sampleType = true, "goroutine"
	r.params = nil
	if err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, o, r.run); err != nil || r.params[0]["type"] != "goroutine" {
		t.Errorf("goroutine: %v %v", err, r.params)
	}
	o.sampleType = "cpu"
	if err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, o, r.run); err == nil || !strings.Contains(err.Error(), "gauge") {
		t.Errorf("cpu: %v", err)
	}
}

// CPU with --pod reads the raw tier for that instance; --before without
// --pod reads the range ending at T from the aggregate.
func TestObserveProfileCPUPodAndBefore(t *testing.T) {
	r := &snapshotRunner{stacks: snapshotStacks}
	o := obsProfileOpts{service: "w", sampleType: "cpu", since: time.Hour, format: "folded", pod: "w-cvfw5", before: "2026-12-17T03:32:51Z"}
	if err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, o, r.run); err != nil {
		t.Fatal(err)
	}
	before := time.Date(2026, 12, 17, 3, 32, 51, 0, time.UTC)
	if r.sqls[0] != profilequery.InstanceRangeSQL || r.params[0]["pod"] != "w-cvfw5" || r.params[0]["to"] != fmt.Sprint(before.Unix()) || r.params[0]["from"] != fmt.Sprint(before.Add(-time.Hour).Unix()) {
		t.Errorf("%s %v", r.sqls[0], r.params[0])
	}
	o.pod = ""
	r.sqls, r.params = nil, nil
	if err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, o, r.run); err != nil {
		t.Fatal(err)
	}
	if r.sqls[0] != profilequery.RangeSQL || r.params[0]["to"] != fmt.Sprint(before.Unix()) {
		t.Errorf("%s %v", r.sqls[0], r.params[0])
	}
}

// What the new flags cannot read is refused before anything runs.
func TestObserveProfileRefusesBadPodBeforeSnapshots(t *testing.T) {
	r := &snapshotRunner{}
	base := obsProfileOpts{service: "w", sampleType: "inuse_space", since: time.Hour, format: "folded"}
	for name, f := range map[string]func(*obsProfileOpts){
		"before and to": func(o *obsProfileOpts) { o.before, o.to = "2026-12-17T03:32:51Z", "2026-12-17T04:00:00Z" },
		"bad before":    func(o *obsProfileOpts) { o.before = "03:32" },
		"before and trace": func(o *obsProfileOpts) {
			o.before, o.trace = "2026-12-17T03:32:51Z", "0af7651916cd43dd8448eb211c80319c"
		},
		"pod injection":       func(o *obsProfileOpts) { o.pod = "w' OR 1=1 --" },
		"pod and trace":       func(o *obsProfileOpts) { o.pod, o.trace = "w-1", "0af7651916cd43dd8448eb211c80319c" },
		"snapshots and list":  func(o *obsProfileOpts) { o.snapshots, o.listServices = true, true },
		"snapshots and trace": func(o *obsProfileOpts) { o.snapshots, o.trace = true, "0af7651916cd43dd8448eb211c80319c" },
	} {
		o := base
		f(&o)
		if err := runObsProfile(context.Background(), &bytes.Buffer{}, &bytes.Buffer{}, o, r.run); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if len(r.sqls) != 0 {
		t.Errorf("a refused read ran %v", r.sqls)
	}
}
