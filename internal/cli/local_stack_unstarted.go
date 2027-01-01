package cli

import (
	"context"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5/pgconn"
)

// A linked worktree that never ran `forge env up` holds no port block, so a
// read-only render of its env resolves every allocate_port(base, key) to the
// BASE port: a preview, and the very port the PRIMARY checkout's stack serves
// on. Printing that preview is honest (`forge env config` and `env render`
// announce it on stderr). Dialing it is not: `forge db reset dev` would DROP
// the primary checkout's database. The types here carry that fact from the
// render to the command as a value, never as a string to match.

// blockPreview is one allocate_port key a read-only render resolved to its
// base port because this checkout holds no block for it.
type blockPreview struct {
	Key  string `json:"key"`
	Base int    `json:"base"`
}

// blockPreviews collects the previews of one command's renders. The render
// runs in an isolated `forge kcl eval` child, which reports its previews back
// through --render-preview-report (evalKCLCommand); a nil *blockPreviews
// records nothing.
type blockPreviews struct {
	mu   sync.Mutex
	list []blockPreview
}

func (p *blockPreviews) add(key string, base int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, have := range p.list {
		if have.Key == key && have.Base == base {
			return
		}
	}
	p.list = append(p.list, blockPreview{Key: key, Base: base})
}

func (p *blockPreviews) all() []blockPreview {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]blockPreview(nil), p.list...)
}

type blockPreviewsKey struct{}

// withBlockPreviews returns ctx asking every inspect render under it to
// record its previews in rec.
func withBlockPreviews(ctx context.Context, rec *blockPreviews) context.Context {
	return context.WithValue(ctx, blockPreviewsKey{}, rec)
}

func blockPreviewsFrom(ctx context.Context) *blockPreviews {
	rec, _ := ctx.Value(blockPreviewsKey{}).(*blockPreviews)
	return rec
}

// unstartedStack says that this LINKED worktree's stack for Env has not been
// started: the render previewed its active worktree's allocate_port key, so
// the ports that key produced are the primary checkout's. nil means there is nothing
// to refuse: the primary checkout, an env with no allocate_port key, or a
// worktree whose every key holds its block.
type unstartedStack struct {
	Env      string
	Worktree string
	Previews []blockPreview
}

// previewsPort reports whether port is one a preview produced.
func (u *unstartedStack) previewsPort(port int) bool {
	if u == nil {
		return false
	}
	for _, p := range u.Previews {
		if p.Base == port {
			return true
		}
	}
	return false
}

// previewsURL reports whether a URL targets this machine at a previewed port.
func (u *unstartedStack) previewsURL(raw string) bool {
	if u == nil {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	if !isThisMachinePGHost(host) && !strings.HasSuffix(host, ".localhost") {
		return false
	}
	port, err := strconv.Atoi(parsed.Port())
	return err == nil && u.previewsPort(port)
}

// previewsDSN reports whether a postgres DSN dials a previewed port on this
// machine. A remote server is not this machine's stack, whatever its port, so
// it is never refused here; the DSN is read by pgx's own parser, the one
// ConnectDB dials with.
func (u *unstartedStack) previewsDSN(dsn string) bool {
	if u == nil {
		return false
	}
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		return false
	}
	if isThisMachinePGHost(cfg.Host) && u.previewsPort(int(cfg.Port)) {
		return true
	}
	for _, fb := range cfg.Fallbacks {
		if isThisMachinePGHost(fb.Host) && u.previewsPort(int(fb.Port)) {
			return true
		}
	}
	return false
}

// isThisMachinePGHost is isLocalPGHost plus the names a container on this
// machine (k3d, docker) reaches the host by: a cluster workload's
// DATABASE_URL names the host's postgres that way.
func isThisMachinePGHost(host string) bool {
	switch strings.ToLower(host) {
	case "host.k3d.internal", "host.docker.internal":
		return true
	}
	return isLocalPGHost(host)
}

// refusal is the error a command returns instead of dialing what the
// preview named. subject names what it would have dialed ("the database",
// "its ingress URLs"); escape, when set, is the command's explicit way to
// name a target anyway ("pass --dsn to name a database explicitly").
func (u *unstartedStack) refusal(subject, escape string) *stackNotStartedError {
	keys := make([]string, 0, len(u.Previews))
	ports := make([]int, 0, len(u.Previews))
	seen := map[string]bool{}
	for _, p := range u.Previews {
		if !seen[p.Key] {
			seen[p.Key] = true
			keys = append(keys, p.Key)
		}
		ports = append(ports, p.Base)
	}
	sort.Strings(keys)
	sort.Ints(ports)
	return &stackNotStartedError{Env: u.Env, Worktree: u.Worktree, Keys: keys, Ports: ports, Subject: subject, Escape: escape}
}

// stackNotStartedError is the refusal: this linked worktree's stack was never
// started, so the address the command would dial is the primary checkout's.
// Callers test for it with errors.As.
type stackNotStartedError struct {
	Env      string
	Worktree string
	Keys     []string // the port-block keys that hold no block
	Ports    []int    // the base ports they previewed
	Subject  string
	Escape   string
}

func (e *stackNotStartedError) Error() string {
	ports := make([]string, len(e.Ports))
	for i, p := range e.Ports {
		ports[i] = strconv.Itoa(p)
	}
	msg := fmt.Sprintf("this worktree's %s stack has not been started (worktree %q holds no port block for %s), so %s would resolve to the BASE ports %s, which belong to the primary checkout's stack. Run `%s env up %s` in this worktree first",
		e.Env, e.Worktree, quotedBlockKeys(e.Keys), e.Subject, strings.Join(ports, ", "), Name(), e.Env)
	if e.Escape != "" {
		msg += ", or " + e.Escape
	}
	return msg
}

func quotedBlockKeys(items []string) string {
	q := make([]string, len(items))
	for i, s := range items {
		q[i] = strconv.Quote(s)
	}
	return strings.Join(q, ", ")
}

// readEnvStackEntities is readEnvConfigEntities for a command that DIALS the
// stack it reads: the same render (this checkout's worktree facts, every
// allocate_port key resolved to the block it already holds, none claimed),
// plus whether this linked worktree's stack has been started at all.
//
// It never consults the declaration memo: a memoized render would carry no
// record of the previews it made, and the answer is a fact about the block
// registry at the moment this command runs.
func readEnvStackEntities(ctx context.Context, projectDir, env string) (*KCLEntities, *unstartedStack, error) {
	opts, restore := activateDevStack(ctx, projectDir, env, renderToLaunch, inspectBlocks)
	defer restore()
	rec := &blockPreviews{}
	e, err := RenderKCLWith(withBlockPreviews(ctx, rec), projectDir, env, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("read deploy/kcl/%s/: %w", env, err)
	}
	if e == nil {
		return nil, nil, fmt.Errorf("deploy/kcl/%s/ rendered no workloads", env)
	}
	// The primary checkout is the stack a base port belongs to: a preview
	// there resolves to its own ports, exactly as before.
	if opts.Worktree == "" {
		return e, nil, nil
	}
	// A custom allocation key is not evidence about this worktree's stack.
	// Only the active worktree key has the primary-checkout ownership contract.
	var previews []blockPreview
	for _, p := range rec.all() {
		if p.Key == opts.Worktree {
			previews = append(previews, p)
		}
	}
	if len(previews) == 0 {
		return e, nil, nil
	}
	return e, &unstartedStack{Env: env, Worktree: opts.Worktree, Previews: previews}, nil
}
