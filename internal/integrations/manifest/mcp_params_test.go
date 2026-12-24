package manifest

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestParseMcpParamPath(t *testing.T) {
	for path, want := range map[string][]McpParamStep{
		"content":                     {{Name: "content"}},
		"attachments[].content":       {{Name: "attachments", Items: true}, {Name: "content"}},
		"message.parts[].body.data":   {{Name: "message"}, {Name: "parts", Items: true}, {Name: "body"}, {Name: "data"}},
		"a[].b[].c":                   {{Name: "a", Items: true}, {Name: "b", Items: true}, {Name: "c"}},
		"mimeType":                    {{Name: "mimeType"}},
		"with_underscore.and-dash.x1": {{Name: "with_underscore"}, {Name: "and-dash"}, {Name: "x1"}},
	} {
		got, err := ParseMcpParamPath(path)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("ParseMcpParamPath(%q) = %v, %v; want %v", path, got, err, want)
		}
	}
	for path, want := range map[string]string{
		"":                  "empty",
		"attachments[]":     "must end at a property",
		"a..b":              "empty property name",
		".a":                "empty property name",
		"a.":                "empty property name",
		"[].a":              "empty property name",
		"a[0].b":            "not a property name",
		"a[]].b":            "not a property name",
		"a[][].b":           "not a property name",
		"attachments[]x.id": "not a property name",
	} {
		if _, err := ParseMcpParamPath(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseMcpParamPath(%q): want an error mentioning %q, got %v", path, want, err)
		}
	}
}

// What an unset field of a from_attachment override means.
func TestMcpAttachmentDefaults(t *testing.T) {
	for _, p := range []*reliantv1.McpAttachmentParam{nil, {}} {
		if McpAttachmentParamName(p) != "attachment_id" || McpAttachmentMaxBytes(p) != 25<<20 || McpAttachmentEncoding(p) != "base64" {
			t.Errorf("defaults of %v: %q %d %q", p, McpAttachmentParamName(p), McpAttachmentMaxBytes(p), McpAttachmentEncoding(p))
		}
	}
	p := &reliantv1.McpAttachmentParam{Param: "file_id", MaxBytes: 1024, Encoding: McpEncodingBase64URL}
	if McpAttachmentParamName(p) != "file_id" || McpAttachmentMaxBytes(p) != 1024 || McpAttachmentEncoding(p) != "base64url" {
		t.Errorf("set values: %q %d %q", McpAttachmentParamName(p), McpAttachmentMaxBytes(p), McpAttachmentEncoding(p))
	}
}

// mcpAttachDraft is a tool shaped like Gmail MCP's create_draft: its
// attachments are a $defs/Attachment whose required content is base64.
const mcpAttachDraft = `    - name: create_draft
      description: Creates a draft.
      input_schema:
        $defs:
          Attachment:
            type: object
            description: An attachment.
            properties:
              content: { type: string, format: byte, description: Required. The base64-encoded content of the attachment. }
              filename: { type: string, description: Optional. The file name. }
              id: { type: string, readOnly: true }
              inline: { type: boolean }
              mimeType: { type: string }
            required: [content]
        type: object
        description: Request message for CreateDraft RPC.
        properties:
          to: { type: array, items: { type: string } }
          attachments:
            type: array
            description: Optional. The attachments.
            items: { $ref: '#/$defs/Attachment' }
          raw: { type: string, description: The base64url MIME message. }
          subject: { type: string }
          meta: { type: object, properties: { name: { type: string } } }
        required: [raw]
`

// mcpAttachDoc is mcpBase with create_draft in its snapshot and the given
// mcp.tools entry for it ("" for none).
func mcpAttachDoc(t *testing.T, override string) string {
	t.Helper()
	const include = `include: ["*"]`
	const snapEnd = "    - name: create-record\n"
	if !strings.Contains(mcpBase, include) || !strings.Contains(mcpBase, snapEnd) {
		t.Fatal("mcpBase changed shape")
	}
	doc := strings.Replace(mcpBase, snapEnd, mcpAttachDraft+snapEnd, 1)
	if override != "" {
		doc = strings.Replace(doc, include, include+"\n  tools:\n    create_draft:\n      params:\n"+override, 1)
	}
	return doc
}

func schemaAt(s *structpb.Struct, keys ...string) *structpb.Struct {
	for _, k := range keys {
		s = s.GetFields()[k].GetStructValue()
	}
	return s
}

func requiredOf(s *structpb.Struct) []string {
	var out []string
	for _, v := range s.GetFields()["required"].GetListValue().GetValues() {
		out = append(out, v.GetStringValue())
	}
	return out
}

