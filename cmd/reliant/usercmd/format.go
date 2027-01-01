// Copyright (c) 2025 Reliant Labs
package usercmd

import (
	"encoding/json"
	"io"
	"os"
	"strings"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// apiJSON renders a message in the API's JSON form, with the proto's field
// names.
var apiJSON = protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// orDash is s, or "-" for a table cell with nothing in it.
func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func inAgentShell() bool {
	return os.Getenv(daemonpolicy.AgentShellEnv) != "" //nolint:forbidigo // the marker the daemon sets on agent shells (daemonpolicy.AgentShellEnv), a process signal, not configuration
}
