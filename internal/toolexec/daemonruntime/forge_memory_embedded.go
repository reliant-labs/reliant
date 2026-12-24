// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"bytes"
	"sync"

	"golang.org/x/sync/singleflight"

	forgecli "github.com/reliant-labs/forge/cli"
)

// renderEmbeddedGuide is the forge compiled into this binary rendering a
// project's framework guide; the tests count its calls.
var renderEmbeddedGuide = forgecli.RenderProjectMemory

// embeddedGuides is the process's cache: every reader of a project's config
// shares it.
var embeddedGuides embeddedGuideCache

// embeddedGuideCache keeps, per project, the guide the embedded forge last
// rendered for it. forgepin keeps a pinned forge's guide; without this one the
// embedded forge's was rendered on every read of a project's config, which is
// every MCP load of every agent turn and every config watch poll. A render
// reads the project's Go and proto sources (about a second for control-plane),
// so whether a project was slow depended on whether it pinned exactly the forge
// this binary carries (prod, 2026-12-23).
//
// A guide stands while memoryFingerprint does: what it is rendered from,
// besides the forge. The forge itself needs no place in the key, because the
// cache lives in memory only and a process has one forge compiled in: an
// updated daemon is a new process, and starts empty.
type embeddedGuideCache struct {
	flights singleflight.Group
	byRoot  sync.Map // project root -> embeddedGuide
}

type embeddedGuide struct {
	fingerprint string
	guide       []byte
}

// guide is the embedded forge's guide for the project at root, the caller's
// own copy. Callers that ask at once share one render. A failure is not kept:
// it is cheap (forge.yaml does not parse), and the next read tries again.
func (c *embeddedGuideCache) guide(root string) ([]byte, error) {
	fingerprint := memoryFingerprint(root)
	if kept, ok := c.kept(root, fingerprint); ok {
		return bytes.Clone(kept), nil
	}
	v, err, _ := c.flights.Do(root+"\x00"+fingerprint, func() (any, error) {
		// Another flight may have ended between the look above and this one.
		if kept, ok := c.kept(root, fingerprint); ok {
			return kept, nil
		}
		guide, err := renderEmbeddedGuide(root)
		if err != nil {
			return nil, err
		}
		// Files that moved during the render may be in the guide or not. Kept
		// under this fingerprint, it would come back once they are put back
		// (a branch switched and switched again).
		if memoryFingerprint(root) == fingerprint {
			c.byRoot.Store(root, embeddedGuide{fingerprint: fingerprint, guide: guide})
		}
		return guide, nil
	})
	if err != nil {
		return nil, err
	}
	return bytes.Clone(v.([]byte)), nil
}

func (c *embeddedGuideCache) kept(root, fingerprint string) ([]byte, bool) {
	v, ok := c.byRoot.Load(root)
	if !ok {
		return nil, false
	}
	g := v.(embeddedGuide)
	return g.guide, g.fingerprint == fingerprint
}
