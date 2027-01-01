// File: internal/codegen/proto_markers.go
//
// The `forge:*` PROTO marker registry — the single source of truth for the
// marker vocabulary a .proto comment may carry, and the twin of
// schemadef.KnownColumnMarkers on the SQL side.
//
// Before this registry the vocabulary was implicit: six markers spelled as
// six separate regexes across three packages (the raw scanner here, the
// descriptor path in internal/cli/forge_descriptor.go, the hook generator in
// internal/cli/generate_frontend_hooks.go). Nothing enumerated them, so
// nothing could answer "is this a marker forge knows?" — and a misspelled
// marker was therefore indistinguishable from an ordinary proto comment.
// That is exactly how `forge:server-set` (renamed to `forge:read-only`) went
// silent: the old spelling reads as prose, the field stays client-writable
// on Create/Update, and the birth exits zero with no warning.
//
// The registry closes that by giving the recognizers and the
// unknown-proto-marker lint check (internal/cli/lint/lint_proto_markers.go)
// ONE vocabulary. Each recognizer keeps its own scanning logic — the raw
// scanner reads `//`-prefixed source lines, the descriptor path reads text
// buf has already stripped the slashes from — but every one of them now
// spells its marker with a constant from this file, so a rename lands in one
// place and the lint check can never enforce a vocabulary the scanners have
// moved on from.
//
// SCOPE: proto comments only. The `forge:*` markers read out of Go source
// (forge:constructor, forge:optional-dep, forge:no-observe, forge:service,
// forge:exclude-contract, forge:external-component, forge:not-a-component,
// forge:outbound-io, forge:gen, forge:placeholder, forge:custom-read-shape,
// forge:hash) and the
// ones read out of postgres catalog comments (schemadef.KnownColumnMarkers:
// forge:immutable, forge:ref, forge:version, forge:fill) are deliberately
// NOT here. They are legitimate markers in their own files, but none of them
// is read from a .proto, so registering them would teach the proto check to
// accept a marker that does nothing where it was written.

package codegen

import (
	"regexp"
	"sort"
	"strings"
)

