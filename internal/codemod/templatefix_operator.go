package codemod

import (
	"go/parser"
	"go/token"
	"strconv"

	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_operator.go — middleware.GetOperator in a project's owned
// middleware.go.

func init() {
	registerTemplateFix(templateFix{
		name:    "middleware-get-operator",
		version: "v1.39.0",
		short:   "Add middleware.GetOperator to the owned middleware.go, so an admin action's handler can name the operator running it",
		long: `Add GetOperator beside GetUser in the middleware package's owned middleware.go.

An admin action is an rpc declaring (forge.v1.method).admin, which the app's
internal admin listener serves to the control plane's operators. Its handler
reads the operator with

	op, err := middleware.GetOperator(ctx)

and middleware.GetUser answers "no user" on such a call unless the action
impersonates one. middleware.go is yours from birth, so a project scaffolded
before GetOperator existed has none. This adds it right after GetUser,
forwarding to forge/pkg/authn as GetUser does. A middleware.go with no GetUser
forwarding to authn (one rewritten past the template's shape) is listed, not
rewritten; authn.GetOperator is the same call.`,
		candidates: globCandidates("internal/middleware/middleware.go", "pkg/middleware/middleware.go"),
		ready:      templateContains(templates.ProjectTemplates(), "middleware.go.tmpl", middlewareGetOperatorFunc),
		rewrite:    rewriteMiddlewareGetOperator,
	})
}

// middlewareGetOperatorFunc is the declaration middleware.go.tmpl writes.
const middlewareGetOperatorFunc = "func GetOperator(ctx context.Context) (*authn.Operator, error) { return authn.GetOperator(ctx) }"

// middlewareGetOperatorBlock is GetOperator as middleware.go.tmpl writes it,
// preceded by the blank line that separates it from GetUser.
const middlewareGetOperatorBlock = `

// GetOperator returns the operator running an admin action (an rpc declaring
// (forge.v1.method).admin, called by the control plane with a single-use
// operator token: forge/pkg/adminaction), or a connect CodeUnauthenticated
// error on any other call. An operator is not a user: on an admin action
// GetUser returns no user unless the action impersonates one.
` + middlewareGetOperatorFunc

func rewriteMiddlewareGetOperator(rel string, src []byte) (out []byte, note, next string) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, rel, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil || findFunc(file, "GetOperator") != nil {
		return nil, "", ""
	}
	getUser := findFunc(file, "GetUser")
	authnImported := false
	for _, imp := range file.Imports {
		if p, err := strconv.Unquote(imp.Path.Value); err == nil && p == "github.com/reliant-labs/forge/pkg/authn" && (imp.Name == nil || imp.Name.Name == "authn") {
			authnImported = true
		}
	}
	if getUser == nil || !authnImported {
		return nil, "", "no GetUser forwarding to forge/pkg/authn to place it beside; add " +
			"`func GetOperator(ctx context.Context) (*authn.Operator, error) { return authn.GetOperator(ctx) }` " +
			"(import github.com/reliant-labs/forge/pkg/authn), or call authn.GetOperator directly"
	}
	off := fset.Position(getUser.End()).Offset
	out = append(append(append([]byte{}, src[:off]...), middlewareGetOperatorBlock...), src[off:]...)
	return out, "added func GetOperator (the operator running an admin action) after GetUser", ""
}
