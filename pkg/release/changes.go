package release

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Forge Changes declared in the release. A project declares each change it
// can serve — its key, value type, variants and default — once, in
// changes.yaml at its root, and forge copies that declaration into every
// env's shape. The control plane decides WHO gets which variant (live,
// audited delivery state); the release decides what a change CAN be, so the
// platform refuses to launch or ramp a variant the env's current release does
// not declare. See pkg/changes for the evaluation model.

// The value types a change declares ([ShapeChange.Type]).
const (
	ChangeTypeBool   = "bool"
	ChangeTypeString = "string"
	ChangeTypeNumber = "number"
	// ChangeTypeJSON is any JSON value but null: an object, an array or a
	// scalar the app decodes itself.
	ChangeTypeJSON = "json"
)

// Bounds of a change declaration. A shape is stored per bundle and read per
// env, so a declaration stays small; a large configuration document belongs
// in the app, keyed by a string variant.
const (
	// MaxShapeChanges is the most changes one shape declares.
	MaxShapeChanges = 200
	// MaxChangeVariants is the most variants one change declares.
	MaxChangeVariants = 32
	// MaxChangeValueBytes bounds one variant's compacted JSON value.
	MaxChangeValueBytes = 8 << 10
	// MaxChangeDescription bounds a change's description, in bytes.
	MaxChangeDescription = 500
	// MaxChangePreviewURL bounds a change's preview URL template, in bytes.
	MaxChangePreviewURL = 2048
	// MaxChangePromptPath bounds a prompt file's path, in bytes.
	MaxChangePromptPath = 512
	// MaxChangePromptBytes bounds one prompt file. The file ships in the
	// app's code, never in the shape or the snapshot; the bound keeps a
	// prompt a prompt, not a data file.
	MaxChangePromptBytes = 1 << 20
)

// ChangePromptMember is the member of a prompt change's variant value that
// names its prompt file ([ShapeChange.Prompts]).
const ChangePromptMember = "prompt"

// ChangeVariantPlaceholder is where a variant's name goes in a change's
// preview URL ([ShapeChange.PreviewURL]). It is the only placeholder.
const ChangeVariantPlaceholder = "{variant}"

