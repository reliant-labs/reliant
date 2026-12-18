// Package config is reliant's typed configuration: forge generates it from
// proto/reliant/config/v1/config.proto (config_gen.go) and the composition
// graph's roots (roots_gen.go), so a field is a proto edit plus
// `task generate:forge`, never a hand edit here. Each binary's config message
// has its RegisterFlags, Load, Defaults, ModeOf and Validate functions over
// forge's descriptor-driven loader. A direct environment read outside this
// package fails lint.
//
// It stays under pkg/ because control-plane imports it. Its Go API is not a
// v1 compatibility surface (reliant.md): it may change in a minor, and the
// control-plane pin bump that takes the change fixes the importers.
package config
