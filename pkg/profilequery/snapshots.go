package profilequery

// One instance's samples, and the snapshots of a gauge one by one: what an
// OOM post-mortem reads. A gauge sample type (IsSnapshot) arrives as whole
// snapshots, one ProfileId each, in the raw tier (24h); SnapshotsSQL lists
// them, NewestSnapshots picks the ones a read at a time shows, and a Query
// with ProfileIDs reads exactly those (SnapshotStacksSQL).
//
// The statements here select a row's stack as one string (frames joined by
// StackSeparator) and a snapshot's time as a string of Unix nanoseconds, so
// they read the same through a client that cannot carry arrays or 64-bit
// integers (`forge obs query` on a hosted env).

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"time"
)

// StackSeparator joins a stack's frames, root first, in the `stack` column of
// the statements that select one string per stack (and in collapsed stacks).
const StackSeparator = ";"

// TriggerAttribute is the profile-level attribute (ProfileAttributes) that
// says why a snapshot was captured; a snapshot without it is a periodic one,
// TriggerInterval.
const TriggerAttribute = "forge.profile.trigger"

// The triggers a snapshot may carry in TriggerAttribute.
const (
	// TriggerInterval is a periodic capture (the attribute is absent).
	TriggerInterval = "interval"
	// TriggerMemoryPressure is a capture taken because the process neared
	// its memory limit.
	TriggerMemoryPressure = "memory_pressure"
)

// InstanceRangeSQL is RangeSQL for one instance ({pod}), from the raw tier:
// the per-minute aggregate keeps no instance. Output columns: stack (frames
// joined by StackSeparator, root first), unit, value.
const InstanceRangeSQL = `SELECT arrayStringConcat(arrayReverse(FunctionNames), ';') AS stack, any(SampleUnit) AS unit, sum(arraySum(Values)) AS value
FROM default.otel_profiles
WHERE ServiceName = {svc:String}
  AND SampleType = {type:String}
  AND Timestamp >= toDateTime({from:UInt32}) AND Timestamp < toDateTime({to:UInt32})
  AND ({env:String} = '' OR ResourceAttributes['deployment.environment.name'] = {env:String})
  AND ResourceAttributes['service.instance.id'] = {pod:String}
GROUP BY stack
HAVING value > 0
ORDER BY value DESC
FORMAT JSONEachRow`

// InstanceSnapshotSQL is SnapshotSQL for one instance ({pod}): its newest
// snapshot in the range or, when the range holds none, its newest of the last
// SnapshotLookback. Output columns match InstanceRangeSQL.
const InstanceSnapshotSQL = `SELECT arrayStringConcat(arrayReverse(FunctionNames), ';') AS stack, any(SampleUnit) AS unit, sum(arraySum(Values)) AS value
FROM default.otel_profiles
WHERE ServiceName = {svc:String}
  AND SampleType = {type:String}
  AND Timestamp >= toDateTime({since:UInt32}) AND Timestamp < toDateTime({to:UInt32})
  AND ({env:String} = '' OR ResourceAttributes['deployment.environment.name'] = {env:String})
  AND ResourceAttributes['service.instance.id'] = {pod:String}
  AND ProfileId IN (
    SELECT argMax(ProfileId, Timestamp)
    FROM default.otel_profiles
    WHERE ServiceName = {svc:String}
      AND SampleType = {type:String}
      AND Timestamp >= toDateTime({since:UInt32}) AND Timestamp < toDateTime({to:UInt32})
      AND ({env:String} = '' OR ResourceAttributes['deployment.environment.name'] = {env:String})
      AND ResourceAttributes['service.instance.id'] = {pod:String}
  )
GROUP BY stack
HAVING value > 0
ORDER BY value DESC
FORMAT JSONEachRow`

// SnapshotStacksSQL reads the snapshots named ({ids}, ProfileIds) of one
// service and sample type, summed: what NewestSnapshots picked. Output
// columns match InstanceRangeSQL.
const SnapshotStacksSQL = `SELECT arrayStringConcat(arrayReverse(FunctionNames), ';') AS stack, any(SampleUnit) AS unit, sum(arraySum(Values)) AS value
FROM default.otel_profiles
WHERE ServiceName = {svc:String}
  AND SampleType = {type:String}
  AND Timestamp >= toDateTime({from:UInt32}) AND Timestamp < toDateTime({to:UInt32})
  AND has({ids:Array(String)}, ProfileId)
GROUP BY stack
HAVING value > 0
ORDER BY value DESC
FORMAT JSONEachRow`

// SnapshotsSQL lists the snapshots of one service and gauge sample type in a
// range, oldest first, one row per ProfileId, optionally of one environment
// ({env}) and one instance ({pod}). Output columns: profile_id, time_ns (the
// snapshot's time in Unix nanoseconds, a string), pod, env, unit, total,
// stacks, trigger (TriggerAttribute, "" when absent). ParseSnapshots reads it.
const SnapshotsSQL = `SELECT ProfileId AS profile_id,
       toString(toUnixTimestamp64Nano(min(Timestamp))) AS time_ns,
       any(ResourceAttributes['service.instance.id']) AS pod,
       any(ResourceAttributes['deployment.environment.name']) AS env,
       any(SampleUnit) AS unit,
       sum(arraySum(Values)) AS total,
       uniqExact(FunctionNames) AS stacks,
       any(ProfileAttributes['forge.profile.trigger']) AS trigger
FROM default.otel_profiles
WHERE ServiceName = {svc:String}
  AND SampleType = {type:String}
  AND Timestamp >= toDateTime({from:UInt32}) AND Timestamp < toDateTime({to:UInt32})
  AND ({env:String} = '' OR ResourceAttributes['deployment.environment.name'] = {env:String})
  AND ({pod:String} = '' OR ResourceAttributes['service.instance.id'] = {pod:String})
GROUP BY profile_id
ORDER BY time_ns, profile_id
FORMAT JSONEachRow`