// A from_attachment override at attachments[].content (the Gmail case)
// replaces content inside the inlined definition with a required
// attachment_id, keeps the siblings, and leaves the snapshot alone.
func TestMcpParamOverrideNested(t *testing.T) {
	m, err := Parse([]byte(mcpAttachDoc(t, "        attachments[].content:\n          from_attachment: { filename: filename, mime_type: mimeType }\n")), TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	a := actionByID(t, m, "create_draft")
	items := schemaAt(a.GetParams(), "properties", "attachments", "items")
	props := schemaAt(items, "properties")
	if _, ok := props.GetFields()["content"]; ok {
		t.Error("the vendor property content is still offered")
	}
	id := schemaAt(props, "attachment_id")
	if id.GetFields()["type"].GetStringValue() != "string" {
		t.Fatalf("attachment_id = %v, want a string property", id)
	}
	desc := id.GetFields()["description"].GetStringValue()
	for _, want := range []string{"chat attachment", "`content`", "never paste", "`filename`", "`mimeType`"} {
		if !strings.Contains(desc, want) {
			t.Errorf("attachment_id description %q lacks %q", desc, want)
		}
	}
	for _, kept := range []string{"filename", "id", "inline", "mimeType"} {
		if props.GetFields()[kept] == nil {
			t.Errorf("sibling %q was dropped", kept)
		}
	}
	if got := requiredOf(items); !slices.Equal(got, []string{"attachment_id"}) {
		t.Errorf("items.required = %v, want [attachment_id]", got)
	}
	if got := requiredOf(a.GetParams()); !slices.Equal(got, []string{"raw"}) {
		t.Errorf("top-level required = %v, want [raw] untouched", got)
	}
	if b, _ := json.Marshal(a.GetParams()); strings.Contains(string(b), `"$ref"`) || strings.Contains(string(b), `"$defs"`) {
		t.Errorf("params keep a $ref or $defs: %s", b)
	}
	if !slices.Equal(a.GetParamOrder(), []string{"to", "attachments", "raw", "subject", "meta", "connection"}) {
		t.Errorf("param_order = %v: a nested override leaves the top level alone", a.GetParamOrder())
	}

	snap, _ := McpSnapshotTool(m, "create_draft")
	def := schemaAt(snap.GetInputSchema(), "$defs", "Attachment")
	if schemaAt(def, "properties", "content") == nil || schemaAt(def, "properties", "attachment_id") != nil || !slices.Equal(requiredOf(def), []string{"content"}) {
		t.Errorf("the snapshot's definition was modified: %v", def)
	}
	if ref := schemaAt(snap.GetInputSchema(), "properties", "attachments", "items").GetFields()["$ref"].GetStringValue(); ref != "#/$defs/Attachment" {
		t.Errorf("the snapshot's items lost their $ref: %q", ref)
	}

	// Validate holds the loaded manifest to the same rules again.
	if err := Validate(m, TrustCurated); err != nil {
		t.Fatalf("re-validating: %v", err)
	}
}

// A top-level override takes the vendor property's place in param_order
// and in required; an optional vendor property gives an optional param.
func TestMcpParamOverrideTopLevel(t *testing.T) {
	m, err := Parse([]byte(mcpAttachDoc(t, ""+
		"        raw:\n          from_attachment: { param: file_id, encoding: base64url, max_bytes: 1024 }\n"+
		"        subject:\n          from_attachment: {}\n")), TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	a := actionByID(t, m, "create_draft")
	if !slices.Equal(a.GetParamOrder(), []string{"to", "attachments", "file_id", "attachment_id", "meta", "connection"}) {
		t.Errorf("param_order = %v: each param where its vendor property was", a.GetParamOrder())
	}
	props := schemaAt(a.GetParams(), "properties")
	for _, gone := range []string{"raw", "subject"} {
		if props.GetFields()[gone] != nil {
			t.Errorf("%s is still offered", gone)
		}
	}
	if schemaAt(props, "file_id").GetFields()["type"].GetStringValue() != "string" || schemaAt(props, "attachment_id") == nil {
		t.Errorf("file_id and attachment_id must be string properties: %v", props)
	}
	if strings.Contains(schemaAt(props, "file_id").GetFields()["description"].GetStringValue(), "`filename`") {
		t.Error("no filename sibling was named, so the description must not promise one")
	}
	if got := requiredOf(a.GetParams()); !slices.Equal(got, []string{"file_id"}) {
		t.Errorf("required = %v: file_id replaces raw, and subject was optional", got)
	}
	// The nested definition is untouched without an override there.
	if got := requiredOf(schemaAt(props, "attachments", "items")); !slices.Equal(got, []string{"content"}) {
		t.Errorf("items.required = %v", got)
	}
}

// Every rule of a param override, each broken once from a loading fixture.
func TestMcpParamOverrideRules(t *testing.T) {
	const at = "        attachments[].content:\n"
	fa := func(body string) string { return "          from_attachment: { " + body + " }\n" }
	cases := map[string]struct{ override, want string }{
		"path does not parse":        {"        attachments[]:\n" + fa(""), "mcp.tools.create_draft.params.attachments[]: param path"},
		"unknown property":           {"        nope:\n" + fa(""), `mcp.tools.create_draft.params.nope: no property "nope"`},
		"unknown nested property":    {"        attachments[].nope:\n" + fa(""), `no property "nope" in attachments[]`},
		"items of a non-array":       {"        subject[].x:\n" + fa(""), "subject is not an array"},
		"into a non-object":          {"        subject.x:\n" + fa(""), "subject is not an object"},
		"array without [] step":      {"        attachments.content:\n" + fa(""), "attachments is not an object"},
		"empty override":             {at + "          {}\n", "mcp.tools.create_draft.params.attachments[].content: set a source"},
		"vendor property not string": {"        attachments[].inline:\n" + fa(""), "must be type: string"},
		"vendor property an object":  {"        meta:\n" + fa(""), "must be type: string"},
		"param not a name":           {at + fa("param: 1x"), "param \"1x\" must match"},
		"param with a dash":          {at + fa("param: file-id"), "must match"},
		"param collides":             {at + fa("param: filename"), `param "filename" is already a property`},
		"param is connection":        {"        raw:\n" + fa("param: connection"), "reserves"},
		"two params collide":         {"        raw:\n" + fa("") + "        subject:\n" + fa(""), `param "attachment_id" is already a property`},
		"filename missing":           {at + fa("filename: name"), `filename "name" is not a property`},
		"filename not string":        {at + fa("filename: inline"), `filename "inline" must name a string property`},
		"filename is the vendor":     {at + fa("filename: content"), `filename "content"`},
		"mime_type missing":          {at + fa("mime_type: type"), `mime_type "type" is not a property`},
		"mime_type not string":       {at + fa("mime_type: inline"), `mime_type "inline" must name a string property`},
		"encoding":                   {at + fa("encoding: hex"), "mcp.tools.create_draft.params.attachments[].content.from_attachment.encoding"},
		"max_bytes negative":         {at + fa("max_bytes: -1"), "max_bytes must be 0..26214400"},
		"max_bytes over 25 MiB":      {at + fa("max_bytes: 26214401"), "max_bytes must be 0..26214400"},
		"path_param not a name":      {at + fa("path_param: file-path"), `path_param "file-path" must match`},
		"path_param is the param":    {at + fa("path_param: attachment_id"), `path_param "attachment_id" is also the param`},
		"path_param collides":        {at + fa("path_param: filename"), `path_param "filename" is already a property`},
		"path_param is the vendor":   {at + fa("path_param: content"), `path_param "content" is already a property`},
		"path_param is connection":   {"        raw:\n" + fa("path_param: connection"), "reserves"},
	}
	for name, c := range cases {
		_, err := Parse([]byte(mcpAttachDoc(t, c.override)), TrustCurated)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error mentioning %q, got %v", name, c.want, err)
		}
	}

	// The fixture and each boundary value load.
	for name, override := range map[string]string{
		"no override":          "",
		"defaults":             at + fa(""),
		"param is the vendor":  at + fa("param: content"),
		"every field":          at + fa("param: file, filename: filename, mime_type: mimeType, encoding: base64, max_bytes: 26214400"),
		"top level":            "        raw:\n" + fa("param: raw_attachment, encoding: base64url, max_bytes: 1"),
		"connection nested ok": at + fa("param: connection"),
		"path_param":           at + fa("path_param: path"),
	} {
		if _, err := Parse([]byte(mcpAttachDoc(t, override)), TrustCurated); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A path_param adds a second string property beside the attachment param;
// the agent passes one of the two, so neither is required, and at the top
// level it follows the param in param_order.
func TestMcpParamOverrideWithPathParam(t *testing.T) {
	m, err := Parse([]byte(mcpAttachDoc(t, ""+
		"        attachments[].content:\n          from_attachment: { path_param: path, filename: filename, mime_type: mimeType }\n"+
		"        raw:\n          from_attachment: { param: raw_id, path_param: raw_path }\n")), TrustCurated)
	if err != nil {
		t.Fatal(err)
	}
	a := actionByID(t, m, "create_draft")
	items := schemaAt(a.GetParams(), "properties", "attachments", "items")
	props := schemaAt(items, "properties")
	path := schemaAt(props, "path")
	if path.GetFields()["type"].GetStringValue() != "string" {
		t.Fatalf("path = %v, want a string property", path)
	}
	pathDesc := path.GetFields()["description"].GetStringValue()
	for _, want := range []string{"file on this chat's machine", "relative to the chat's workspace", "`content`", "never paste", "`attachment_id`, not both", "`filename`"} {
		if !strings.Contains(pathDesc, want) {
			t.Errorf("path description %q lacks %q", pathDesc, want)
		}
	}
	if idDesc := schemaAt(props, "attachment_id").GetFields()["description"].GetStringValue(); !strings.Contains(idDesc, "`path`, not both") {
		t.Errorf("attachment_id description %q does not name path", idDesc)
	}
	if _, ok := items.GetFields()["required"]; ok {
		t.Errorf("items.required = %v: content was its only entry, and neither replacement is required alone", requiredOf(items))
	}
	if got := requiredOf(a.GetParams()); len(got) != 0 {
		t.Errorf("top-level required = %v: raw leaves it", got)
	}
	if !slices.Equal(a.GetParamOrder(), []string{"to", "attachments", "raw_id", "raw_path", "subject", "meta", "connection"}) {
		t.Errorf("param_order = %v: the path param follows its attachment param", a.GetParamOrder())
	}
	if err := Validate(m, TrustCurated); err != nil {
		t.Fatalf("re-validating: %v", err)
	}
}
