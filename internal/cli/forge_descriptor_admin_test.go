package cli

import (
	"reflect"
	"testing"

	"google.golang.org/protobuf/compiler/protogen"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/pluginpb"

	"github.com/reliant-labs/forge/internal/codegen"
	forgev1 "github.com/reliant-labs/forge/pkg/forgepb"
)

// (forge.v1.method).admin reaches codegen.Method.Admin through the real
// protogen round trip, as written: enum values lower-cased without their
// prefix and "" when unspecified, nil when the rpc declares none.
// (forge.v1.admin_field) reaches SchemaFieldDef.Admin with the field's
// protojson name, on request and response fields alike.
func TestExtractService_RecordsAdmin(t *testing.T) {
	methodOpts := func(a *forgev1.AdminAction) *descriptorpb.MethodOptions {
		o := &descriptorpb.MethodOptions{}
		if a != nil {
			proto.SetExtension(o, forgev1.E_Method, &forgev1.MethodOptions{Admin: a})
		}
		return o
	}
	fieldOpts := func(fo *forgev1.AdminFieldOptions) *descriptorpb.FieldOptions {
		o := &descriptorpb.FieldOptions{}
		proto.SetExtension(o, forgev1.E_AdminField, fo)
		return o
	}
	str := descriptorpb.FieldDescriptorProto_TYPE_STRING.Enum()
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()
	method := func(name string, opts *descriptorpb.MethodOptions) *descriptorpb.MethodDescriptorProto {
		return &descriptorpb.MethodDescriptorProto{
			Name: proto.String(name), InputType: proto.String(".shop.v1.RefundOrderRequest"), OutputType: proto.String(".shop.v1.RefundOrderResponse"), Options: opts,
		}
	}
	file := &descriptorpb.FileDescriptorProto{
		Name:    proto.String("shop/v1/shop.proto"),
		Package: proto.String("shop.v1"),
		Syntax:  proto.String("proto3"),
		Options: &descriptorpb.FileOptions{GoPackage: proto.String("example.com/gen/shop/v1;shopv1")},
		MessageType: []*descriptorpb.DescriptorProto{
			{Name: proto.String("RefundOrderRequest"), Field: []*descriptorpb.FieldDescriptorProto{
				{Name: proto.String("order_id"), Number: proto.Int32(1), Type: str, Label: opt, JsonName: proto.String("orderId"),
					Options: fieldOpts(&forgev1.AdminFieldOptions{FromRow: "id", Hidden: true})},
				{Name: proto.String("note"), Number: proto.Int32(2), Type: str, Label: opt, JsonName: proto.String("note"),
					Options: fieldOpts(&forgev1.AdminFieldOptions{Label: "Customer note"})},
				{Name: proto.String("plain"), Number: proto.Int32(3), Type: str, Label: opt, JsonName: proto.String("plain")},
			}},
			{Name: proto.String("RefundOrderResponse"), Field: []*descriptorpb.FieldDescriptorProto{
				{Name: proto.String("card_last4"), Number: proto.Int32(1), Type: str, Label: opt, JsonName: proto.String("cardLast4"),
					Options: fieldOpts(&forgev1.AdminFieldOptions{Redact: true})},
			}},
		},
		Service: []*descriptorpb.ServiceDescriptorProto{{
			Name: proto.String("OrderService"),
			Method: []*descriptorpb.MethodDescriptorProto{
				method("RefundOrder", methodOpts(&forgev1.AdminAction{
					Label: "Refund", Roles: []string{"billing", "support"}, Subject: "orders",
					Confirm: forgev1.AdminConfirm_ADMIN_CONFIRM_TYPED, Reason: forgev1.AdminReason_ADMIN_REASON_OPTIONAL,
					Idempotent: true, Impersonate: true, Dangerous: true, UserCallable: true, DryRun: true, BulkMaxRows: 25,
				})),
				method("PreviewRefund", methodOpts(&forgev1.AdminAction{Roles: []string{"billing"}})),
				method("ListRefunds", methodOpts(nil)),
			},
		}},
	}
	p, err := protogen.Options{}.New(&pluginpb.CodeGeneratorRequest{
		FileToGenerate: []string{file.GetName()},
		ProtoFile:      []*descriptorpb.FileDescriptorProto{file},
	})
	if err != nil {
		t.Fatalf("protogen.New: %v", err)
	}
	f := p.FilesByPath[file.GetName()]
	sd := extractService(f, f.Services[0])

	want := map[string]*codegen.MethodAdmin{
		"RefundOrder": {Label: "Refund", Roles: []string{"billing", "support"}, Subject: "orders", Confirm: "typed", Reason: "optional",
			Idempotent: true, Impersonate: true, Dangerous: true, UserCallable: true, DryRun: true, BulkMaxRows: 25},
		"PreviewRefund": {Roles: []string{"billing"}},
		"ListRefunds":   nil,
	}
	for _, m := range sd.Methods {
		if !reflect.DeepEqual(m.Admin, want[m.Name]) {
			t.Errorf("%s.Admin = %+v, want %+v", m.Name, m.Admin, want[m.Name])
		}
	}

	req := sd.Schemas["shop.v1.RefundOrderRequest"]
	if len(req) != 3 {
		t.Fatalf("request fields = %+v", req)
	}
	if got := req[0].Admin; got == nil || *got != (codegen.AdminFieldDef{JSONName: "orderId", FromRow: "id", Hidden: true}) {
		t.Errorf("order_id.Admin = %+v", got)
	}
	if got := req[1].Admin; got == nil || *got != (codegen.AdminFieldDef{JSONName: "note", Label: "Customer note"}) {
		t.Errorf("note.Admin = %+v", got)
	}
	if req[2].Admin != nil {
		t.Errorf("plain.Admin = %+v, want nil", req[2].Admin)
	}
	if got := sd.Schemas["shop.v1.RefundOrderResponse"][0].Admin; got == nil || !got.Redact || got.JSONName != "cardLast4" {
		t.Errorf("card_last4.Admin = %+v", got)
	}
}