var (
	// changeKeyRE is a change key: the snapshot's and the control plane's
	// key rule (forge.changes/v1). It never holds the hash separator "|".
	changeKeyRE = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
	// changeVariantRE is a variant name.
	changeVariantRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// ShapeChange is one declared change (Shape.Changes, keyed by the change
// key): the variants it can take, which one is the default, and the type
// every variant's value has. It carries no delivery state — who gets which
// variant is the control plane's, and changes without a deploy.
//
// The values are the author's declared configuration, committed to the repo.
// They are never secrets, and only a change that is public ([ShapeChange.Public])
// is in the snapshot a browser reads.
type ShapeChange struct {
	// Type is the value type of every variant: one of the ChangeType*
	// values.
	Type string `json:"type"`
	// Default names the variant that applies when the change is off, and
	// to every caller its delivery does not select. It is one of Variants.
	Default string `json:"default"`
	// Variants maps each variant name to its JSON value, compacted.
	Variants map[string]json.RawMessage `json:"variants"`
	// Description says what the change is for, for a person reading a list.
	Description string `json:"description,omitempty"`
	// PreviewURL is where the change's variants render, for a person
	// comparing them: an absolute http(s) URL holding
	// [ChangeVariantPlaceholder], which each variant's name replaces, URL
	// escaped ([ChangePreviewURLFor]). The console links every variant to
	// its page. Optional: a change with no page to show (a backend change)
	// leaves it out, and no link is shown. Checked by
	// [CheckChangePreviewURL]. It is [BundleFeatureChangePreviewURL].
	PreviewURL string `json:"preview_url,omitempty"`
	// Prompts is set on a prompt change (changes.yaml `prompts: true`,
	// docs/proposals/llm-agent-observability.md §7): a json change whose
	// every variant value is an object naming a prompt file in its
	// [ChangePromptMember] member. A variant value is capped at
	// [MaxChangeValueBytes] and a real system prompt is larger, so the
	// variant NAMES a file the release carries rather than holding it, and
	// this map, keyed by variant, content-addresses each file: the control
	// plane can then show which prompt an arm serves and refuse a variant
	// the deployed release does not carry, exactly as for Variants. The
	// files' text is never in the shape. It is [BundleFeatureChangePrompts].
	Prompts map[string]ShapeChangePrompt `json:"prompts,omitempty"`
	// Public says whether the change is in the snapshot a browser reads
	// (changes.yaml `public`), where its key, variants, values and audience
	// are readable by anyone who can open the site. False keeps it to
	// backends. ABSENT MEANS PUBLIC: every release recorded before the
	// field, and a version 1 changes.yaml that does not say, so a control
	// plane that starts filtering takes nothing away from them. It is
	// [BundleFeatureChangePublic].
	Public *bool `json:"public,omitempty"`
}

// IsPublic reports whether the change is in the snapshot a browser reads:
// every change but one declared private.
func (c ShapeChange) IsPublic() bool { return c.Public == nil || *c.Public }

// CheckPrivateChanges refuses publication unless the reader both decodes and
// filters private changes. Call before recording or deploying, before LimitShape
// can strip the privacy declaration. Legacy unmarked changes and the nil reader
// (forge's local ledger) always pass.
func (r *BundleReader) CheckPrivateChanges(s Shape) error {
	if r.Supports(BundleFeatureChangePublic) && r.Supports(CapabilityFiltersPrivateChanges) {
		return nil
	}
	var private []string
	for key, c := range s.Changes {
		if !c.IsPublic() {
			private = append(private, key)
		}
	}
	if len(private) == 0 {
		return nil
	}
	slices.Sort(private)
	return fmt.Errorf("this env declares private changes (%s), but this control plane does not advertise %q and %q; upgrade the control plane before publishing private changes", strings.Join(private, ", "), BundleFeatureChangePublic, CapabilityFiltersPrivateChanges)
}

// PrivateChangesWarning is what a deploy of env prints when s declares private
// changes and this reader would publish them all the same: one that does not
// decode the field ([BundleFeatureChangePublic]) is sent the changes without
// it, and one that does not advertise [CapabilityFiltersPrivateChanges] does
// not act on it. "" when there is nothing to say.
// Deprecated: producers must use CheckPrivateChanges to refuse publication.
func (r *BundleReader) PrivateChangesWarning(env string, s Shape) string {
	if r.Supports(BundleFeatureChangePublic) && r.Supports(CapabilityFiltersPrivateChanges) {
		return ""
	}
	var private []string
	for key, c := range s.Changes {
		if !c.IsPublic() {
			private = append(private, key)
		}
	}
	if len(private) == 0 {
		return ""
	}
	slices.Sort(private)
	return fmt.Sprintf("env %s declares private changes (%s), and this control plane does not keep them out of the browser snapshot yet "+
		"(it does not advertise %q): a static site of this env still serves their variants, values and audience at "+
		"/_forge/changes.json. Upgrade the control plane, or keep sensitive values out of them until it is",
		env, strings.Join(private, ", "), CapabilityFiltersPrivateChanges)
}

// ShapeChangePrompt is one variant's prompt file, content-addressed.
type ShapeChangePrompt struct {
	// Path is the file's path in the repository the change is declared in,
	// relative and slash-separated (prompts/support/v4.md): the same string
	// the variant's value names. Checked by [CheckChangePromptPath].
	Path string `json:"path"`
	// SHA256 is the lowercase hex sha256 of the file's bytes.
	SHA256 string `json:"sha256"`
	// Bytes is the file's size.
	Bytes int64 `json:"bytes"`
}

var sha256HexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// CheckChangePromptPath reports why p is not a valid prompt file path, or
// nil when it is: 1 to [MaxChangePromptPath] bytes of UTF-8, relative,
// slash-separated and clean (no "." or ".." element, no doubled or trailing
// slash), so it names a file inside the repository and nothing else. An
// error reads after "prompt file", like [CheckChangeValue]'s after the
// variant.
func CheckChangePromptPath(p string) error {
	switch {
	case p == "":
		return fmt.Errorf("is empty")
	case len(p) > MaxChangePromptPath:
		return fmt.Errorf("is %d bytes (at most %d)", len(p), MaxChangePromptPath)
	case !utf8.ValidString(p):
		return fmt.Errorf("is not valid UTF-8")
	case strings.Contains(p, "\\"):
		return fmt.Errorf("%q has a backslash: write it with forward slashes", p)
	case strings.HasPrefix(p, "/"):
		return fmt.Errorf("%q is absolute: name it relative to the repository root", p)
	}
	for _, el := range strings.Split(p, "/") {
		if el == "" || el == "." || el == ".." {
			return fmt.Errorf("%q is not a clean path inside the repository (no empty, \".\" or \"..\" element)", p)
		}
	}
	return nil
}

// ChangePromptPath is the prompt file a prompt change's variant value
// names: its [ChangePromptMember] member, when value is a JSON object with
// that member as a string.
func ChangePromptPath(value json.RawMessage) (string, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(value, &obj) != nil {
		return "", false
	}
	var p string
	if raw, ok := obj[ChangePromptMember]; !ok || json.Unmarshal(raw, &p) != nil {
		return "", false
	}
	return p, true
}

// ValidChangeKey reports whether key is a valid change key:
// ^[a-z][a-z0-9_.-]{0,63}$.
func ValidChangeKey(key string) bool { return changeKeyRE.MatchString(key) }

// ValidChangeVariant reports whether name is a valid variant name:
// ^[a-z][a-z0-9_-]{0,31}$.
func ValidChangeVariant(name string) bool { return changeVariantRE.MatchString(name) }

// ValidChangeType reports whether typ is one of the ChangeType* values.
func ValidChangeType(typ string) bool {
	switch typ {
	case ChangeTypeBool, ChangeTypeString, ChangeTypeNumber, ChangeTypeJSON:
		return true
	}
	return false
}

// CheckChangeValue reports why value is not a valid variant value of a
// change of type typ, or nil when it is: well-formed JSON, never null, at
// most [MaxChangeValueBytes] compacted, and of the declared type — a finite
// number for "number".
func CheckChangeValue(typ string, value json.RawMessage) error {
	var buf bytes.Buffer
	if err := json.Compact(&buf, value); err != nil {
		return fmt.Errorf("is not valid JSON: %v", err)
	}
	if buf.Len() > MaxChangeValueBytes {
		return fmt.Errorf("is %d bytes of JSON (at most %d)", buf.Len(), MaxChangeValueBytes)
	}
	compact := buf.Bytes()
	if string(compact) == "null" {
		return fmt.Errorf("is null (a variant needs a value)")
	}
	switch typ {
	case ChangeTypeBool:
		if string(compact) != "true" && string(compact) != "false" {
			return fmt.Errorf("is %s, not a bool", compact)
		}
	case ChangeTypeString:
		var s string
		if json.Unmarshal(compact, &s) != nil {
			return fmt.Errorf("is %s, not a string", compact)
		}
	case ChangeTypeNumber:
		var n json.Number
		if compact[0] == '"' || json.Unmarshal(compact, &n) != nil {
			return fmt.Errorf("is %s, not a number", compact)
		}
		f, err := strconv.ParseFloat(n.String(), 64)
		if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
			return fmt.Errorf("is %s, not a finite 64-bit number", compact)
		}
	case ChangeTypeJSON:
	default:
		return fmt.Errorf("has an unknown type %q", typ)
	}
	return nil
}

