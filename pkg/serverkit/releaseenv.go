// File: releaseenv.go — the one place pkg/serverkit reads the process
// environment.
//
// FORGE_RELEASE, FORGE_RELEASE_SEQ, FORGE_MIN_CLIENT_RELEASE and
// FORGE_MIN_CLIENT_RELEASE_SEQ are rendered into every process-running
// workload by forge's own workload render (kcl/render.k _release_env) from
// the release a deploy ships and the workload's declared skew floor: the
// same kind of deploy-time contract as the OTEL_* and FORGE_PROFILES_*
// variables pkg/observe reads (observe/otelenv.go). No typed config object
// can carry them without every project adding four fields to its config
// message for values it never chooses — the deploy does. ReleaseConfig stays
// the library's real input; this only projects the contract onto it.
//
// pkg/.golangci.yml exempts exactly this file from the os.Getenv rule.

package serverkit

import "os"

// ReleaseConfigFromEnv reads ReleaseConfig from the variables the workload
// render injects: FORGE_RELEASE (falling back to the service.version in
// OTEL_RESOURCE_ATTRIBUTES, which earlier renders carried), FORGE_RELEASE_SEQ,
// FORGE_MIN_CLIENT_RELEASE and FORGE_MIN_CLIENT_RELEASE_SEQ. A malformed
// sequence reads as 0. NewChain's default Release slot uses it.
func ReleaseConfigFromEnv() ReleaseConfig {
	return releaseConfigFrom(os.Getenv)
}
