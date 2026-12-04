package mleval

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// ResultsSchema names the per-item results format a harness writes: JSONL, a
// header line, then one line per item.
const ResultsSchema = "forge.eval-results/v1"

// Markers frame the results in a harness Job's log, so `forge ml eval run`
// can collect them from stdout with no shared volume.
const (
	BeginMarker = "=== FORGE-EVAL-RESULTS BEGIN ==="
	EndMarker   = "=== FORGE-EVAL-RESULTS END ==="
)

// Header is the first line of a results file: what was evaluated, on what.
type Header struct {
	Schema        string `json:"schema"`
	Suite         string `json:"suite,omitempty"`
	EvalSetDigest string `json:"eval_set_digest"`
	ModelDigest   string `json:"model_digest,omitempty"`
	Model         string `json:"model,omitempty"`
	Endpoint      string `json:"endpoint,omitempty"`
}

// Item is one scored eval item. Keys other than these are the harness's own
// (outputs, expected answers) and are ignored.
type Item struct {
	ID       string             `json:"item_id"`
	Segments []string           `json:"segments,omitempty"`
	Metrics  map[string]float64 `json:"metrics"`
}

// Results is one parsed results file.
type Results struct {
	Header Header
	Items  []Item
}

// ParseResults reads a forge.eval-results/v1 JSONL stream. Blank lines are
// skipped; a missing header, a duplicate item id or an item with no id is
// refused, because each would make the pairing silently wrong.
func ParseResults(r io.Reader) (Results, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16<<20)
	var res Results
	seen := map[string]bool{}
	line, haveHeader := 0, false
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		if !haveHeader {
			if err := json.Unmarshal([]byte(text), &res.Header); err != nil {
				return Results{}, fmt.Errorf("line %d: header is not JSON: %v", line, err)
			}
			if res.Header.Schema != ResultsSchema {
				return Results{}, fmt.Errorf("line %d: header schema %q, want %q", line, res.Header.Schema, ResultsSchema)
			}
			if res.Header.EvalSetDigest == "" {
				return Results{}, fmt.Errorf("line %d: header names no eval_set_digest: results cannot be paired without one", line)
			}
			haveHeader = true
			continue
		}
		var raw struct {
			ID       string              `json:"item_id"`
			Segments []string            `json:"segments"`
			Metrics  map[string]*float64 `json:"metrics"`
		}
		if err := json.Unmarshal([]byte(text), &raw); err != nil {
			return Results{}, fmt.Errorf("line %d: item is not JSON: %v", line, err)
		}
		it := Item{ID: raw.ID, Segments: raw.Segments, Metrics: make(map[string]float64, len(raw.Metrics))}
		for name, value := range raw.Metrics {
			if value == nil {
				return Results{}, fmt.Errorf("line %d: metric %q is null: expected a number", line, name)
			}
			it.Metrics[name] = *value
		}
		if it.ID == "" {
			return Results{}, fmt.Errorf("line %d: item has no item_id", line)
		}
		if seen[it.ID] {
			return Results{}, fmt.Errorf("line %d: item_id %q appears twice", line, it.ID)
		}
		seen[it.ID] = true
		res.Items = append(res.Items, it)
	}
	if err := sc.Err(); err != nil {
		return Results{}, err
	}
	if !haveHeader {
		return Results{}, fmt.Errorf("empty results: expected a %s header line", ResultsSchema)
	}
	return res, nil
}

// ExtractResults returns the text between BeginMarker and EndMarker in a log,
// or ok=false when the log has no complete block. The last block wins, so a
// harness that retried inside one pod reports its final run.
func ExtractResults(log string) (string, bool) {
	end := strings.LastIndex(log, EndMarker)
	if end < 0 {
		return "", false
	}
	begin := strings.LastIndex(log[:end], BeginMarker)
	if begin < 0 {
		return "", false
	}
	return strings.TrimSpace(log[begin+len(BeginMarker) : end]), true
}
