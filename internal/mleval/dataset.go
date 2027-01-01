package mleval

// Datasets: the eval set of an LLM app's suite, as versioned items
// (docs/proposals/llm-agent-observability.md §6.4, the ML spec's
// DatasetVersion). A dataset is a JSONL file of items, each an input, an
// optional expected output, metadata and segments, under a unique item_id.
// Its version IS its content digest: the sha256 of the file's bytes, the
// same `eval_set_sha256` a path eval set is pinned by, so a suite names
// exactly the items its results were produced on and an edit is a new
// version. Items are appended (from files, the API or, once content capture
// ships, production traces); an item is never rewritten in place.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// DatasetSchema names the dataset format. Its header line is optional: a
// file of items alone is a dataset, so the reference harness's eval set
// and a hand-written JSONL both read.
const DatasetSchema = "forge.eval-dataset/v1"

// DatasetHeader is a dataset's optional first line.
type DatasetHeader struct {
	Schema      string `json:"schema"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// DatasetItem is one item. Input and Expected are any JSON (a string, a
// message list, an object of variables); keys other than these are the
// author's own and are kept.
type DatasetItem struct {
	ID       string          `json:"item_id"`
	Input    json.RawMessage `json:"input,omitempty"`
	Expected json.RawMessage `json:"expected,omitempty"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
	Segments []string        `json:"segments,omitempty"`
	// Source says where the item came from: "file", "api", or
	// "trace:<trace id>" for one taken from production.
	Source string `json:"source,omitempty"`
}

// Dataset is one parsed dataset file.
type Dataset struct {
	Header *DatasetHeader
	Items  []DatasetItem
	// Digest is "sha256:<hex>" of the file's bytes: the dataset's version.
	Digest string
}

// DatasetDigest is the version of a dataset's bytes.
func DatasetDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ParseDataset reads a dataset. A missing or duplicate item_id is refused:
// results are paired by item id, so either would make a comparison silently
// wrong.
func ParseDataset(data []byte) (Dataset, error) {
	ds := Dataset{Digest: DatasetDigest(data)}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64*1024), 16<<20)
	seen := map[string]bool{}
	line, first := 0, true
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		if first {
			first = false
			var probe struct {
				Schema string `json:"schema"`
			}
			if json.Unmarshal([]byte(text), &probe) == nil && probe.Schema != "" {
				if probe.Schema != DatasetSchema {
					return Dataset{}, fmt.Errorf("line %d: header schema %q, want %q", line, probe.Schema, DatasetSchema)
				}
				var h DatasetHeader
				if err := json.Unmarshal([]byte(text), &h); err != nil {
					return Dataset{}, fmt.Errorf("line %d: header: %v", line, err)
				}
				ds.Header = &h
				continue
			}
		}
		var it DatasetItem
		if err := json.Unmarshal([]byte(text), &it); err != nil {
			return Dataset{}, fmt.Errorf("line %d: item is not a JSON object: %v", line, err)
		}
		if it.ID == "" {
			return Dataset{}, fmt.Errorf("line %d: item has no item_id", line)
		}
		if seen[it.ID] {
			return Dataset{}, fmt.Errorf("line %d: item_id %q appears twice", line, it.ID)
		}
		seen[it.ID] = true
		ds.Items = append(ds.Items, it)
	}
	if err := sc.Err(); err != nil {
		return Dataset{}, err
	}
	return ds, nil
}

// ReadDataset reads and parses a dataset from r.
func ReadDataset(r io.Reader) (Dataset, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return Dataset{}, err
	}
	return ParseDataset(data)
}

// AppendItem returns data with it appended as a new last line: the next
// version of the dataset. The existing bytes are kept as they are, so every
// earlier item (and the header) is unchanged. An item whose id the dataset
// already holds is refused.
func AppendItem(data []byte, it DatasetItem) ([]byte, error) {
	ds, err := ParseDataset(data)
	if err != nil {
		return nil, err
	}
	if it.ID == "" {
		return nil, fmt.Errorf("the item has no item_id")
	}
	for _, have := range ds.Items {
		if have.ID == it.ID {
			return nil, fmt.Errorf("item_id %q is already in the dataset: an item is never rewritten, add it under a new id", it.ID)
		}
	}
	line, err := json.Marshal(it)
	if err != nil {
		return nil, err
	}
	out := append([]byte{}, data...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, line...)
	return append(out, '\n'), nil
}

// Segments lists the segment names the dataset's items carry, sorted.
func (ds Dataset) Segments() []string {
	seen := map[string]bool{}
	for _, it := range ds.Items {
		for _, s := range it.Segments {
			seen[s] = true
		}
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