// validate checks one declared change, keyed key.
func (c ShapeChange) validate(key string) error {
	if !ValidChangeKey(key) {
		return fmt.Errorf("%w: shape change key %q (expected %s)", ErrInvalid, key, changeKeyRE)
	}
	if !ValidChangeType(c.Type) {
		return fmt.Errorf("%w: shape change %q type %q (expected bool, string, number or json)", ErrInvalid, key, c.Type)
	}
	if len(c.Variants) == 0 || len(c.Variants) > MaxChangeVariants {
		return fmt.Errorf("%w: shape change %q declares %d variants (expected 1..%d)", ErrInvalid, key, len(c.Variants), MaxChangeVariants)
	}
	for name, value := range c.Variants {
		if !ValidChangeVariant(name) {
			return fmt.Errorf("%w: shape change %q variant name %q (expected %s)", ErrInvalid, key, name, changeVariantRE)
		}
		if err := CheckChangeValue(c.Type, value); err != nil {
			return fmt.Errorf("%w: shape change %q variant %q %v", ErrInvalid, key, name, err)
		}
	}
	if _, ok := c.Variants[c.Default]; !ok {
		return fmt.Errorf("%w: shape change %q default %q is not one of its variants", ErrInvalid, key, c.Default)
	}
	if len(c.Description) > MaxChangeDescription || !utf8.ValidString(c.Description) {
		return fmt.Errorf("%w: shape change %q description is not UTF-8 of at most %d bytes", ErrInvalid, key, MaxChangeDescription)
	}
	if c.PreviewURL != "" {
		if err := CheckChangePreviewURL(c.PreviewURL); err != nil {
			return fmt.Errorf("%w: shape change %q preview_url %v", ErrInvalid, key, err)
		}
	}
	return c.validatePrompts(key)
}

