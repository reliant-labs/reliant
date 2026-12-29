package profilequery

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

var snapNow = time.Date(2026, 12, 17, 3, 32, 51, 0, time.UTC)

// An instance narrows every read to its samples: the raw tier for a range,
// the instance's own newest snapshot for a gauge, and the instance id is a
// bound parameter, never part of the statement.
func TestQuerySQL_Instance(t *testing.T) {
	q := Query{Service: "workers", SampleType: "cpu", Env: "prod", Instance: "workers-6bd9f45bb4-cvfw5", From: snapNow.Add(-time.Hour), To: snapNow}
	sql, params := q.SQL()
	if sql != InstanceRangeSQL || params["pod"] != q.Instance || params["svc"] != "workers" || params["env"] != "prod" {
		t.Errorf("cpu with an instance: %s %v", sql, params)
	}
	if strings.Contains(sql, "profile_samples_1m") || strings.Contains(sql, q.Instance) {
		t.Errorf("an instance's range must read the raw tier with a bound pod:\n%s", sql)
	}
	q.SampleType = "inuse_space"
	sql, params = q.SQL()
	if sql != InstanceSnapshotSQL || params["pod"] != q.Instance || params["since"] != fmt.Sprint(snapNow.Add(-SnapshotLookback).Unix()) {
		t.Errorf("gauge with an instance: %s %v", sql, params)
	}
	q.Instance = ""
	if sql, _ := q.SQL(); sql != SnapshotSQL {
		t.Errorf("gauge without an instance reads SnapshotSQL, got %s", sql)
	}
	q.SampleType = "cpu"
	if sql, _ := q.SQL(); sql != RangeSQL {
		t.Errorf("cpu without an instance reads RangeSQL, got %s", sql)
	}
}

// Named snapshots are read by id, the ids bound as an array parameter.
func TestQuerySQL_ProfileIDs(t *testing.T) {
	q := Query{Service: "workers", SampleType: "inuse_space", ProfileIDs: []string{"0c704e14", "it's"}, From: snapNow, To: snapNow.Add(time.Second)}
	sql, params := q.SQL()
	if sql != SnapshotStacksSQL || params["ids"] != `['0c704e14','it\'s']` || params["to"] != fmt.Sprint(snapNow.Unix()+1) {
		t.Errorf("%s %v", sql, params)
	}
	sql, params = q.SnapshotsSQL()
	if sql != SnapshotsSQL || params["pod"] != "" || params["type"] != "inuse_space" {
		t.Errorf("%s %v", sql, params)
	}
}

// The listing parses whatever a client made of ClickHouse's numbers: quoted
// 64-bit integers, floats, a string time; an absent trigger is periodic.
func TestParseSnapshots(t *testing.T) {
	rows := `{"profile_id":"b","time_ns":"1797478119981202217","pod":"w-1","env":"prod","unit":"bytes","total":"305522094","stacks":"186","trigger":""}
{"profile_id":"a","time_ns":"1797470900416514168","pod":"w-1","env":"prod","unit":"","total":86567053,"stacks":155.0,"trigger":"memory_pressure"}
`
	got, err := ParseSnapshots(strings.NewReader(rows), "inuse_space")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d snapshots", len(got))
	}
	if got[0].ProfileID != "a" || got[0].Trigger != TriggerMemoryPressure || got[0].Unit != "bytes" || got[0].Stacks != 155 || got[0].Total != 86567053 {
		t.Errorf("oldest = %+v", got[0])
	}
	want := time.Date(2026, 12, 17, 3, 28, 39, 981202217, time.UTC)
	if !got[1].Time.Equal(want) || got[1].Trigger != TriggerInterval || got[1].Total != 305522094 || got[1].Instance != "w-1" || got[1].Env != "prod" || got[1].SampleType != "inuse_space" {
		t.Errorf("newest = %+v", got[1])
	}
	if _, err := ParseSnapshots(strings.NewReader(`{"time_ns":"soon"}`), "inuse_space"); err == nil {
		t.Error("a bad time parsed")
	}
}

// NewestSnapshots picks what SnapshotSQL reads: each instance's newest in
// the range, an instance that sent none in the range left out; with none in
// the range at all, the newest as last measured.
func TestNewestSnapshots(t *testing.T) {
	at := func(d time.Duration) time.Time { return snapNow.Add(-d) }
	snaps := []Snapshot{
		{ProfileID: "old-a", Instance: "a", Env: "prod", Time: at(3 * time.Hour)},
		{ProfileID: "dead", Instance: "dead", Env: "prod", Time: at(20 * time.Hour)},
		{ProfileID: "a1", Instance: "a", Env: "prod", Time: at(50 * time.Minute)},
		{ProfileID: "a2", Instance: "a", Env: "prod", Time: at(4 * time.Minute)},
		{ProfileID: "b1", Instance: "b", Env: "prod", Time: at(30 * time.Minute)},
		{ProfileID: "b-staging", Instance: "b", Env: "staging", Time: at(10 * time.Minute)},
	}
	ids := func(ss []Snapshot) string {
		var out []string
		for _, s := range ss {
			out = append(out, s.ProfileID)
		}
		return strings.Join(out, ",")
	}
	if got := ids(NewestSnapshots(snaps, at(time.Hour), snapNow)); got != "b1,b-staging,a2" {
		t.Errorf("in range = %s", got)
	}
	// Nothing in the last hour before 2h ago: the window moves back to end
	// at the newest snapshot, old-a.
	if got := ids(NewestSnapshots(snaps, at(3*time.Hour-time.Minute), at(2*time.Hour))); got != "old-a" {
		t.Errorf("moved back = %s", got)
	}
	// One instance (the listing was filtered to it): its newest before T.
	var a []Snapshot
	for _, s := range snaps {
		if s.Instance == "a" {
			a = append(a, s)
		}
	}
	if got := ids(NewestSnapshots(a, at(70*time.Minute), at(5*time.Minute))); got != "a1" {
		t.Errorf("one instance before T = %s", got)
	}
	if got := NewestSnapshots(nil, at(time.Hour), snapNow); got != nil {
		t.Errorf("none = %v", got)
	}
}

// A stack read as one string splits back into frames.
func TestParse_StackString(t *testing.T) {
	p, err := Parse(strings.NewReader(`{"stack":"main.main;pkg.Merge;pkg.addBlock","unit":"bytes","value":207}`+"\n"), Query{SampleType: "inuse_space"})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Stacks) != 1 || strings.Join(p.Stacks[0].Frames, "|") != "main.main|pkg.Merge|pkg.addBlock" || p.Stacks[0].Value != 207 || p.Unit != "bytes" {
		t.Errorf("%+v", p)
	}
}
