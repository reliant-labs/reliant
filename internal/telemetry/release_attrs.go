// Copyright (c) 2026 Reliant Labs
package telemetry

import (
	"strings"

	"go.opentelemetry.io/otel/attribute"
)

// AttrReleaseVersion is the resource attribute naming the reliant release a
// process's binary was built as: its link-time stamp (internal/version.Version,
// "v1.42.3"). It is on the resource of every span, log record and metric a
// reliant server role exports (observability.Init), and of every span a daemon
// relays (daemonruntime's scrubResource).
//
// It is not service.version. On Reliant Cloud the platform's render sets
// service.version to the control-plane train that deployed the server
// (OTEL_RESOURCE_ATTRIBUTES, which overrides what the code says), so a trace
// names the train, not the reliant release, of each server it crossed. This
// attribute is set by the binary itself and nothing in the environment can
// override it (forge observe.Config.ResourceAttributes is applied after
// OTEL_RESOURCE_ATTRIBUTES). Like every name here it is a public contract once
// released: never rename it in place.
const AttrReleaseVersion = "reliant.release.version"

// ReleaseResourceAttributes is the resource attribute of a process whose binary
// is stamped stamp: AttrReleaseVersion, or none for a binary that carries no
// release stamp ("", "unknown", or the "dev" a server reports then), so an
// unstamped build never claims a release.
func ReleaseResourceAttributes(stamp string) []attribute.KeyValue {
	v := strings.TrimSpace(stamp)
	switch v {
	case "", "unknown", "dev":
		return nil
	}
	return []attribute.KeyValue{attribute.String(AttrReleaseVersion, v)}
}
