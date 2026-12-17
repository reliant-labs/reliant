// Copyright (c) 2025 Reliant Labs
package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"

	"github.com/reliant-labs/reliant/internal/integrations/manifest"
	"github.com/reliant-labs/reliant/internal/integrations/reliantcloud"
)

// The reliant_cloud integration's platform-event triggers, generated from the
// control plane's own declaration of them: the vendored
// controlplane.v1.PlatformEvent (proto-vendor/controlplane/services/
// platform_events/v1/platform_events.proto). Every arm of its `payload` oneof
// names its event type in the (controlplane.v1.platform_event_type) field
// option, so the proto is the catalog of event types, and each arm becomes one
// trigger:
//
//	internal/integrations/catalog/reliant_cloud/events/<type>.yaml
//	the generated block of the `triggers:` list in .../reliant_cloud/manifest.yaml
//
// THE DATA CONTRACT. trigger.payload.data is the event flattened: the
// envelope's fields (every PlatformEvent field outside the oneof) and the
// payload message's fields side by side, under their proto names. The
// delivery that fills it (the platform-event poller) renders the proto the
// way the schema says:
//
//   - string, bool: as is; an enum: its value name; bytes: base64.
//   - every integer kind: a JSON number (int64 too, never protojson's string);
//     float and double: a JSON number.
//   - google.protobuf.Timestamp: RFC 3339 text.
//   - a message: an object of its fields; a repeated field: a list; a map: an
//     object of its values.
//   - a field with implicit presence (a proto3 scalar, a list, a map) is
//     always present, its zero value included (EmitUnpopulated), so it is
//     `required`; a message or an `optional` field may be absent.
//
// Every object is closed (additionalProperties: false, a map aside), so a
// filter that reads a field the event does not carry is a type error. A field
// whose proto comment says UNTRUSTED is marked `x-untrusted: true`.
//
// ATTRIBUTES, the string keys `match` compares by equality, are the
// envelope's routing facts every type carries (commonPlatformAttributes) and
// a few payload fields per message (platformRoutingAttributes): a short,
// reviewed list, because each one is a promise every event of the type sets
// it. A name the proto no longer has fails the run.

const (
	platformProvider   = "reliant_cloud"
	platformProtoRoot  = "proto-vendor/controlplane"
	platformProtoFile  = "services/platform_events/v1/platform_events.proto"
	platformCatalogDir = "internal/integrations/catalog/reliant_cloud"
	platformEvent      = "controlplane.v1.PlatformEvent"
	platformPayload    = "payload"
	platformTypeOption = "controlplane.v1.platform_event_type"
	// platformTypeOptionNumber is the option's extension number; the run
	// fails if the vendored proto numbers it differently.
	platformTypeOptionNumber = 51801

	platformBlockBegin = "  # BEGIN " + generatedMarker + " from " + platformProtoRoot + "/" + platformProtoFile + ". DO NOT EDIT this block."
	platformBlockEnd   = "  # END " + generatedMarker + "."
)

// platformTypePattern is the control plane's grammar for an event type
// (ListPlatformEventsRequest.types without the wildcard).
var platformTypePattern = regexp.MustCompile(`^[a-z][a-z_]*\.[a-z][a-z_]*$`)

// platformAttr is one attribute every event of a trigger carries.
type platformAttr struct {
	name, description, example, typ string
}

// commonPlatformAttributes are the envelope's routing facts. The delivery
// sets each one on every event, "" when the event has none (an org-wide event
// has no project, an environment-wide one no workload).
var commonPlatformAttributes = []platformAttr{
	{name: "project", typ: "project", description: "The forge project (its forge.yaml name); empty for an org-wide event.", example: "shop"},
	{name: "environment", description: "The environment's name when the event was recorded; empty for an event of no environment.", example: "prod"},
	{name: "environment_id", description: "The environment's id on Reliant Cloud; empty for an event of no environment.", example: "env-3f2a"},
	{name: "environment_kind", description: "persistent, preview or self_managed; empty for an event of no environment.", example: "persistent"},
	{name: "workload", description: "The service, worker, frontend or database the event is about; empty when it is about the whole environment.", example: "api"},
	{name: "release_version", description: "The version of the release the event is about, or the one the environment ran; empty when there is none.", example: "v1.7.44"},
}