// The markers a .proto comment may carry. Each names the recognizer
// that consumes it, because they are not all consumed by the same pass —
// a fact the registry has to cover or the lint check would flag a valid
// marker whose reader it did not know about.
const (
	// ProtoMarkerEntity tablizes a top-level message at birth. Read by the
	// raw scanner (ScanRawProtoDir) — the message may be brand new and not
	// yet reachable from any RPC, so the compiled descriptor cannot carry it.
	ProtoMarkerEntity = "forge:entity"

	// ProtoMarkerSoftDelete births the entity with a nullable deleted_at
	// column. Implies ProtoMarkerEntity. Read by the raw scanner.
	ProtoMarkerSoftDelete = "forge:soft-delete"

	// ProtoMarkerAppendOnly births the entity without Update/Delete RPCs and
	// with a DB guard rejecting both. Implies ProtoMarkerEntity. Read by the
	// raw scanner.
	ProtoMarkerAppendOnly = "forge:append-only"

	// ProtoMarkerReadOnly keeps a field on the entity and on Get/List but
	// never lets a client write it: omitted from the born Create request,
	// and refused/preserved by the generated CRUD Update on every generate
	// (ReadOnlyColumns). Read by BOTH the raw scanner (at birth) and the
	// descriptor path (fieldHasReadOnlyMarker).
	ProtoMarkerReadOnly = "forge:read-only"

	// ProtoMarkerComputed is ProtoMarkerReadOnly plus a DECLARED OBLIGATION:
	// the field is omitted from the born Create/Update requests exactly as
	// read-only is, and the author is additionally stating that something in
	// the app derives its value. The unwritten-computed-field lint check
	// (internal/cli/lint/lint_computed_fields.go) holds them to it.
	//
	// It exists because read-only alone is silent about the SECOND half. A
	// read-only field forge omits from Create and nothing populates takes the
	// column default — `0` for a money column — and the app shows $0.00 with
	// no error anywhere: no constraint is violated, no test fails, and the
	// only symptom is a human eventually reading a screen. The motivating
	// case was a line item's amount_cents, whose comment promised
	// quantity × unit price and whose rows were all zero.
	//
	// Read by BOTH read-only recognizers (the raw scanner at birth and the
	// descriptor path), which treat it as read-only — a marker that only lint
	// understood would change no generated output and would be a second
	// spelling of nothing.
	ProtoMarkerComputed = "forge:computed"

	// ProtoMarkerGenerated carries a SQL expression, verbatim, as the rest
	// of the comment line: `// forge:generated round(quantity *
	// unit_price_cents)::BIGINT`. Birth emits the field's column as
	// `<col> <type> [NOT NULL] GENERATED ALWAYS AS (<expr>) STORED` — NOT
	// NULL exactly when the field is not `optional`, the same
	// presence-is-nullability rule every other born column follows — and the
	// field is read-only (omitted from the born Create request) because
	// postgres refuses any write to the column anyway.
	//
	// It exists because the db skill's own advice — a value derived from the
	// SAME row is `GENERATED ALWAYS AS (…) STORED` — could not be followed at
	// birth: the field was born `BIGINT NOT NULL DEFAULT 0` and the owned
	// migration was hand-edited immediately afterwards, every time.
	//
	// The expression is copied, never parsed. Birth applies the rendered
	// migration to the shadow database before writing anything, so an
	// expression postgres rejects fails the birth naming this marker's file
	// and line — postgres is the only parser of postgres expressions forge
	// trusts. After birth the marker is inert like every birth marker; the
	// applied schema's GENERATED column is the truth from then on.
	//
	// Read by BOTH read-only recognizers (it is in ReadOnlyProtoMarkers) so
	// the field leaves the write surface on every pass, and by the
	// expression extractors (GeneratedMarkerExpr) in the raw scanner and the
	// descriptor path.
	ProtoMarkerGenerated = "forge:generated"

	// ProtoMarkerSecret keeps the column but strips the field from read
	// responses. Read by the descriptor path (fieldHasSecretMarker) ONLY —
	// the raw scanner has no need for it, which is precisely why the
	// registry must be the union of what every pass reads rather than the
	// vocabulary of any single scanner.
	ProtoMarkerSecret = "forge:secret"

	// ProtoMarkerOwner declares, at birth, that a field's column names WHO
	// a row belongs to: the born create-table migration carries
	// `COMMENT ON COLUMN <table>.<col> IS 'forge:owner'`
	// (schemadef.ColumnMarkerOwner, the same spelling one layer down).
	//
	// It exists because the catalog marker alone could not be declared in
	// time. The owner-scoping wrapper is scaffolded into handlers_crud.go
	// only when that file is born, and bare `forge scaffold` births the
	// migration and generates the file in one run — so a column marked by a
	// later migration always met a file that already existed, and every
	// scoped handler had to be pasted from `forge project audit` by hand.
	// Declared on the field, the comment is in the schema before phase 2
	// runs, and the file is born scoped.
	//
	// Birth-only, like ProtoMarkerEntity: after birth the catalog comment
	// is the truth, evolved by a new migration. Read by BOTH extractors, as
	// ProtoMarkerReadOnly is — the raw scanner for a brand-new
	// `// forge:entity` message, the descriptor path for `forge scaffold
	// entity --from-proto`. It may follow another field marker on one
	// comment line (`// forge:read-only forge:owner`); see OwnerMarkerLineRE.
	ProtoMarkerOwner = "forge:owner"

	// ProtoMarkerGuards declares that a CUSTOM RPC owns a column's writes,
	// naming the column as `<table>.<column>`. Written on a FIELD of that
	// rpc's request message; the field it sits on is incidental — it is the
	// attachment point, not the subject. Read by the descriptor path
	// (fieldGuardTargets) and consumed by the frontend page generator,
	// which drops the named column from the scaffolded edit page's
	// update_mask.
	//
	// It exists because the page generator reasons from the ENTITY's column
	// list and can see nothing of what the service's custom RPCs enforce.
	// The measured case: RecordPayment refuses an overpayment, while the
	// scaffolded invoice edit page writes amount_cents raw through
	// UpdateInvoice — lower it below amount_paid_cents and the raw
	// invoices_not_overpaid CHECK surfaces as a 500. The state machine the
	// author wrote is bypassed by the form forge itself generated.
	//
	// The declaration is EXPLICIT because inference was tried and is
	// unsound. RecordPaymentRequest carries `invoice_id` and
	// `amount_cents`, yet guards `invoices.amount_paid_cents` — a column
	// its request never names — while `amount_cents`, the field a
	// name-matcher WOULD latch onto, is a freely editable column on a
	// different table. Matching request field names against entity columns
	// would therefore miss the real guard AND freeze an unrelated column,
	// both in silence. That is strictly worse than the defect it set out to
	// fix, which is why the marker names its target rather than implying it.
	ProtoMarkerGuards = "forge:guards"

	// ProtoMarkerMutation forces an rpc's generated React Query hook to be a
	// useMutation. Read by the frontend hook generator on EVERY generate,
	// not at birth — the one marker here that is not an entity-birth
	// concern, and another reason the registry cannot be derived from the
	// birth scanner alone.
	ProtoMarkerMutation = "forge:mutation"

	// ProtoMarkerQueryScope keys a custom READ's generated query under an
	// entity scope: `// forge:query-scope Run` above LastRunPerWorkflow
	// makes its key [service, "run", method, req] instead of
	// [service, method, req], so `<svc>Keys.run` — which every CRUD
	// mutation of Run invalidates — reaches it. Read by the frontend hook
	// generator on every generate, like ProtoMarkerMutation.
	//
	// Only a CRUD rpc's scope is derived (from its name). A custom read
	// keyed at service scope is refreshed by `.all` alone, so a CreateRun
	// left LastRunPerWorkflow stale. The scope is DECLARED rather than
	// inferred from a `<entity>_id` request field because that field names
	// what the read is filtered BY, not what it reads: a GetRunStats
	// filtered by workflow_id reads runs, and ListMessages filtered by
	// chat_id reads messages. A wrong inference narrows nothing but
	// silently misses the invalidation the scope was for.
	//
	// Applies to reads only. A custom mutation already invalidates the
	// whole service, which reaches every scope; a scope there would only
	// narrow that, and narrowing is how a read goes stale.
	ProtoMarkerQueryScope = "forge:query-scope"

	// ProtoMarkerCustom declares that ONE rpc is a custom rpc, whatever its
	// name. An rpc is otherwise CRUD when it is unary, named exactly
	// Create<E>/Get<E>/Update<E>/Delete<E>/List<Es>, and <E> has both a table
	// and a wire message — a rule about NAMES, which cannot see that
	// CreateTask also wires the task's dependencies, or that ListTasks reads a
	// join. Marked, the rpc is custom on both sides of the wire: it gets a
	// pb-through stub and a scaffold test row, no CRUD shim or op, no entity
	// page, its hook invalidates at service scope, and it makes no CRUD
	// entity — so when every CRUD-named rpc of an entity carries it, the table
	// gets no CRUD wiring, page or seed root. It KEEPS its store: the ORM
	// projects every table whatever its rpcs (BuildORMEntities), and the
	// store opt-out is `forge:no-entity` on the table.
	//
	// It exists because the alternative the framework guide forbids —
	// renaming the rpc to dodge detection — was the only way to say this. A
	// project adopting forge with rpcs that are CRUD in name only (reliant had
	// 52) could not adopt a service without forge wiring generic CRUD over
	// its business logic.
	//
	// A comment marker rather than a (forge.v1.method) option, for the reason
	// ProtoMarkerUnmanaged gives: auth_required and errors are facts about
	// the API CONTRACT, which every client reads off the descriptor; whether
	// forge or the author implements the handler is not, and must not cost a
	// project the forge.proto import to declare.
	//
	// Read by the descriptor path (Method.Custom) from the rpc's leading
	// comment blocks — the attached one and any detached one between it and
	// the previous declaration — and by the raw scanner (RawProtoRPC.Custom)
	// from every comment line above the rpc. Never from a trailing comment:
	// protobuf hands a block written under one rpc for the next to the one
	// above it, or drops it, so generate refuses a trailing marker and a
	// marker the source shows but the descriptor lost. A near-miss spelling
	// on an rpc, or the marker on a service or message, fails generate too.
	ProtoMarkerCustom = "forge:custom"

	// ProtoMarkerUnmanaged takes a whole SERVICE out of forge's service
	// model: buf still generates its Go/TS wire code and its descriptor
	// entry, but forge scaffolds and generates nothing service-scoped for
	// it — no internal/handlers/<svc>/, no rpc stubs or scaffold tests, no
	// mocks, CRUD wiring or entities, no mount, compose entry or
	// subcommand, no frontend hooks or pages — and every audit and lint
	// that checks a service's handlers skips it. Deleting the line adopts
	// the service; the next `forge generate` scaffolds it like any other.
	//
	// It exists so a project with handlers that already live somewhere
	// else can adopt forge one service at a time. Without it the first
	// generate scaffolds a stub for every rpc of every service at once.
	//
	// The one projection that still covers an unmanaged service is the
	// open-procedure set (pkg/middleware/procedures_gen.go): auth_required
	// is a fact about the API contract, not about who implements the
	// handler, and a declared-public rpc must not fail closed because its
	// handler is mounted by hand.
	//
	// Read by the descriptor path (ServiceDef.Unmanaged) and by the raw
	// scanner (RawProtoService.Unmanaged), from the comment block above
	// `service X {`, with the entity markers' placement rule — or, naming
	// the service, from the file header (`// forge:unmanaged X` above
	// `syntax` or `package`; see HeaderUnmanagedMarkers). The header form
	// exists because code generators render a service's leading comments,
	// detached blocks included, into the generated API docs (protoc's Python
	// gRPC plugin copies them into the servicer docstrings); no generator
	// attaches a syntax or package comment to a service. The skills teach
	// the comment trailing `package`, because protoc-gen-go and connect-go
	// copy the leading syntax/package comments into every Go file header.
	ProtoMarkerUnmanaged = "forge:unmanaged"

	// ProtoMarkerRequestOption declares that a List request field is a
	// request knob, not a filter: an opt-in behaviour flag
	// (`bool withhold_costs_without_billing_read`) whose zero value is the
	// old behaviour. Read on every generate, by both extractors
	// (SchemaFieldDef.RequestOption, MessageFieldDef.RequestOption): the
	// generated List op filters on nothing for it, the scaffolded list page
	// renders no control for it, and forgeconv-list-filter-optional does not
	// judge it.
	//
	// forgeconv-list-filter-optional already leaves alone a field that names
	// none of the listed message's fields, because the generated filter
	// never reads one (forge#2264). The marker is for the knob that happens
	// to share its name with one, which name-matching would take for a
	// filter.
	ProtoMarkerRequestOption = "forge:request-option"

	// ProtoMarkerUnique declares, at birth, a UNIQUE index over one or more
	// of an entity's columns: `// forge:unique namespace,name` above
	// `message Job {` births
	// `CREATE UNIQUE INDEX jobs_namespace_name_key ON jobs (namespace, name);`
	// into the create-table migration. Repeat the line for several keys; a
	// single column (`// forge:unique email`) is a one-column key.
	//
	// It exists because uniqueness is a statement about a whole TABLE, so
	// nothing per-field could carry it — not the column mapping, not a field
	// marker, and not protovalidate, which validates one message at a time.
	// The only route was hand-editing the born migration, every time.
	//
	// A message-level marker, placed like ProtoMarkerEntity (a full-line
	// comment among the ones directly above a top-level `message X {`), and
	// it may follow the entity marker on its line (`// forge:entity
	// forge:unique a,b`). Like ProtoMarkerSoftDelete it implies
	// ProtoMarkerEntity: a key is a statement about the table the message is
	// born as, so a message carrying one is a message you want tabled.
	// Every column must be one the birth gives the table; a misplaced marker,
	// an unknown column or a near-miss spelling refuses the birth, naming the
	// file and line, because a dropped key is a constraint the author
	// believes the database enforces and it does not.
	//
	// Birth-only, like ProtoMarkerEntity: afterwards the applied schema's
	// unique index is the truth. A key added to an already-born message is
	// reported by `forge scaffold` with the index to write in a new
	// migration; no command writes it for you. Read by the raw scanner
	// (RawProtoMessage.Unique), for both birth paths.
	ProtoMarkerUnique = "forge:unique"
)

