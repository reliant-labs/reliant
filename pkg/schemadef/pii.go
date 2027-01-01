package schemadef

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// ColumnMarkerPII classifies a column as personal data, and names its kind,
// so a masked copy of the database (forge/pkg/dbmask) replaces its values
// with fakes of the same shape:
//
//	COMMENT ON COLUMN users.email        IS 'forge:pii=email';
//	COMMENT ON COLUMN users.display_name IS 'forge:pii=name';
//	COMMENT ON COLUMN tickets.body       IS 'forge:pii — customers paste anything here';
//
// The argument is one of PIIKinds; the bare marker means PIIText. An argument
// that names no kind is a CommentMarkerProblems sentence, so a typo fails
// `forge generate` and `forge lint` instead of leaving the column classified
// as something nobody chose. Read with Column.PII.
//
// The marker changes no generated code and no grant: it is a classification
// a masking policy reads. A text-like column that declares nothing is masked
// anyway (dbmask's default), so the marker is how a column gets the RIGHT
// fake (an email that still looks like an email), not the only thing
// standing between a copy and a leak.
const ColumnMarkerPII = "forge:pii"

// The kinds of personal data a ColumnMarkerPII column may hold, named by its
// argument. Each is masked by the dbmask strategy of the same name, except
// PIIJSON (json-redact).
const (
	// PIIEmail is an email address.
	PIIEmail = "email"
	// PIIName is a person's name.
	PIIName = "name"
	// PIIPhone is a phone number.
	PIIPhone = "phone"
	// PIIAddress is a postal address.
	PIIAddress = "address"
	// PIIText is free text that may hold anything (the bare marker's kind).
	PIIText = "text"
	// PIIJSON is a json document whose string and number values may hold
	// personal data.
	PIIJSON = "json"
	// PIIIP is an IP address.
	PIIIP = "ip"
)

// PIIKinds is every kind a ColumnMarkerPII argument may name, in the order
// documentation lists them.
var PIIKinds = []string{PIIEmail, PIIName, PIIPhone, PIIAddress, PIIText, PIIJSON, PIIIP}

// ColumnMarkerPublic declares a text-like column that holds no personal data,
// so a masked copy keeps its values verbatim: `COMMENT ON COLUMN
// products.title IS 'forge:public — catalogue text, shown on the storefront'`.
// The reason is mandatory, like forge:readable's: it is the review record of
// an exception to masking's default. It shares its spelling with
// TableMarkerPublic one level up (a table whose rows every caller may read),
// and means the same thing about the column: nothing in it is private.
// Read with Column.PublicReason.
const ColumnMarkerPublic = TableMarkerPublic

// piiMarkerRE finds each ColumnMarkerPII declaration, with its `=<kind>`
// argument when it has one. The trailing guard makes it a whole-token match,
// so `forge:pii-ish` is not this marker.
var piiMarkerRE = regexp.MustCompile(regexp.QuoteMeta(ColumnMarkerPII) + `(?:=([A-Za-z0-9_-]*))?(?:[^\w=-]|$)`)

// publicColumnMarkerRE finds a ColumnMarkerPublic declaration as a whole
// token.
var publicColumnMarkerRE = regexp.MustCompile(`(?:^|[^\w:-])` + regexp.QuoteMeta(ColumnMarkerPublic) + `(?:[^\w=-]|$)`)

// PII returns the kind of personal data a ColumnMarkerPII column holds and
// whether it declares one. A declaration whose argument names no kind, or two
// that disagree, reports ok=false: it is a CommentMarkerProblems sentence.
func (c Column) PII() (kind string, ok bool) {
	kind, declared, problem := piiKind(c.Comment)
	if !declared || problem != "" {
		return "", false
	}
	return kind, true
}

// DeclaresPII reports whether the column's comment carries ColumnMarkerPII at
// all, valid or not. A masking policy treats an invalid declaration as
// personal data of kind PIIText rather than as no declaration: the author
// said the column is private, and only the kind is in doubt.
func (c Column) DeclaresPII() bool { return piiMarkerRE.MatchString(c.Comment) }

