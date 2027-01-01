package cli

// Version-skew handling — the Go side of kcl/schema.k FrontendSkew and
// kcl/workload.k WorkloadSkew. Both render only when declared, so an env
// that declares neither decodes exactly as it did before they existed.

// Frontend skew reload policies (kcl/schema.k FRONTEND_SKEW_RELOAD).
const (
	// FrontendSkewReloadPrompt offers a reload (the scaffolded "Update
	// available" toast) when the backend reports another release.
	FrontendSkewReloadPrompt = "prompt"
	// FrontendSkewReloadNavigation reloads on the next client-side route
	// change.
	FrontendSkewReloadNavigation = "navigation"
	// FrontendSkewReloadOff only records the mismatch.
	FrontendSkewReloadOff = "off"
)

// FrontendSkewEntity mirrors kcl/schema.k FrontendSkew, with `reload`
// resolved by the render (unset: "prompt" with the handshake on, "off"
// without it).
type FrontendSkewEntity struct {
	// Handshake sends the frontend's build id as x-forge-release on every
	// Connect call and reads the backend's.
	Handshake bool `json:"handshake"`
	// Reload is what a tab does when the backend runs another release:
	// prompt | navigation | off.
	Reload string `json:"reload"`
	// ReloadOnChunkError reloads once per release when a dynamic import or
	// preload fails.
	ReloadOnChunkError bool `json:"reload_on_chunk_error"`
}

// DefaultFrontendSkew is the policy of a frontend that declares no skew:
// the handshake on, a prompt on mismatch, a reload on a chunk error.
var DefaultFrontendSkew = FrontendSkewEntity{Handshake: true, Reload: FrontendSkewReloadPrompt, ReloadOnChunkError: true}

// SkewPolicy is the frontend's effective skew policy: what it declares, else
// DefaultFrontendSkew.
func (f FrontendEntity) SkewPolicy() FrontendSkewEntity {
	if f.Skew == nil {
		return DefaultFrontendSkew
	}
	return *f.Skew
}

// WorkloadSkewEntity mirrors kcl/workload.k WorkloadSkew as rendered: the
// pinning fields are refused by the render, so only the floor reaches Go.
type WorkloadSkewEntity struct {
	// MinClientRelease is the oldest release a browser tab may have loaded
	// and still be answered (a forge release id, the FORGE_RELEASE a tab
	// sends as x-forge-release); "" is no floor.
	MinClientRelease string `json:"min_client_release,omitempty"`
}