// platformRoutingAttributes are the payload fields, per payload message, that
// are attributes too: low-cardinality strings a trigger routes on. Each must
// be a singular string field of the message.
var platformRoutingAttributes = map[string][]string{
	"ReleaseHealthVerdictEvent": {"verdict"},
	"GateRecordedEvent":         {"gate", "result"},
	"PromotionRefusedEvent":     {"reason_code"},
	"DeployFailedEvent":         {"phase"},
	"AlertTransitionEvent":      {"rule", "severity"},
	"IssueTransitionEvent":      {"platform", "service"},
	"TestRunRecordedEvent":      {"lane", "branch"},
}

// generatePlatform generates reliant_cloud's platform-event triggers.
func generatePlatform(root string) (*output, error) {
	return generatePlatformWith(root, platformRoutingAttributes)
}

// generatePlatformWith is generatePlatform with routing in place of
// platformRoutingAttributes (a test's miniature proto has fewer payloads).
func generatePlatformWith(root string, routing map[string][]string) (*output, error) {
	file, err := compilePlatformProto(root)
	if err != nil {
		return nil, err
	}
	g := &platformEmitter{root: root, file: file, routing: routing, out: &output{files: map[string][]byte{}}}
	if err := g.run(); err != nil {
		return nil, err
	}
	return g.out, nil
}