// requestOptionMarkerLineRE recognizes ProtoMarkerRequestOption in a
// `//`-prefixed proto comment, leading the field on its own line or trailing
// its declaration (the raw scanner's shape).
var requestOptionMarkerLineRE = ProtoMarkerAnyLineRE([]string{ProtoMarkerRequestOption})

// requestOptionMarkerCommentRE is requestOptionMarkerLineRE for comment text
// buf has already stripped the `//` from — the descriptor path's shape.
var requestOptionMarkerCommentRE = ProtoMarkerAnyCommentRE([]string{ProtoMarkerRequestOption})

// CommentMarksRequestOption reports whether a field's comment text (slashes
// already stripped, the descriptor path's shape) carries
// ProtoMarkerRequestOption.
func CommentMarksRequestOption(comment string) bool {
	return requestOptionMarkerCommentRE.MatchString(comment)
}

// KnownProtoMarkers is the complete set of `forge:*` marker names a .proto
// comment may carry, spanning every pass that reads one (entity birth,
// descriptor projection, frontend hook generation). It is the single source
// of truth shared by `forge project annotations` (internal/cli/annotations.go)
// and the unknown-proto-marker lint check (internal/cli/lint), mirroring
// schemadef.KnownColumnMarkers on the SQL side so that neither the docs nor
// the linter can drift from what the scanners actually recognize.
var KnownProtoMarkers = []string{
	ProtoMarkerEntity,
	ProtoMarkerSoftDelete,
	ProtoMarkerAppendOnly,
	ProtoMarkerReadOnly,
	ProtoMarkerComputed,
	ProtoMarkerGenerated,
	ProtoMarkerSecret,
	ProtoMarkerOwner,
	ProtoMarkerGuards,
	ProtoMarkerMutation,
	ProtoMarkerQueryScope,
	ProtoMarkerCustom,
	ProtoMarkerUnmanaged,
	ProtoMarkerRequestOption,
	ProtoMarkerUnique,
}

