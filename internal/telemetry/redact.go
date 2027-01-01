// Copyright (c) 2025 Reliant Labs
package telemetry

import "github.com/reliant-labs/forge/pkg/redact"

// truncatedMarker ends a field that was cut.
const truncatedMarker = redact.TruncatedMarker

// redactSecrets removes credential shapes from text that leaves the process.
// The patterns are forge/pkg/redact's, so the forge CLI, the control plane's
// report ingest and this binary hold one bar.
func redactSecrets(s string) string { return redact.Secrets(s) }