// validatePrompts checks a prompt change's files: a json change, one file
// per variant, each the file its variant's value names.
func (c ShapeChange) validatePrompts(key string) error {
	if c.Prompts == nil {
		return nil
	}
	if c.Type != ChangeTypeJSON {
		return fmt.Errorf("%w: shape change %q has prompts but type %q (a prompt change is json)", ErrInvalid, key, c.Type)
	}
	if len(c.Prompts) != len(c.Variants) {
		return fmt.Errorf("%w: shape change %q has %d prompt files for %d variants", ErrInvalid, key, len(c.Prompts), len(c.Variants))
	}
	for name, p := range c.Prompts {
		value, ok := c.Variants[name]
		if !ok {
			return fmt.Errorf("%w: shape change %q prompt for %q, which is not one of its variants", ErrInvalid, key, name)
		}
		if err := CheckChangePromptPath(p.Path); err != nil {
			return fmt.Errorf("%w: shape change %q variant %q prompt file %v", ErrInvalid, key, name, err)
		}
		if named, _ := ChangePromptPath(value); named != p.Path {
			return fmt.Errorf("%w: shape change %q variant %q names prompt %q, its prompt file is %q", ErrInvalid, key, name, named, p.Path)
		}
		if !sha256HexRE.MatchString(p.SHA256) {
			return fmt.Errorf("%w: shape change %q variant %q prompt sha256 %q (expected 64 lowercase hex)", ErrInvalid, key, name, p.SHA256)
		}
		if p.Bytes < 0 || p.Bytes > MaxChangePromptBytes {
			return fmt.Errorf("%w: shape change %q variant %q prompt file is %d bytes (at most %d)", ErrInvalid, key, name, p.Bytes, MaxChangePromptBytes)
		}
	}
	return nil
}

// ChangePreviewURLFor is the page variant renders on: template (a
// [ShapeChange.PreviewURL]) with every [ChangeVariantPlaceholder] replaced
// by variant, escaped as a URL component (what JavaScript's
// encodeURIComponent writes), so it is one path segment or query value
// wherever the placeholder sits. A valid variant name escapes to itself.
func ChangePreviewURLFor(template, variant string) string {
	escaped := strings.ReplaceAll(url.QueryEscape(variant), "+", "%20")
	return strings.ReplaceAll(template, ChangeVariantPlaceholder, escaped)
}

