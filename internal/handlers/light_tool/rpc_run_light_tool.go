package light_tool

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect"
	"github.com/reliant-labs/forge/pkg/svcerr"

	pb "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/auth"
	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/orgpolicy"
)

// runTimeout bounds one tool: the person is waiting on the line. It is under
// the 15 s an HTTP gateway gives a unary request, so the caller gets the
// tool's own words about it and not a gateway error. A var for tests.
var runTimeout = 12 * time.Second

// RunLightTool runs one tool of the allow-list for the caller's own chat.
func (s *Service) RunLightTool(
	ctx context.Context,
	req *connect.Request[pb.RunLightToolRequest],
) (*connect.Response[pb.RunLightToolResponse], error) {
	t := lookup(req.Msg.GetName())
	if t == nil {
		return nil, svcerr.PermissionDenied("that is not a light tool")
	}
	if t.run == nil {
		return nil, svcerr.PermissionDenied(fmt.Sprintf("%s is run by the client, not by RunLightTool", t.name))
	}
	sc, err := s.openScope(ctx, auth.MustGetUserID(ctx), req.Msg.GetChatId())
	if err != nil {
		return nil, err
	}

	started := time.Now()
	res := s.runTool(ctx, sc, t, req.Msg.GetArgumentsJson())
	s.deps.Logger.InfoContext(ctx, "light tool ran",
		"tool", t.name, "chat_id", sc.chatID, "is_error", res.GetIsError(), "truncated", res.GetTruncated(),
		"duration_ms", time.Since(started).Milliseconds())
	return connect.NewResponse(res), nil
}

// call is one run of a tool.
type call struct {
	ctx  context.Context
	s    *Service
	tool *tool
	scope
	args arguments
}

// runTool runs t and renders its answer. What Reliant itself has to say (bad
// arguments, a refusal, a time limit) is a READ; anything a tool answered,
// its errors included, is the tool's class.
func (s *Service) runTool(ctx context.Context, sc scope, t *tool, rawArgs string) *pb.RunLightToolResponse {
	args, err := parseArguments(rawArgs, t.params)
	if err != nil {
		return ownError(err.Error())
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	if t.personal() && sc.shared {
		return ownError(sharedRefusal(t, sc.audienceUnknown))
	}
	if ctx, err = s.admit(ctx, sc, t); err != nil {
		return ownError(err.Error())
	}
	c := &call{ctx: ctx, s: s, tool: t, scope: sc, args: args}
	ans, err := t.run(c)
	if t.personal() {
		// It may have been shared while the tool ran.
		if shared, unknown := s.seenByOthers(context.WithoutCancel(ctx), sc.chatID); shared {
			return ownError(sharedRefusal(t, unknown))
		}
	}
	if err == nil {
		return render(t, ans)
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return ownError(fmt.Sprintf("%s took too long to answer. Try again, or ask for less.", t.source()))
	}
	var said *toolError
	if !errors.As(err, &said) {
		s.deps.Logger.WarnContext(ctx, "light tool could not run", "tool", t.name, "chat_id", sc.chatID, "error", err)
		return ownError(fmt.Sprintf("%s could not be read just now. Try again in a moment.", t.source()))
	}
	if said.own {
		return ownError(said.text)
	}
	switch s.accessTo(ctx, sc, t) {
	case httpaction.AccessNotConnected:
		return ownError(fmt.Sprintf("%s is not connected. The user can connect it in the app, under Settings, Connections.", t.source()))
	case httpaction.AccessNeedsReconnect:
		return ownError(fmt.Sprintf("%s is connected, but its access expired or was revoked. The user can reconnect it in the app, under Settings, Connections.", t.source()))
	}
	return renderError(t, said.text)
}

// sharedRefusal is why a personal tool does not run in a chat other people
// can see, or may (unknown), in words to relay.
func sharedRefusal(t *tool, unknown bool) string {
	if unknown {
		return fmt.Sprintf("Reliant could not check who else can see this chat, so %s was not read. The user can try again in a moment.", t.source())
	}
	return fmt.Sprintf("Other people can see this chat, so %s is not read here. A call in a private chat can do it.", t.source())
}

// admit applies the organization's integrations policy to a use of t's app
// and marks ctx judged, so the runner below counts it once.
func (s *Service) admit(ctx context.Context, sc scope, t *tool) (context.Context, error) {
	integration := t.app
	switch t.app {
	case "":
		return ctx, nil
	case appForge:
		if s.deps.Forge == nil {
			return ctx, errors.New("Reliant Cloud is not available on this deployment.") //nolint:staticcheck // spoken to a person
		}
		integration = integrationReliantCloud
	}
	d, err := orgpolicy.JudgeIntegration(ctx, sc.orgID, integration, false)
	if err != nil {
		return ctx, errors.New("Your organization's policy could not be read. Try again in a moment.") //nolint:staticcheck // spoken to a person
	}
	if d.Refused {
		return ctx, fmt.Errorf("Your organization does not allow Reliant to use %s.", t.source()) //nolint:staticcheck // spoken to a person
	}
	return orgpolicy.WithJudged(ctx, d), nil
}

// accessTo says whether t failed for want of its app's connection. Asked only
// after a failure, so a working call never waits for it.
func (s *Service) accessTo(ctx context.Context, sc scope, t *tool) httpaction.Access {
	if t.app == "" || t.app == appForge {
		return httpaction.AccessUsable
	}
	access, err := s.deps.Connections.IntegrationAccess(ctx, sc.chatID, sc.thread, []string{t.app})
	if err != nil {
		return httpaction.AccessUnknown
	}
	return access[t.app]
}

// toolError is a tool that could not answer. own is Reliant's own wording;
// otherwise text is what the tool or its provider said.
type toolError struct {
	text string
	own  bool
}

func (e *toolError) Error() string { return e.text }

// refuse is a call Reliant itself turns down, in words to relay.
func refuse(format string, a ...any) error {
	return &toolError{text: fmt.Sprintf(format, a...), own: true}
}