// SnapshotsSQL returns SnapshotsSQL for q's service, sample type, range,
// environment and instance, and the parameter values it binds.
func (q Query) SnapshotsSQL() (string, map[string]string) {
	return SnapshotsSQL, map[string]string{
		"svc": q.Service, "type": q.SampleType, "env": q.Env, "pod": q.Instance,
		"from": fmt.Sprint(q.From.Unix()), "to": fmt.Sprint(q.To.Unix()),
	}
}

// Snapshot is one snapshot of a gauge sample type: one ProfileId.
type Snapshot struct {
	Time       time.Time
	Instance   string // service.instance.id: the pod name on Kubernetes
	Env        string // deployment.environment.name
	SampleType string
	Unit       string
	Total      int64 // the sum of every sample's value
	Stacks     int64 // distinct stacks
	ProfileID  string
	// Trigger is why it was captured: TriggerInterval for a periodic
	// snapshot, else TriggerAttribute's value (TriggerMemoryPressure).
	Trigger string
}

// ParseSnapshots reads the JSONEachRow output of SnapshotsSQL, oldest first.
func ParseSnapshots(r io.Reader, sampleType string) ([]Snapshot, error) {
	var out []Snapshot
	dec := json.NewDecoder(r)
	for dec.More() {
		var row struct {
			ProfileID string      `json:"profile_id"`
			TimeNS    json.Number `json:"time_ns"`
			Pod       string      `json:"pod"`
			Env       string      `json:"env"`
			Unit      string      `json:"unit"`
			Total     json.Number `json:"total"`
			Stacks    json.Number `json:"stacks"`
			Trigger   string      `json:"trigger"`
		}
		if err := dec.Decode(&row); err != nil {
			return nil, fmt.Errorf("decode ClickHouse row: %w", err)
		}
		ns, err := strconv.ParseInt(row.TimeNS.String(), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("decode snapshot time %q: %w", row.TimeNS, err)
		}
		s := Snapshot{
			Time: time.Unix(0, ns).UTC(), Instance: row.Pod, Env: row.Env, SampleType: sampleType,
			Unit: row.Unit, ProfileID: row.ProfileID, Trigger: row.Trigger,
		}
		if s.Total, err = number(row.Total); err != nil {
			return nil, fmt.Errorf("decode snapshot total: %w", err)
		}
		if s.Stacks, err = number(row.Stacks); err != nil {
			return nil, fmt.Errorf("decode snapshot stacks: %w", err)
		}
		if s.Unit == "" {
			s.Unit = defaultUnit(sampleType)
		}
		if s.Trigger == "" {
			s.Trigger = TriggerInterval
		}
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Time.Before(out[j].Time) })
	return out, nil
}

// NewestSnapshots picks, from snapshots listed over [to-SnapshotLookback,
// to), the ones a gauge read of [from, to) shows, the way SnapshotSQL picks
// them: each instance's (environment and instance id) newest snapshot in
// [from, to); only when the range holds none, the range is moved back to end
// at the newest snapshot, so the read shows the gauge as last measured. The
// result is oldest first.
func NewestSnapshots(snapshots []Snapshot, from, to time.Time) []Snapshot {
	var newest time.Time
	inRange := false
	for _, s := range snapshots {
		if s.Time.Before(to) && s.Time.After(newest) {
			newest = s.Time
		}
		if !s.Time.Before(from) && s.Time.Before(to) {
			inRange = true
		}
	}
	if newest.IsZero() {
		return nil
	}
	if !inRange {
		from = newest.Truncate(time.Second).Add(-to.Sub(from))
	}
	type key struct{ env, instance string }
	pick := map[key]Snapshot{}
	for _, s := range snapshots {
		if s.Time.Before(from) || !s.Time.Before(to) {
			continue
		}
		k := key{s.Env, s.Instance}
		if cur, ok := pick[k]; !ok || s.Time.After(cur.Time) {
			pick[k] = s
		}
	}
	out := make([]Snapshot, 0, len(pick))
	for _, s := range pick {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.Before(out[j].Time)
		}
		return out[i].ProfileID < out[j].ProfileID
	})
	return out
}

// number reads a JSON number that may be quoted (ClickHouse quotes 64-bit
// integers) or carry a fraction (a client that reads every number as a float).
func number(n json.Number) (int64, error) {
	if n == "" {
		return 0, nil
	}
	if v, err := n.Int64(); err == nil {
		return v, nil
	}
	f, err := n.Float64()
	if err != nil {
		return 0, err
	}
	return int64(f), nil
}