// CheckChangePreviewURL reports why u is not a valid preview URL template
// ([ShapeChange.PreviewURL]), or nil when it is: valid UTF-8 of 1 to
// [MaxChangePreviewURL] bytes, holding [ChangeVariantPlaceholder] at least
// once and no other brace, and, with a variant's name in place, an absolute
// http or https URL with a host and no user info (every member of the org
// is shown it, so it never carries a credential). An error reads after
// "preview_url", like [CheckChangeValue]'s after the variant.
func CheckChangePreviewURL(u string) error {
	switch {
	case u == "":
		return fmt.Errorf("is empty (a change with no page to show leaves preview_url out)")
	case !utf8.ValidString(u):
		return fmt.Errorf("is not valid UTF-8")
	case len(u) > MaxChangePreviewURL:
		return fmt.Errorf("is %d bytes (at most %d)", len(u), MaxChangePreviewURL)
	case !strings.Contains(u, ChangeVariantPlaceholder):
		return fmt.Errorf("must contain %s, where each variant's name goes (e.g. https://example.com/?hero=%s); "+
			"a change with no page to show (a backend change) leaves preview_url out", ChangeVariantPlaceholder, ChangeVariantPlaceholder)
	}
	rest := strings.ReplaceAll(u, ChangeVariantPlaceholder, "")
	if i := strings.IndexAny(rest, "{}"); i >= 0 {
		if j := strings.IndexByte(rest[i:], '}'); rest[i] == '{' && j > 0 {
			return fmt.Errorf("has the placeholder %q, and only %s is replaced (write a literal brace as %%7B or %%7D)", rest[i:i+j+1], ChangeVariantPlaceholder)
		}
		return fmt.Errorf("has a stray %q, and only %s is replaced (write a literal brace as %%7B or %%7D)", rest[i:i+1], ChangeVariantPlaceholder)
	}
	parsed, err := url.Parse(ChangePreviewURLFor(u, "control"))
	if err != nil {
		var uerr *url.Error
		if errors.As(err, &uerr) {
			err = uerr.Err
		}
		return fmt.Errorf("is not a URL: %v", err)
	}
	switch {
	case parsed.Scheme != "http" && parsed.Scheme != "https":
		return fmt.Errorf("must be an absolute http or https URL, like https://example.com/?hero=%s", ChangeVariantPlaceholder)
	case parsed.Host == "":
		return fmt.Errorf("has no host (an absolute URL is https://<host>/...)")
	case parsed.User != nil:
		return fmt.Errorf("carries user info (a user@ or user:password@ before the host); every member of the org is shown it, so remove it")
	}
	return nil
}

func validateShapeChanges(cs map[string]ShapeChange) error {
	if len(cs) > MaxShapeChanges {
		return fmt.Errorf("%w: shape declares %d changes (at most %d)", ErrInvalid, len(cs), MaxShapeChanges)
	}
	for key, c := range cs {
		if err := c.validate(key); err != nil {
			return err
		}
	}
	return nil
}

// canonicalShapeChanges copies cs with every value compacted. Nil for none,
// so a shape that declares no change carries no key.
func canonicalShapeChanges(cs map[string]ShapeChange) map[string]ShapeChange {
	if len(cs) == 0 {
		return nil
	}
	out := make(map[string]ShapeChange, len(cs))
	for key, c := range cs {
		vs := make(map[string]json.RawMessage, len(c.Variants))
		for name, v := range c.Variants {
			var buf bytes.Buffer
			if json.Compact(&buf, v) == nil {
				v = buf.Bytes()
			}
			vs[name] = bytes.Clone(v)
		}
		c.Variants = vs
		out[key] = c
	}
	return out
}
