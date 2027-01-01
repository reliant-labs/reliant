package serverkit

// admin_public.go — what a public listener does about admin actions.
//
// An admin action is an rpc declaring `(forge.v1.method).admin`. Operators
// run it through the app's internal admin listener (admin_listener.go), with
// a single-use operator token the control plane mints. Unless the rpc also
// declares `user_callable`, it is for operators ONLY, so every listener
// NewListener builds:
//
//   - answers 404 for those procedures, before anything is decoded, however
//     the request arrives: Connect, gRPC, a REST URL transcoded onto it, or
//     an MCP tool call relayed in process;
//   - lists none of them as an MCP tool;
//   - refuses any request carrying an operator token, whatever the chain's
//     authenticator would make of it (a dev validator that accepts any
//     bearer, say).
//
// The set is read from the mounted services' descriptors, as the audience
// check reads `(forge.v1.service).audience`, so a hand-written route set or
// listener cannot forget it. A project that declares no admin action serves
// exactly what it served before.

import (
	"net/http"
	"sort"
	"strings"

	connectv2 "connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/reliant-labs/forge/pkg/adminaction"
	"github.com/reliant-labs/forge/pkg/mcpkit"
	"github.com/reliant-labs/forge/pkg/svcerr"
)

// RefusalOperatorOnPublic is the x-forge-error-reason of an operator token
// presented to a listener that does not serve operators.
const RefusalOperatorOnPublic = "operator_token_on_public_listener"

// adminOnlyProcedures is the set of operator-only admin actions the named
// services declare. A service missing from the proto registry contributes
// nothing here (checkAudience reports it on a listener with a chain).
func adminOnlyProcedures(services []string) map[string]bool {
	var out map[string]bool
	for _, name := range services {
		sd, ok := registeredService(name)
		if !ok {
			continue
		}
		_, adminOnly := adminaction.ServiceProcedures(sd)
		for _, p := range adminOnly {
			if out == nil {
				out = map[string]bool{}
			}
			out[p] = true
		}
	}
	return out
}

// registeredService resolves a mounted service name ("pkg.v1.Svc", or the
// path form "/pkg.v1.Svc/") in the global proto registry.
func registeredService(name string) (protoreflect.ServiceDescriptor, bool) {
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(strings.Trim(name, "/")))
	if err != nil {
		return nil, false
	}
	sd, ok := desc.(protoreflect.ServiceDescriptor)
	return sd, ok
}

// withholdAdminOnly answers 404 for every procedure in adminOnly, and hands
// everything else to next. It is next itself when there is none.
func withholdAdminOnly(next http.Handler, adminOnly map[string]bool) http.Handler {
	if len(adminOnly) == 0 {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if adminOnly[r.URL.Path] {
			http.NotFound(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// withoutProcedures drops the tools of the procedures in drop.
func withoutProcedures(tools []mcpkit.Tool, drop map[string]bool) []mcpkit.Tool {
	if len(drop) == 0 {
		return tools
	}
	out := tools[:0:0]
	for _, t := range tools {
		if !drop[t.Procedure] {
			out = append(out, t)
		}
	}
	return out
}

// refuseOperatorTokens answers Unauthenticated, with reason
// RefusalOperatorOnPublic, to a request whose bearer credential is an
// operator token; next never sees it.
func refuseOperatorTokens(next http.Handler) http.Handler {
	errs := connecthttp.NewErrorWriter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, v := range r.Header.Values("Authorization") {
			scheme, token, ok := strings.Cut(v, " ")
			if ok && strings.EqualFold(scheme, "Bearer") && adminaction.IsOperatorToken(strings.TrimSpace(token)) {
				w.Header().Set(svcerr.ReasonHeader, RefusalOperatorOnPublic)
				_ = errs.Write(w, r, connectv2.NewError(connectv2.CodeUnauthenticated,
					"operator tokens are accepted only on the app's internal admin listener"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// sortedProcedures is the keys of set, sorted.
func sortedProcedures(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