// uniqueMarkerAfterMarkers is the tail the unique recognizer shares with the
// owner one: any run of other `forge:*` tokens, then the marker itself, so
// `// forge:entity forge:unique a,b` reads — but prose that merely mentions
// the marker mid-sentence does not. The hyphen ends no match, so a longer
// token (`forge:unique-together`) is never this marker.
const uniqueMarkerAfterMarkers = `(?:forge:[\w-]+(?:=\S*)?[ \t]+)*` + `forge:unique` + `(?:[^\w-]|$)`

// UniqueMarkerLineRE recognizes ProtoMarkerUnique in a `//`-prefixed proto
// comment anywhere on a raw source line — the leading full-line form birth
// honours, and the trailing form after a field it refuses as misplaced.
var UniqueMarkerLineRE = regexp.MustCompile(`//+[ \t]*` + uniqueMarkerAfterMarkers)

// uniqueColumnsRE captures the column list after the marker — identifiers
// separated by commas, blanks allowed around each comma — and the rest of the
// line after it.
var uniqueColumnsRE = regexp.MustCompile(`forge:unique[ \t]+(\w+(?:[ \t]*,[ \t]*\w+)*)(.*)$`)

// UniqueMarkerColumns returns the columns one `forge:unique` marker line
// names, in the order written, and whether the line carries the marker at
// all. A marker with no column list reports (nil, true) — the caller refuses
// it, since a key over nothing is not an index postgres can build.
//
// Prose may follow the list after a punctuation mark (`// forge:unique
// namespace,name — one name per namespace`), never after a bare blank:
// `// forge:unique namespace and name` would otherwise read as a ONE-column
// key on namespace, a stricter table than its author meant, in silence. A
// word after the list therefore yields (nil, true) as well.
//
// The columns are returned as written: duplicates, and names that are no
// column of the table, are the birth's to refuse, because only it knows the
// columns the table is born with.
func UniqueMarkerColumns(line string) (cols []string, found bool) {
	loc := UniqueMarkerLineRE.FindStringIndex(line)
	if loc == nil {
		return nil, false
	}
	m := uniqueColumnsRE.FindStringSubmatch(strings.TrimRight(line[loc[0]:], " \t\r"))
	if m == nil {
		return nil, true
	}
	if rest := strings.TrimLeft(m[2], " \t"); rest != "" && isWordByte(rest[0]) {
		return nil, true
	}
	for _, c := range strings.Split(m[1], ",") {
		cols = append(cols, strings.TrimSpace(c))
	}
	return cols, true
}

