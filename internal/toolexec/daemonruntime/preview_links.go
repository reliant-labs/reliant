// Copyright (c) 2026 Reliant Labs
package daemonruntime

import (
	"sync"

	"github.com/reliant-labs/reliant/internal/daemonpolicy"
)

// previewLinks is what this process knows about its machine's preview links
// when they come through a preview tunnel (a self-hosted machine): whether one
// is open, and the URL the gateway named for it. Process-wide like
// daemonIdentity, because the exec handlers that need it take no client.
//
// Everything that offers a link for this machine asks here first, so a machine
// whose owner turned previews off, whose gateway cannot carry them, or whose
// tunnel is down offers none.
type previewLinks struct {
	mu sync.Mutex
	// tunneled is set on a machine whose previews need a tunnel.
	tunneled bool
	// session is the newest tunnel session, whose template this is: during a
	// gateway drain the older session ends after the newer opened, and its
	// end must not take the newer one's links away.
	session  *tunnelSession
	template string
	changed  chan struct{}
}

var machinePreviews = newPreviewLinks()

func newPreviewLinks() *previewLinks { return &previewLinks{changed: make(chan struct{}, 1)} }

// needTunnel marks this machine as one whose previews need a tunnel.
func (p *previewLinks) needTunnel() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.tunneled = true
}

// opened records s as the newest session, with the gateway's template.
func (p *previewLinks) opened(s *tunnelSession, template string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	was := p.template != ""
	p.session, p.template = s, template
	p.notify(was)
}

// ended forgets s, unless a newer session replaced it.
func (p *previewLinks) ended(s *tunnelSession) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.session != s {
		return
	}
	was := p.template != ""
	p.session, p.template = nil, ""
	p.notify(was)
}

// notify signals Changed when open flipped from was. Called with mu held.
func (p *previewLinks) notify(was bool) {
	if was == (p.template != "") {
		return
	}
	select {
	case p.changed <- struct{}{}:
	default:
	}
}

// Open reports whether preview links reach this machine through its tunnel.
func (p *previewLinks) Open() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.template != ""
}

// Unreachable reports whether this machine needs a tunnel and has none, so a
// preview link to it would lead nowhere. False on a cloud machine.
func (p *previewLinks) Unreachable() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tunneled && p.template == ""
}

// Changed receives a token when Open flips.
func (p *previewLinks) Changed() <-chan struct{} { return p.changed }

// env is extra with this machine's preview URL template, which `reliant
// preview-url` reads in an agent's shell, while its tunnel is open. A cloud
// machine's daemon inherits the variable from its pod instead. A value the
// request carries wins.
func (p *previewLinks) env(extra map[string]string) map[string]string {
	p.mu.Lock()
	template := p.template
	p.mu.Unlock()
	if template == "" {
		return extra
	}
	if _, set := extra[daemonpolicy.PreviewURLTemplateEnv]; set {
		return extra
	}
	out := make(map[string]string, len(extra)+1)
	for k, v := range extra {
		out[k] = v
	}
	out[daemonpolicy.PreviewURLTemplateEnv] = template
	return out
}