func compilePlatformProto(root string) (protoreflect.FileDescriptor, error) {
	c := protocompile.Compiler{
		Resolver:       protocompile.WithStandardImports(&protocompile.SourceResolver{ImportPaths: []string{filepath.Join(root, platformProtoRoot)}}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	files, err := c.Compile(context.Background(), platformProtoFile)
	if err != nil {
		return nil, fmt.Errorf("compiling %s/%s: %w", platformProtoRoot, platformProtoFile, err)
	}
	return files[0], nil
}

type platformEmitter struct {
	root string
	file protoreflect.FileDescriptor
	out  *output
	// routing is the payload fields that are attributes, per message
	// (platformRoutingAttributes).
	routing map[string][]string

	// typeOf reads an arm's platform_event_type option.
	typeOf protoreflect.ExtensionType
}

// platformArm is one payload arm: one event type.
type platformArm struct {
	typ   string
	field protoreflect.FieldDescriptor
}

func (g *platformEmitter) run() error {
	ev, ok := g.file.Messages().ByName(protoreflect.FullName(platformEvent).Name()).(protoreflect.MessageDescriptor)
	if !ok || ev == nil || ev.FullName() != platformEvent {
		return fmt.Errorf("%s: no message %s", platformProtoFile, platformEvent)
	}
	oneof := ev.Oneofs().ByName(platformPayload)
	if oneof == nil {
		return fmt.Errorf("%s has no oneof %q", platformEvent, platformPayload)
	}
	xd := g.file.Extensions().ByName(protoreflect.FullName(platformTypeOption).Name())
	if xd == nil || xd.FullName() != platformTypeOption {
		return fmt.Errorf("%s: no extension %s", platformProtoFile, platformTypeOption)
	}
	if xd.Number() != platformTypeOptionNumber || xd.Kind() != protoreflect.StringKind {
		return fmt.Errorf("%s is field %d of kind %s; this generator reads a string at %d", platformTypeOption, xd.Number(), xd.Kind(), platformTypeOptionNumber)
	}
	g.typeOf = dynamicpb.NewExtensionType(xd)

	var envelope []protoreflect.FieldDescriptor
	for i := 0; i < ev.Fields().Len(); i++ {
		if f := ev.Fields().Get(i); f.ContainingOneof() == nil {
			envelope = append(envelope, f)
		}
	}
	envNames := map[string]bool{}
	for _, f := range envelope {
		envNames[string(f.Name())] = true
	}

	var arms []platformArm
	seen := map[string]string{}
	for i := 0; i < oneof.Fields().Len(); i++ {
		f := oneof.Fields().Get(i)
		typ, err := g.eventType(f)
		if err != nil {
			return err
		}
		if prev, dup := seen[typ]; dup {
			return fmt.Errorf("%s.%s: event type %q is also arm %s's; each type has exactly one arm", platformEvent, f.Name(), typ, prev)
		}
		seen[typ] = string(f.Name())
		if f.Kind() != protoreflect.MessageKind {
			return fmt.Errorf("%s.%s (%s): a payload arm is a message", platformEvent, f.Name(), typ)
		}
		for j := 0; j < f.Message().Fields().Len(); j++ {
			if name := string(f.Message().Fields().Get(j).Name()); envNames[name] {
				return fmt.Errorf("%s (%s): payload field %q is also an envelope field; data flattens both, so one would hide the other", f.Message().FullName(), typ, name)
			}
		}
		arms = append(arms, platformArm{typ: typ, field: f})
	}
	if len(arms) == 0 {
		return fmt.Errorf("%s.%s declares no arms", platformEvent, platformPayload)
	}
	if err := g.checkRoutingTable(arms); err != nil {
		return err
	}

	catalog := platformCatalogDir
	g.out.owned = []string{filepath.Join(catalog, eventsDirName)}
	for _, arm := range arms {
		b, err := g.fragment(arm, envelope)
		if err != nil {
			return err
		}
		g.out.files[filepath.ToSlash(filepath.Join(catalog, eventsDirName, arm.typ+".yaml"))] = b
	}
	m, err := g.syncManifest(arms)
	if err != nil {
		return err
	}
	g.out.files[filepath.ToSlash(filepath.Join(catalog, "manifest.yaml"))] = m
	return nil
}

const eventsDirName = "events"

// eventType reads f's platform_event_type option.
func (g *platformEmitter) eventType(f protoreflect.FieldDescriptor) (string, error) {
	opts, _ := f.Options().(*descriptorpb.FieldOptions)
	if opts == nil {
		return "", fmt.Errorf("%s.%s declares no %s", platformEvent, f.Name(), platformTypeOption)
	}
	// The compiler keeps a custom option it has no Go type for as unknown
	// bytes; re-reading them with the extension's dynamic type makes it a
	// field.
	raw, err := proto.Marshal(opts)
	if err != nil {
		return "", err
	}
	types := new(protoregistry.Types)
	if err := types.RegisterExtension(g.typeOf); err != nil {
		return "", err
	}
	read := &descriptorpb.FieldOptions{}
	if err := (proto.UnmarshalOptions{Resolver: types}).Unmarshal(raw, read); err != nil {
		return "", err
	}
	if !proto.HasExtension(read, g.typeOf) {
		return "", fmt.Errorf("%s.%s declares no %s: every payload arm names its event type", platformEvent, f.Name(), platformTypeOption)
	}
	typ := proto.GetExtension(read, g.typeOf).(string)
	if !platformTypePattern.MatchString(typ) || !manifest.EventTypePattern.MatchString(typ) || !manifest.ActionIDPattern.MatchString(typ) {
		return "", fmt.Errorf("%s.%s: event type %q must match %s", platformEvent, f.Name(), typ, platformTypePattern)
	}
	return typ, nil
}

// checkRoutingTable holds platformRoutingAttributes to the proto: every
// message it names is a payload, and every field a singular string.
func (g *platformEmitter) checkRoutingTable(arms []platformArm) error {
	payloads := map[string]protoreflect.MessageDescriptor{}
	for _, a := range arms {
		payloads[string(a.field.Message().Name())] = a.field.Message()
	}
	common := map[string]bool{}
	for _, a := range commonPlatformAttributes {
		common[a.name] = true
	}
	for msg, names := range g.routing {
		md, ok := payloads[msg]
		if !ok {
			return fmt.Errorf("platformRoutingAttributes names %s, which is no payload of %s any more", msg, platformEvent)
		}
		for _, n := range names {
			f := md.Fields().ByName(protoreflect.Name(n))
			if f == nil || f.Kind() != protoreflect.StringKind || f.IsList() || f.IsMap() {
				return fmt.Errorf("platformRoutingAttributes: %s.%s is not a singular string field", msg, n)
			}
			if common[n] {
				return fmt.Errorf("platformRoutingAttributes: %s.%s is also an envelope attribute", msg, n)
			}
		}
	}
	return nil
}

func (g *platformEmitter) fragment(arm platformArm, envelope []protoreflect.FieldDescriptor) ([]byte, error) {
	msg := arm.field.Message()
	family, event, _ := strings.Cut(arm.typ, ".")

	root := ymap{}
	root.set("id", arm.typ)
	name, armSummary := g.armProse(arm)
	root.set("display_name", name)
	summary, rest := messageProse(g.comment(msg))
	if summary == "" {
		return nil, fmt.Errorf("%s (%s): the payload message has no comment to summarise the event with", msg.FullName(), arm.typ)
	}
	desc := strings.TrimSpace(summary + " " + rest)
	if armSummary != "" {
		// The arm's own words are about this type; its message's may be
		// about every type that shares it.
		summary, desc = armSummary, armSummary+" "+desc
	}
	root.set("summary", summary)
	desc += fmt.Sprintf(" trigger.payload.data is the event: its envelope (project, environment, release, actor, subject) and the %s fields beside it.", msg.Name())
	if !reliantcloud.DeliversEvent(arm.typ) {
		desc += " Not delivered yet: Reliant Cloud records this event, but Reliant does not follow the platform event log yet, so activating a trigger on it is refused until it does."
	}
	root.set("description", desc)
	keywords := []any{"reliant cloud", "platform event", strings.ReplaceAll(family, "_", " ")}
	if w := strings.ReplaceAll(event, "_", " "); w != keywords[2] {
		keywords = append(keywords, w)
	}
	root.set("keywords", keywords)
	root.set("events", []any{arm.typ})

	var attrs []any
	for _, a := range commonPlatformAttributes {
		attrs = append(attrs, attrYAML(a))
	}
	for _, n := range g.routing[string(msg.Name())] {
		f := msg.Fields().ByName(protoreflect.Name(n))
		c := g.comment(f)
		if c == "" {
			c = fmt.Sprintf("The %s (%s.%s).", strings.ReplaceAll(n, "_", " "), msg.Name(), n)
		}
		attrs = append(attrs, attrYAML(platformAttr{name: n, description: c, example: firstQuoted(c)}))
	}
	root.set("attributes", attrs)

	props := ymap{}
	var required []any
	for _, f := range envelope {
		props.set(string(f.Name()), g.fieldSchema(f, 0))
		if alwaysPresent(f) {
			required = append(required, string(f.Name()))
		}
	}
	for i := 0; i < msg.Fields().Len(); i++ {
		f := msg.Fields().Get(i)
		props.set(string(f.Name()), g.fieldSchema(f, 0))
		if alwaysPresent(f) {
			required = append(required, string(f.Name()))
		}
	}
	data := ymap{}
	data.set("type", "object")
	data.set("description", fmt.Sprintf("The %s event: the PlatformEvent envelope and its %s payload, flattened.", arm.typ, msg.Name()))
	data.set("additionalProperties", false)
	data.set("properties", props)
	if len(required) > 0 {
		data.set("required", required)
	}
	root.set("data", data)

	if err := roundTrips(body(root), root); err != nil {
		return nil, fmt.Errorf("%s: %w", arm.typ, err)
	}
	header := "# yaml-language-server: $schema=../../../manifest/schema/event.schema.json\n" +
		fmt.Sprintf("# %s from %s/%s\n# (%s.%s, payload %s). DO NOT EDIT: change the proto in control-plane, re-vendor it, and run `task generate:forge`.\n",
			generatedMarker, platformProtoRoot, platformProtoFile, platformEvent, arm.field.Name(), msg.Name())
	return []byte(header + body(root)), nil
}

// armProse is the arm's display name and summary. An arm comment written
// "<Name>: <summary>" gives both; without one the name is the type as words
// ("release.health_verdict" is "Release: health verdict") and the summary is
// left to the payload message.
func (g *platformEmitter) armProse(arm platformArm) (name, summary string) {
	if c := g.comment(arm.field); c != "" {
		if n, rest, ok := strings.Cut(c, ": "); ok && n != "" && len(n) <= 80 {
			s, _ := messageProse(rest)
			return n, s
		}
	}
	family, event, _ := strings.Cut(arm.typ, ".")
	family = strings.ReplaceAll(family, "_", " ")
	return strings.ToUpper(family[:1]) + family[1:] + ": " + strings.ReplaceAll(event, "_", " "), ""
}

func attrYAML(a platformAttr) ymap {
	m := ymap{}
	m.set("name", a.name)
	m.set("description", a.description)
	if a.example != "" {
		m.set("example", a.example)
	}
	if a.typ != "" {
		m.set("type", a.typ)
	}
	return m
}

// maxSchemaDepth bounds nested messages; the platform protos are shallow, and
// a recursive message has no finite closed schema.
const maxSchemaDepth = 6

// fieldSchema is the JSON Schema of one field, as the delivery renders it.
func (g *platformEmitter) fieldSchema(f protoreflect.FieldDescriptor, depth int) ymap {
	desc := g.comment(f)
	var s ymap
	switch {
	case f.IsMap():
		s = ymap{{"type", "object"}}
		if desc != "" {
			s.set("description", desc)
		}
		s.set("additionalProperties", g.valueSchema(f.MapValue(), depth+1))
	case f.IsList():
		s = ymap{{"type", "array"}}
		if desc != "" {
			s.set("description", desc)
		}
		s.set("items", g.valueSchema(f, depth+1))
	default:
		s = g.valueSchema(f, depth)
		if desc != "" {
			// A field's own comment says more than its message's, but a
			// format hint (RFC 3339, base64) is kept after it.
			if hint, ok := formatHint(f, s); ok {
				desc += " " + hint
			}
			s = withDescription(s, desc)
		}
	}
	if strings.Contains(desc, "UNTRUSTED") {
		s = insertAfter(s, "description", entry{"x-untrusted", true})
	}
	return s
}

// valueSchema is the schema of one value of f's type: f itself when
// singular, an element when repeated, a value when f is a map's value.
func (g *platformEmitter) valueSchema(f protoreflect.FieldDescriptor, depth int) ymap {
	switch f.Kind() {
	case protoreflect.StringKind:
		return ymap{{"type", "string"}}
	case protoreflect.BytesKind:
		return ymap{{"type", "string"}, {"description", "Base64."}}
	case protoreflect.BoolKind:
		return ymap{{"type", "boolean"}}
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		return ymap{{"type", "number"}}
	case protoreflect.EnumKind:
		var names []any
		for i := 0; i < f.Enum().Values().Len(); i++ {
			names = append(names, string(f.Enum().Values().Get(i).Name()))
		}
		return ymap{{"type", "string"}, {"enum", names}}
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return g.messageSchema(f.Message(), depth)
	}
	// Every integer kind, 64-bit ones included: a JSON number.
	return ymap{{"type", "integer"}}
}

func (g *platformEmitter) messageSchema(md protoreflect.MessageDescriptor, depth int) ymap {
	switch md.FullName() {
	case "google.protobuf.Timestamp":
		return ymap{{"type", "string"}, {"description", "RFC 3339."}}
	case "google.protobuf.Duration":
		return ymap{{"type", "string"}, {"description", `A duration such as "1.5s".`}}
	case "google.protobuf.Struct":
		return ymap{{"type", "object"}}
	}
	s := ymap{{"type", "object"}}
	if summary, _ := messageProse(g.comment(md)); summary != "" {
		s.set("description", summary)
	}
	if depth >= maxSchemaDepth {
		return s
	}
	s.set("additionalProperties", false)
	props := ymap{}
	var required []any
	for i := 0; i < md.Fields().Len(); i++ {
		f := md.Fields().Get(i)
		props.set(string(f.Name()), g.fieldSchema(f, depth+1))
		if alwaysPresent(f) {
			required = append(required, string(f.Name()))
		}
	}
	s.set("properties", props)
	if len(required) > 0 {
		s.set("required", required)
	}
	return s
}

// alwaysPresent reports a field the delivery always sets: implicit presence
// (a proto3 scalar, a list, a map), rendered even at its zero value.
func alwaysPresent(f protoreflect.FieldDescriptor) bool {
	return !f.HasPresence() || f.IsList() || f.IsMap()
}

// formatHint is the description valueSchema gave a value whose text has a
// format (a timestamp, a duration, bytes), which a field's comment does not
// replace.
func formatHint(f protoreflect.FieldDescriptor, s ymap) (string, bool) {
	hinted := f.Kind() == protoreflect.BytesKind ||
		f.Kind() == protoreflect.MessageKind && (f.Message().FullName() == "google.protobuf.Timestamp" || f.Message().FullName() == "google.protobuf.Duration")
	if !hinted {
		return "", false
	}
	for _, e := range s {
		if e.K == "description" {
			return e.V.(string), true
		}
	}
	return "", false
}

// withDescription is s with desc as its description: in place of the one it
// has, else right after its type.
func withDescription(s ymap, desc string) ymap {
	out := slices.Clone(s)
	for i, e := range out {
		if e.K == "description" {
			out[i].V = desc
			return out
		}
	}
	return insertAfter(out, "type", entry{"description", desc})
}

func insertAfter(s ymap, key string, add entry) ymap {
	out := ymap{}
	done := false
	for _, e := range s {
		out = append(out, e)
		if e.K == key && !done {
			out = append(out, add)
			done = true
		}
	}
	if !done {
		out = append(out, add)
	}
	return out
}

// comment is d's leading comment as one line of prose.
func (g *platformEmitter) comment(d protoreflect.Descriptor) string {
	loc := g.file.SourceLocations().ByDescriptor(d)
	return strings.Join(strings.Fields(loc.LeadingComments), " ")
}

// messageProse splits a payload message's comment into its first sentence
// and the rest, dropping the "<MessageName>: " lead the protos write: the
// summary is one line, the description the whole.
func messageProse(c string) (summary, rest string) {
	if name, after, ok := strings.Cut(c, ": "); ok && !strings.Contains(name, " ") {
		c = after
	}
	if c == "" {
		return "", ""
	}
	c = strings.ToUpper(c[:1]) + c[1:]
	if i := strings.Index(c, ". "); i >= 0 {
		return c[:i+1], strings.TrimSpace(c[i+2:])
	}
	return c, ""
}

var quoted = regexp.MustCompile(`"([^"\s]+)"`)

// firstQuoted is the first "quoted" word of a comment: the example value
// of an attribute whose comment lists its values.
func firstQuoted(c string) string {
	if m := quoted.FindStringSubmatch(c); m != nil {
		return m[1]
	}
	return ""
}

// syncManifest rewrites the generated block of manifest.yaml's `triggers:`
// list: one `$ref` per arm, in the proto's order. Everything outside the
// block (the connection, the hand-written vulnerability.found) is left alone.
func (g *platformEmitter) syncManifest(arms []platformArm) ([]byte, error) {
	path := filepath.Join(g.root, platformCatalogDir, "manifest.yaml")
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(b), "\n")
	begin, end := -1, -1
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "  # BEGIN "+generatedMarker):
			begin = i
		case strings.HasPrefix(l, "  # END "+generatedMarker):
			end = i
		}
	}
	if begin < 0 || end < begin {
		return nil, fmt.Errorf("%s: no generated block in its `triggers:` list (a line starting %q, then one starting %q)",
			path, "  # BEGIN "+generatedMarker, "  # END "+generatedMarker)
	}
	block := []string{platformBlockBegin}
	for _, a := range arms {
		block = append(block, "  - $ref: "+eventsDirName+"/"+a.typ+".yaml")
	}
	block = append(block, platformBlockEnd)
	out := append(append(append([]string{}, lines[:begin]...), block...), lines[end+1:]...)
	return []byte(strings.Join(out, "\n")), nil
}