// isWordByte reports whether b is a regexp `\w` byte.
func isWordByte(b byte) bool {
	return b == '_' || ('0' <= b && b <= '9') || ('a' <= b && b <= 'z') || ('A' <= b && b <= 'Z')
}

// UniqueMarkerNearMiss returns the first `forge:*` token on a comment line
// that is a misspelling of ProtoMarkerUnique (`forge:uniqe`, `forge:uniq`,
// `forge:unique-index`), or "" when there is none. Refused at birth for the
// reason UnmanagedMarkerNearMiss gives: a misspelled key births a table
// WITHOUT the constraint its author believes is there, and the duplicate rows
// it was written to prevent surface only in production.
func UniqueMarkerNearMiss(line string) string {
	for _, tok := range forgeTokenRE.FindAllString(line, -1) {
		if tok == ProtoMarkerUnique || IsKnownProtoMarker(tok) {
			continue
		}
		if ClosestFrom(tok, []string{ProtoMarkerUnique}) != "" {
			return tok
		}
	}
	return ""
}

// customCommentRE recognizes ProtoMarkerCustom in comment text buf has already
// stripped the `//` from. Stricter than ProtoMarkerCommentRE: a hyphen also
// ends the match, so `forge:custom-read-shape` (a Go-source marker with a
// different meaning) never reads as this one.
var customCommentRE = regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(ProtoMarkerCustom) + `(?:[^\w-]|$)`)

// CommentMarksCustom reports whether an rpc's comment text (slashes already
// stripped, the descriptor path's shape) carries ProtoMarkerCustom.
func CommentMarksCustom(comment string) bool {
	return customCommentRE.MatchString(comment)
}

// CustomMarkerNearMiss returns the first `forge:*` token in an rpc's comment
// that is a misspelling of ProtoMarkerCustom (`forge:cusotm`,
// `forge:custom-rpc`), or "" when there is none. Refused for the reason
// UnmanagedMarkerNearMiss gives: a misspelled forge:custom leaves the rpc
// CRUD, and the next generate wires generic CRUD over the logic the marker
// was written to protect.
func CustomMarkerNearMiss(comment string) string {
	if CommentMarksCustom(comment) {
		return ""
	}
	for _, tok := range forgeTokenRE.FindAllString(comment, -1) {
		if tok == ProtoMarkerCustom || IsKnownProtoMarker(tok) {
			continue
		}
		if ClosestFrom(tok, []string{ProtoMarkerCustom}) != "" {
			return tok
		}
	}
	return ""
}

// unmanagedCommentRE recognizes ProtoMarkerUnmanaged in comment text buf has
// already stripped the `//` from — any line of the block, prose after the
// token tolerated, a longer token that merely starts with it refused.
var unmanagedCommentRE = ProtoMarkerCommentRE(ProtoMarkerUnmanaged)

// CommentMarksUnmanaged reports whether a service's comment text (slashes
// already stripped, the descriptor path's shape) carries ProtoMarkerUnmanaged.
func CommentMarksUnmanaged(comment string) bool {
	return unmanagedCommentRE.MatchString(comment)
}

// headerUnmanagedRE reads the file-header form of ProtoMarkerUnmanaged off one
// comment line, with or without its `//`: the marker, then optionally the
// service it names. Group 1 is the name, empty for a bare marker.
var headerUnmanagedRE = regexp.MustCompile(`(?m)^[ \t]*(?://+)?[ \t]*` + regexp.QuoteMeta(ProtoMarkerUnmanaged) + `(?:[ \t]+([A-Z]\w*))?(?:[^\w-]|$)`)

// HeaderUnmanagedMarkers returns, in source order, one entry per
// `forge:unmanaged` line in the comment text of a file header (the comments
// above `syntax` and above `package`, slashes stripped or not): the service
// the line names, or "" for a bare marker that names none.
//
// The marker belongs to a service, and a generator that renders a service's
// leading comments (the Python gRPC plugin copies them into its servicer
// docstrings) would publish it as API documentation. A header comment is
// attached to the syntax or package declaration instead, so
// `// forge:unmanaged ChatService — <why>` there marks ChatService
// unmanaged without being rendered as service docs. The documented spot is
// the comment TRAILING `package` (the line after it, then a blank line):
// protoc-gen-go and protoc-gen-connect-go copy the LEADING comments of
// `syntax` and `package` into every generated Go file's header, and no
// generator renders a trailing one. A marker that names no service does
// nothing in a header.
func HeaderUnmanagedMarkers(comment string) []string {
	var out []string
	for _, m := range headerUnmanagedRE.FindAllStringSubmatch(comment, -1) {
		out = append(out, m[1])
	}
	return out
}

