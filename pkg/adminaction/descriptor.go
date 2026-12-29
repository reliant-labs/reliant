package adminaction

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/reliant-labs/forge/pkg/forgepb"
)

// MethodAction returns the admin action md declares with
// `(forge.v1.method).admin`, or nil when it declares none. A streaming rpc
// is never an action (`forge generate` refuses one), so it reads as nil too.
func MethodAction(md protoreflect.MethodDescriptor) *forgepb.AdminAction {
	if md == nil || md.IsStreamingClient() || md.IsStreamingServer() {
		return nil
	}
	opts := md.Options()
	if opts == nil || !proto.HasExtension(opts, forgepb.E_Method) {
		return nil
	}
	mo, ok := proto.GetExtension(opts, forgepb.E_Method).(*forgepb.MethodOptions)
	if !ok {
		return nil
	}
	return mo.GetAdmin()
}

// AdminFieldRedacted reports whether fd declares
// `(forge.v1.admin_field) = {redact: true}`: a response field cleared before
// an operator sees it. It is the [RedactFunc] an admin listener passes to
// [InterceptorConfig.Redact]; fields marked debug_redact are cleared anyway.
func AdminFieldRedacted(fd protoreflect.FieldDescriptor) bool {
	opts := fd.Options()
	if opts == nil || !proto.HasExtension(opts, forgepb.E_AdminField) {
		return false
	}
	af, ok := proto.GetExtension(opts, forgepb.E_AdminField).(*forgepb.AdminFieldOptions)
	return ok && af.GetRedact()
}

// ServiceProcedures reads the admin actions sd declares, as the app enforces
// them: every rpc declaring `(forge.v1.method).admin`, keyed by procedure,
// with the [Policy] its proto states (impersonate, dry_run). Roles are left
// empty on purpose: an env may replace an action's roles
// (forge.AdminActionPolicy.roles), and the control plane checks them.
//
// adminOnly lists, sorted, the procedures not declaring user_callable: the
// ones a public listener answers 404 for, so an end user can never reach an
// operator-only rpc.
func ServiceProcedures(sd protoreflect.ServiceDescriptor) (actions Procedures, adminOnly []string) {
	methods := sd.Methods()
	for i := range methods.Len() {
		md := methods.Get(i)
		a := MethodAction(md)
		if a == nil {
			continue
		}
		proc := "/" + string(sd.FullName()) + "/" + string(md.Name())
		if actions == nil {
			actions = Procedures{}
		}
		actions[proc] = Policy{Impersonate: a.GetImpersonate(), DryRun: a.GetDryRun()}
		if !a.GetUserCallable() {
			adminOnly = append(adminOnly, proc)
		}
	}
	return actions, adminOnly
}

// IsOperatorToken reports whether token is shaped as an operator token: a
// compact JWS whose protected header names typ [TokenType]. It verifies
// nothing; a listener that never serves operators uses it to refuse one
// outright rather than hand it to a user validator.
func IsOperatorToken(token string) bool {
	head, _, ok := strings.Cut(token, ".")
	if !ok {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(head)
	if err != nil {
		return false
	}
	var h struct {
		Typ string `json:"typ"`
	}
	return json.Unmarshal(raw, &h) == nil && strings.EqualFold(h.Typ, TokenType)
}