// PublicReason returns the reason a ColumnMarkerPublic declaration gives, and
// whether the column declares the marker at all. A declaration with no reason
// returns ("", true): it is declared, and CheckMarkers rejects it.
func (c Column) PublicReason() (reason string, declared bool) {
	return publicColumnReason(c.Comment)
}

// piiKind parses every ColumnMarkerPII declaration in comment: the kind they
// declare, whether there is one, and the sentence saying what is wrong with
// them ("" when nothing is).
func piiKind(comment string) (kind string, declared bool, problem string) {
	for _, m := range piiMarkerRE.FindAllStringSubmatchIndex(comment, -1) {
		k := PIIText
		if m[2] >= 0 {
			k = comment[m[2]:m[3]]
		}
		if !isPIIKind(k) {
			return "", true, fmt.Sprintf("%s=%s names no kind of personal data — write %s=<kind> with one of %s, or the bare %s for free text",
				ColumnMarkerPII, k, ColumnMarkerPII, strings.Join(PIIKinds, ", "), ColumnMarkerPII)
		}
		if declared && k != kind {
			return "", true, fmt.Sprintf("%s is declared twice, once as %s and once as %s — a column holds one kind; keep the one it holds",
				ColumnMarkerPII, kind, k)
		}
		kind, declared = k, true
	}
	return kind, declared, ""
}

func isPIIKind(k string) bool {
	for _, known := range PIIKinds {
		if k == known {
			return true
		}
	}
	return false
}

func publicColumnReason(comment string) (string, bool) {
	loc := publicColumnMarkerRE.FindStringIndex(comment)
	if loc == nil {
		return "", false
	}
	// The match's guards may consume a character on either side; the reason
	// starts right after the marker itself.
	start := loc[0] + strings.Index(comment[loc[0]:loc[1]], ColumnMarkerPublic)
	rest := comment[start+len(ColumnMarkerPublic):]
	// Another marker ends the reason; the separator (`—`, `-`, `:`) is not part of it.
	if i := strings.Index(rest, "forge:"); i >= 0 {
		rest = rest[:i]
	}
	rest = strings.TrimSpace(strings.TrimLeft(rest, " \t:;,.-–—="))
	for _, r := range rest {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return rest, true
		}
	}
	return "", true
}

// piiColumnProblems returns the sentences for a column comment's PII
// classification markers: a ColumnMarkerPII argument naming no kind, a
// ColumnMarkerPublic with no reason, and a column declared both public and
// private. It runs once per comment, not once per token.
func piiColumnProblems(column, comment string) []MarkerProblem {
	var out []MarkerProblem
	_, pii, problem := piiKind(comment)
	if problem != "" {
		out = append(out, MarkerProblem{Marker: ColumnMarkerPII, Problem: problem})
	}
	reason, public := publicColumnReason(comment)
	if public && reason == "" {
		out = append(out, MarkerProblem{Marker: ColumnMarkerPublic, Problem: fmt.Sprintf(
			"%s on a column needs a reason — `%s — <why %s holds no personal data>`; the reason is the review record of copying it unmasked",
			ColumnMarkerPublic, ColumnMarkerPublic, column)})
	}
	if public && pii {
		out = append(out, MarkerProblem{Marker: ColumnMarkerPublic, Problem: fmt.Sprintf(
			"%s and %s are both declared on %s — a column is personal data or it is not; keep the one that is true",
			ColumnMarkerPublic, ColumnMarkerPII, column)})
	}
	if public && secretMarkerRE.MatchString(comment) {
		out = append(out, MarkerProblem{Marker: ColumnMarkerPublic, Problem: fmt.Sprintf(
			"%s and %s are both declared on %s — a credential is never copied verbatim; drop %s",
			ColumnMarkerPublic, ColumnMarkerSecret, column, ColumnMarkerPublic)})
	}
	return out
}
