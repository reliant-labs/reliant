package toolexec

import (
	"context"
	"fmt"

	"github.com/reliant-labs/reliant/internal/db"
)

type daemonSelectorContextKey struct{}

// WithDaemonSelector records the daemon a run's tools must execute on, so
// tool-time code that only receives a context (the MCP runtime) lands on the
// same daemon as built-in tools. A nil selector leaves default resolution.
func WithDaemonSelector(ctx context.Context, selector *DaemonSelector) context.Context {
	if selector == nil {
		return ctx
	}
	return context.WithValue(ctx, daemonSelectorContextKey{}, selector)
}

// DaemonSelectorFromContext returns the selector recorded by WithDaemonSelector.
func DaemonSelectorFromContext(ctx context.Context) *DaemonSelector {
	selector, _ := ctx.Value(daemonSelectorContextKey{}).(*DaemonSelector)
	return selector
}

// selectorCommandSender is implemented by routers that can resolve a selector
// to a daemon for a generic command.
type selectorCommandSender interface {
	SendDaemonCommandWithSelector(ctx context.Context, userID string, selector *DaemonSelector, commandType string, payload []byte, timeoutMs int32) ([]byte, error)
}

// SendDaemonCommandForSelector sends a generic command the way built-in daemon
// tools are routed: nil selector means default resolution, otherwise the
// selected daemon.
func SendDaemonCommandForSelector(ctx context.Context, router DaemonRouter, userID string, selector *DaemonSelector, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	if selector == nil {
		return router.SendDaemonCommand(ctx, userID, commandType, payload, timeoutMs)
	}
	if sender, ok := router.(selectorCommandSender); ok {
		return sender.SendDaemonCommandWithSelector(ctx, userID, selector, commandType, payload, timeoutMs)
	}
	if selector.ID != "" {
		return router.SendDaemonCommandToDaemon(ctx, userID, selector.ID, commandType, payload, timeoutMs)
	}
	return nil, fmt.Errorf("daemon router cannot resolve a daemon selector for %s", commandType)
}

// RecordedDaemonID is the one of a user's machines selector names by their
// records, asleep or not: the default for nil, or the user's only machine. ""
// when none matches or several do. Resolution fails for a sleeping machine;
// this still says which one it is, so that what is remembered of it is not
// taken for another's.
func RecordedDaemonID(daemons []*db.Daemon, selector *DaemonSelector) string {
	if selector == nil {
		selector = userDefaultSelector(daemons)
	}
	id := ""
	for _, d := range daemons {
		if d == nil || !daemonRecordMatches(d, selector) {
			continue
		}
		if id != "" {
			return ""
		}
		id = d.ID
	}
	return id
}

// selectorDaemonResolver is implemented by routers that can resolve a selector
// to a daemon id without sending anything.
type selectorDaemonResolver interface {
	ResolveDaemonIDForSelector(ctx context.Context, userID string, selector *DaemonSelector) (string, error)
}

// ResolveDaemonIDForSelector returns the daemon a command sent with selector
// would reach: default resolution for nil, otherwise the user's own daemon the selector matches
// (an id selector naming a daemon the user does not own is not found).
//
// An operation that sends several commands AND records which daemon ran them
// (creating a worktree: one checkout per repo, then the owner on the row)
// resolves once here and pins every send with SendDaemonCommandToDaemon, so
// the commands and the record cannot name different machines.
func ResolveDaemonIDForSelector(ctx context.Context, router DaemonRouter, userID string, selector *DaemonSelector) (string, error) {
	if selector == nil {
		return router.ResolveDaemonID(ctx, userID)
	}
	// An id selector goes through the same ownership-checked resolution as any
	// other: echoing it back would let a caller name another user's daemon,
	// and a foreign id must read exactly like an absent one.
	if resolver, ok := router.(selectorDaemonResolver); ok {
		return resolver.ResolveDaemonIDForSelector(ctx, userID, selector)
	}
	return "", fmt.Errorf("daemon router cannot resolve a daemon selector")
}

// ResolveDaemonIDForSelector resolves a selector the way
// SendDaemonCommandWithSelector does, without sending.
func (r *NATSDaemonRouter) ResolveDaemonIDForSelector(ctx context.Context, userID string, selector *DaemonSelector) (string, error) {
	return r.resolveDaemonID(ctx, userID, selector)
}

// SendDaemonCommandWithSelector resolves the selector to a daemon id and sends
// the command to it.
func (r *NATSDaemonRouter) SendDaemonCommandWithSelector(ctx context.Context, userID string, selector *DaemonSelector, commandType string, payload []byte, timeoutMs int32) ([]byte, error) {
	data, reqID, err := r.buildDaemonCommand(ctx, commandType, payload, timeoutMs)
	if err != nil {
		return nil, err
	}
	return r.dispatchDaemonCommand(ctx, userID, commandType, payload, timeoutMs, data, reqID,
		r.commandResolver(ctx, userID, selector))
}
