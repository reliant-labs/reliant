// Package forgepinhook connects pkg/forgepin to the forge CLI that makes its
// decision, without pkg/forgepin importing the CLI.
//
// pkg/forgepin is the leaf a host imports for the forge a project pins. The
// decision behind it (which commands are handed to the pin, how a pin is
// compared with this forge, how the pinned forge is found or built) lives in
// internal/cli, whose import closure is the whole forge CLI: KCL, docker, the
// cloud SDKs, k8s. internal/cli installs its resolver (SetResolve) when it is
// linked, so a host that embeds forge's CLI gets the real answer and a
// package that only names the types links none of that.
//
// This package must import only the standard library: pkg/forgepin's guard
// test walks into it.
package forgepinhook

import (
	"context"
	"io"
)

// Result is the pinned forge internal/cli resolved, every field of it.
// pkg/forgepin.Forge has the same fields in the same order, and each side
// converts the other with a plain conversion (forgepin.Forge(r)), so a field
// added to one and not the other fails to compile rather than being dropped
// on the way through. See forgepin.Forge for what each field means.
type Result struct {
	Path     string
	Key      string
	Want     string
	Source   string
	Args     []string
	Version  string
	Pin      string
	Checkout string
}

// ResolveFunc is internal/cli's ResolvePinnedForge, in the hook's types.
type ResolveFunc func(ctx context.Context, projectRoot, command string, log io.Writer) (Result, bool, error)

// PublishedOnlyEnv is pkg/forgepin.PublishedOnlyEnv, here so internal/cli and
// that package name one variable.
const PublishedOnlyEnv = "FORGE_PINNED_PUBLISHED_ONLY"

// resolvePublished is what SetResolvePublished installed.
var resolvePublished ResolveFunc

// SetResolvePublished is SetResolve for ResolverPublished.
func SetResolvePublished(fn ResolveFunc) { resolvePublished = fn }

// ResolverPublished is Resolver for a caller that takes a published forge
// only (pkg/forgepin.ResolvePublished), nil when the forge CLI is not linked.
func ResolverPublished() ResolveFunc { return resolvePublished }

// resolve is what SetResolve installed: nil when the forge CLI is not linked
// into the binary.
var resolve ResolveFunc

// SetResolve installs fn as the answer Resolver returns. internal/cli's init
// calls it, so it is set before any caller asks; a test that swaps it puts
// the previous one back.
func SetResolve(fn ResolveFunc) { resolve = fn }

// Resolver is the installed ResolvePinnedForge, nil when the forge CLI is not
// linked into the binary.
func Resolver() ResolveFunc { return resolve }
