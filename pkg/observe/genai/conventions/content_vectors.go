package conventions

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

// ContentVector is one golden case of the content switches: a span's
// attributes as an SDK of one convention sends them, content included, and
// what the span keeps under each combination of the two switches
// (KeepContent). Metadata always stays.
type ContentVector struct {
	// Name says what the case covers.
	Name string `json:"name"`
	// Convention is the convention the span arrives in.
	Convention string `json:"convention"`
	// Input is the span's attributes as sent (after normalisation).
	Input map[string]string `json:"input"`
	// Want is the span's attributes per switch combination.
	Want struct {
		// Off is messages off, tool_io off: the default.
		Off map[string]string `json:"off"`
		// Messages is messages on, tool_io off.
		Messages map[string]string `json:"messages"`
		// ToolIO is messages off, tool_io on.
		ToolIO map[string]string `json:"tool_io"`
		// Both is messages on, tool_io on.
		Both map[string]string `json:"both"`
	} `json:"want"`
}

//go:embed content_vectors.json
var contentVectorsJSON []byte

// ContentVectors returns the golden vectors of the content switches. A
// collector enforcing them proves it agrees by feeding it each Input and
// comparing what remains (before any move to a content store) with Want.
func ContentVectors() []ContentVector {
	var v []ContentVector
	if err := json.Unmarshal(contentVectorsJSON, &v); err != nil {
		panic(fmt.Sprintf("conventions: content_vectors.json: %v", err))
	}
	return v
}