// forgeTokenRE finds every `forge:<name>` token in comment text.
var forgeTokenRE = regexp.MustCompile(`forge:[A-Za-z][\w-]*`)

// UnmanagedMarkerNearMiss returns the first `forge:*` token in a service's
// comment that is a misspelling of ProtoMarkerUnmanaged (`forge:unmanged`,
// `forge:un-managed`), or "" when there is none.
//
// The proto-markers lint reports an unknown marker as a warning, because one
// is usually prose. On a service this one is not: a misspelled
// forge:unmanaged leaves the service managed, and the next generate scaffolds
// a stub for every one of its rpcs — the exact outcome the marker was written
// to prevent. So the descriptor path refuses a near miss outright. Known
// markers and tokens nowhere near this one stay prose.
func UnmanagedMarkerNearMiss(comment string) string {
	if CommentMarksUnmanaged(comment) {
		return "" // the marker is there; nothing was lost
	}
	for _, tok := range forgeTokenRE.FindAllString(comment, -1) {
		if tok == ProtoMarkerUnmanaged || IsKnownProtoMarker(tok) {
			continue
		}
		if ClosestFrom(tok, []string{ProtoMarkerUnmanaged}) != "" {
			return tok
		}
	}
	return ""
}

// guardTargetRE matches ONE `forge:guards <table>.<column>` declaration and
// captures the target. It accepts the comment in both shapes forge reads
// proto comments in — the raw `//`-prefixed source line and the text buf has
// already stripped the slashes from — because unlike the other field markers
// this one is read by BOTH a source scan (the lint check) and the descriptor
// path, and two spellings of one grammar is how they would come to disagree
// about what a target is.
//
// The target must be `<table>.<column>`: the table half is load-bearing, not
// decoration. `payments.amount_cents` and `invoices.amount_cents` are
// different columns that share a name, and that exact pair is what made
// name-only matching unusable.
// The two alternatives are the two shapes, not two spellings of one: `//+\s*`
// matches a comment anywhere on a RAW source line — which is where the marker
// is most naturally written, trailing the field it rides on — while `^\s*`
// matches text buf has already stripped the slashes from. Anchoring to line
// start ALONE silently matched nothing in raw source, so the lint check found
// no guards at all while the descriptor path found them fine.
var guardTargetRE = regexp.MustCompile(`(?m)(?:^\s*|//+\s*)` +
	regexp.QuoteMeta(ProtoMarkerGuards) + `\s+(\w+\.\w+)`)

// GuardTargets returns every `<table>.<column>` a comment declares with
// ProtoMarkerGuards, in declaration order. Trailing prose after the target
// is tolerated (`forge:guards invoices.amount_paid_cents — refuses
// overpayment`), a bare `forge:guards` with no target yields nothing, and a
// longer token that merely starts with the marker (`forge:guardsmen`) is
// refused — the same exactness the rest of the registry enforces, for the
// same reason: a marker that half-matches changes generated output on a
// spelling its author never wrote.
//
// A field may carry several, which is the shape a multi-column guard
// actually takes: ScheduleJob owns crew_id, scheduled_start AND
// scheduled_end together, and declaring them one per line keeps each target
// individually greppable.
func GuardTargets(comment string) []string {
	var out []string
	for _, m := range guardTargetRE.FindAllStringSubmatch(comment, -1) {
		out = append(out, m[1])
	}
	return out
}

// RemovedProtoMarkers maps a spelling forge USED to recognize onto the
// marker that replaced it. Entries here are inert — nothing in any scanner
// consults this map, and a proto carrying one of these keys behaves exactly
// as if it carried arbitrary prose, which is the point. It exists so the
// lint check can say "renamed to X" instead of the far less actionable
// "unrecognized", turning the one diagnostic an author gets into a runbook.
//
// Adding a key here must never be mistaken for restoring the alias: the
// contract is that the old spelling stays dead and only the MESSAGE about it
// improves.
var RemovedProtoMarkers = map[string]string{
	// Renamed to forge:read-only. The rename left no diagnostic behind, so
	// an author writing the old spelling got complete silence — the field
	// stayed client-writable on Create/Update and the birth exited zero.
	"forge:server-set": ProtoMarkerReadOnly,
}

// retiredMarkerRE recognizes ONE retired spelling in a `//`-prefixed proto
// comment. Built per marker with the same builder the live markers use, so
// a retired spelling is matched by exactly the rule that used to match it —
// glued `//forge:server-set` included, trailing prose tolerated, and a
// longer token that merely starts with it (`forge:server-settings`)
// refused.
func retiredMarkerRE(marker string) *regexp.Regexp { return protoMarkerLineRE(marker) }

