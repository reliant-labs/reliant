// Package config is reliant's typed configuration: forge generates it from
// proto/reliant/config/v1/config.proto (config_gen.go) and the composition
// graph's roots (roots_gen.go), so a field is a proto edit plus
// `task generate:forge`, never a hand edit here. Each binary's config message
// has its RegisterFlags, Load, Defaults, ModeOf and Validate functions over
// forge's descriptor-driven loader. A direct environment read outside this
// package fails lint.
//
// The configuration a project and its user carry is internal/projectconfig.
// control-plane reads Roots and RootNamed through pkg/config.
package config
