package runstart

import "context"

type (
	catalogPinKey struct{}
	engineAppKey  struct{}
)

// WithCatalogPin returns ctx carrying the published workflow version (a
// db.PublishedCatalogPin) a new chat started under it runs: the in-process
// channel from RunService.Start (Options.CatalogPin) to the chat service's
// StartChat, which launches on it (launch.Spec.CatalogPin). Never a request
// field: StartChatRequest is public, and only a caller that resolved the
// version in its own org (workflowcatalog.Resolver) may pin a run to one. ""
// carries nothing.
func WithCatalogPin(ctx context.Context, pin string) context.Context {
	if pin == "" {
		return ctx
	}
	return context.WithValue(ctx, catalogPinKey{}, pin)
}

// CatalogPinFrom is the pin WithCatalogPin put on ctx, if any.
func CatalogPinFrom(ctx context.Context) (string, bool) {
	pin, _ := ctx.Value(catalogPinKey{}).(string)
	return pin, pin != ""
}

// WithEngineApp returns ctx carrying the Reliant Engine app (the
// service-account user id) a new chat started under it is attributed to
// (chats.engine_app_id): the same in-process channel as WithEndUser, from
// reliant.engine.v1's StartRun only. "" carries nothing.
func WithEngineApp(ctx context.Context, appUserID string) context.Context {
	if appUserID == "" {
		return ctx
	}
	return context.WithValue(ctx, engineAppKey{}, appUserID)
}

// EngineAppFrom is the app WithEngineApp put on ctx, if any.
func EngineAppFrom(ctx context.Context) (string, bool) {
	id, _ := ctx.Value(engineAppKey{}).(string)
	return id, id != ""
}