// RetiredProtoMarkerSites returns every retired-spelling occurrence in one
// .proto file's source, as byte offsets paired with the marker found and
// its replacement.
//
// This is deliberately a SOURCE scan over the same text the raw scanner
// reads, not a token scan over all prose containing `forge:`: only the
// exact retired spellings in RemovedProtoMarkers can match, so a comment
// merely mentioning `forge:server-set` in a sentence still matches (it is
// the same regex that would have honoured it) while unrelated prose,
// unknown typos, and markers belonging to other passes (forge:mutation,
// forge:secret) cannot. Typos stay the lint check's business at warning
// severity; a retired spelling has a definite fix and is escalated here.
func RetiredProtoMarkerSites(content string) []RetiredProtoMarkerMatch {
	var out []RetiredProtoMarkerMatch
	for marker, replacement := range RemovedProtoMarkers {
		for _, loc := range retiredMarkerRE(marker).FindAllStringIndex(content, -1) {
			out = append(out, RetiredProtoMarkerMatch{
				Offset:     loc[0],
				Marker:     marker,
				ReplacedBy: replacement,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Offset < out[j].Offset })
	return out
}

// RetiredProtoMarkerMatch is one retired-spelling occurrence located in
// proto source, before it is attributed to a message.
type RetiredProtoMarkerMatch struct {
	// Offset is the byte offset of the match within the scanned content.
	Offset int
	// Marker is the retired spelling as registered (e.g. forge:server-set).
	Marker string
	// ReplacedBy is the marker that superseded it.
	ReplacedBy string
}

// IsKnownProtoMarker reports whether name is a marker forge reads out of a
// proto comment. The comparison is EXACT: `forge:read-only-ish` is not
// `forge:read-only`, the same discipline the column-marker check enforces so
// a longer marker cannot pass as a shorter one it merely starts with.
func IsKnownProtoMarker(name string) bool {
	for _, m := range KnownProtoMarkers {
		if name == m {
			return true
		}
	}
	return false
}

// ClosestProtoMarker returns the known proto marker nearest to name by
// Levenshtein distance, or "" when nothing is close enough to be worth
// suggesting. The cutoff scales with the name's length (a third of it,
// minimum 1) so a genuine typo — `forge:read-only`, `forge:etnity` — earns a
// suggestion while unrelated prose that happens to start with `forge:` does
// not get an arbitrary marker pinned on it.
//
// A removed spelling is deliberately NOT resolved here; RemovedProtoMarkers
// carries a better answer than edit distance can, and the caller checks it
// first.
func ClosestProtoMarker(name string) string {
	return ClosestFrom(name, KnownProtoMarkers)
}

// ClosestFrom returns the entry of vocabulary nearest to name by
// Levenshtein distance, or "" when nothing is close enough to be worth
// suggesting. The cutoff scales with the name's length (a third of it,
// minimum 1), so a genuine typo earns a suggestion while an unrelated
// token does not get an arbitrary entry pinned on it.
//
// Exported as the vocabulary-agnostic core of [ClosestProtoMarker] so the
// checks that validate a DIFFERENT forge vocabulary — the annotation
// OPTION fields in internal/cli/lint/lint_proto_options.go, read off the
// compiled descriptors — score near-misses by exactly the same rule
// rather than growing a second, subtly different one.
func ClosestFrom(name string, vocabulary []string) string {
	best, bestDist := "", -1
	for _, m := range vocabulary {
		d := levenshtein(name, m)
		if bestDist < 0 || d < bestDist {
			best, bestDist = m, d
		}
	}
	cutoff := len(name) / 3
	if cutoff < 1 {
		cutoff = 1
	}
	if bestDist > cutoff {
		return ""
	}
	return best
}

// levenshtein is the standard two-row edit distance. Small and local on
// purpose: the only caller is ClosestProtoMarker, and the marker names it
// compares are a handful of short strings.
func levenshtein(a, b string) int {
	if a == b {
		return 0
	}
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	curr := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		curr[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			curr[j] = min(min(curr[j-1]+1, prev[j]+1), prev[j-1]+cost)
		}
		prev, curr = curr, prev
	}
	return prev[len(br)]
}

// protoMarkerLineRE builds the recognizer for a marker written as a
// `//`-prefixed proto comment: `//\s*` tolerates the glued `//forge:entity`
// spelling, and the trailing group tolerates prose after the token
// (`// forge:entity — orders table`) while still refusing a longer marker
// that merely starts with this one.
//
// The expression is NOT anchored to line start, so the same pattern matches
// a TRAILING inline comment; callers that want the leading-full-line form
// only (the entity-level markers) anchor it themselves via
// protoMarkerFullLineRE.
func protoMarkerLineRE(marker string) *regexp.Regexp {
	return regexp.MustCompile(`//+\s*` + regexp.QuoteMeta(marker) + `(\s|$|[^\w])`)
}

// ReadOnlyProtoMarkers are the markers that exclude a field from the born
// Create/Update request messages. ProtoMarkerComputed is read-only PLUS a
// declared derivation obligation, so every pass that honours read-only must
// honour it identically — a marker that changed no generated output would
// be a second spelling of nothing, and a field marked computed but still
// client-writable is the exact silent-write hole read-only exists to close.
//
// ProtoMarkerGenerated is here for the same reason: postgres refuses every
// write to a GENERATED column, so a field still carried on the Create request
// would be a client-writable value the database rejects on insert.
//
// Exported as a set rather than left as independent regexes because the
// implication has to hold in BOTH recognizers (the raw scanner at birth and
// the descriptor path). Two hand-maintained lists is how one of them ends up
// honouring a marker the other ignores, which would make a field's
// writability depend on which pass found it.
var ReadOnlyProtoMarkers = []string{ProtoMarkerReadOnly, ProtoMarkerComputed, ProtoMarkerGenerated}

// generatedExprRE captures the expression a `forge:generated` marker
// carries: everything after the token and at least one blank, to the end of
// that line. It accepts both comment shapes forge reads — a raw
// `//`-prefixed source line and the text buf has already stripped the
// slashes from — on any line of a multi-line block, like guardTargetRE.
//
// The token must be followed by whitespace. `forge:generated(a + b)` is
// recognized as the marker by the read-only family's looser grammar
// (ProtoMarkerAnyLineRE accepts any non-word character after a name) but
// yields no expression here, so birth refuses it by line rather than
// guessing where the token ends and the SQL begins.
var generatedExprRE = regexp.MustCompile(`(?m)^[ \t]*(?://+[ \t]*)?` +
	regexp.QuoteMeta(ProtoMarkerGenerated) + `(?:[ \t]+([^\n]*))?$`)

// GeneratedMarkerExpr returns the SQL expression carried by a
// `forge:generated` marker in comment, trimmed, and whether comment carries
// the marker at all. A marker with nothing after it reports ("", true): the
// caller refuses that, since a GENERATED column with no expression is not a
// column postgres can create.
//
// The expression is the REST OF THE LINE, verbatim. Prose cannot share the
// line — there is no telling where SQL ends — so a comment explaining the
// derivation goes on its own line above.
func GeneratedMarkerExpr(comment string) (expr string, found bool) {
	if !generatedMarkerPresentRE.MatchString(comment) {
		return "", false
	}
	if m := generatedExprRE.FindStringSubmatch(comment); m != nil {
		return strings.TrimSpace(strings.TrimSuffix(m[1], "\r")), true
	}
	return "", true
}

// generatedMarkerPresentRE is the presence test, with exactly the grammar the
// read-only recognizers use to put the field off the write surface — so a
// field the scanners treat as generated is always one this extractor
// reports, even when it can recover no expression from it.
var generatedMarkerPresentRE = regexp.MustCompile(`(?m)^[ \t]*(?://+[ \t]*)?` +
	regexp.QuoteMeta(ProtoMarkerGenerated) + `(\s|$|[^\w])`)

// ownerMarkerAfterMarkers is the tail both owner recognizers share: any run
// of other `forge:*` tokens (each with an optional `=value`), then the owner
// marker itself. So `forge:owner` is read at the start of a comment, and
// also after the field markers it most often sits beside (`forge:read-only
// forge:owner`) — but never out of prose that merely mentions it.
const ownerMarkerAfterMarkers = `(?:forge:[\w-]+(?:=\S*)?[ \t]+)*` + `forge:owner` + `(?:\s|$|[^\w-])`

// OwnerMarkerLineRE recognizes ProtoMarkerOwner in a `//`-prefixed proto
// comment — a full line above the field, or a trailing comment after it.
var OwnerMarkerLineRE = regexp.MustCompile(`//+[ \t]*` + ownerMarkerAfterMarkers)

// OwnerMarkerCommentRE is OwnerMarkerLineRE for comment text buf has already
// stripped the `//` from — the descriptor path's shape, any line of a block.
var OwnerMarkerCommentRE = regexp.MustCompile(`(?m)^[ \t]*` + ownerMarkerAfterMarkers)

// ProtoMarkerAnyLineRE builds a recognizer matching ANY of markers in a
// `//`-prefixed proto comment, with the same spacing/trailing-prose rules as
// the single-marker builder. Alternation is over quoted marker names, so a
// longer token that merely starts with one of them is still refused.
func ProtoMarkerAnyLineRE(markers []string) *regexp.Regexp {
	return regexp.MustCompile(`//+\s*(?:` + quotedMarkerAlternation(markers) + `)(\s|$|[^\w])`)
}

// ProtoMarkerAnyCommentRE is ProtoMarkerAnyLineRE for comment text buf has
// already stripped the `//` from — the descriptor path's shape.
func ProtoMarkerAnyCommentRE(markers []string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^\s*(?:` + quotedMarkerAlternation(markers) + `)(\s|$|[^\w])`)
}

func quotedMarkerAlternation(markers []string) string {
	quoted := make([]string, 0, len(markers))
	for _, m := range markers {
		quoted = append(quoted, regexp.QuoteMeta(m))
	}
	return strings.Join(quoted, "|")
}

// protoMarkerFullLineRE is protoMarkerLineRE anchored to the start of the
// line: the marker must be the whole comment line, which is the documented
// site for the entity-level markers that precede a `message X {`.
func protoMarkerFullLineRE(marker string) *regexp.Regexp {
	return regexp.MustCompile(`^\s*//+\s*` + regexp.QuoteMeta(marker) + `(\s|$|[^\w])`)
}

// ProtoMarkerCommentRE builds the recognizer for a marker read out of a
// comment buf has ALREADY stripped the `//` from — the shape protogen hands
// to the descriptor path in internal/cli/forge_descriptor.go. Spacing and
// trailing prose are tolerated as above; `(?m)` lets it match any line of a
// multi-line comment block.
//
// Exported because its callers live outside this package, unlike the two
// raw-source builders above.
func ProtoMarkerCommentRE(marker string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(marker) + `(\s|$|[^\w])`)
}
