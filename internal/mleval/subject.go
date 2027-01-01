package mleval

import (
	"fmt"
	"strings"
)

// SubjectKind is what an eval run evaluated (docs/proposals/llm-agent-
// observability.md §6.4, decision 10): the ML spec's model, widened to an
// LLM app's release and a Change variant.
type SubjectKind string

// The subject kinds.
const (
	// SubjectModel is a model (by digest, else by name): the ML case.
	SubjectModel SubjectKind = "model"
	// SubjectRelease is an app's release: its code at a digest.
	SubjectRelease SubjectKind = "release"
	// SubjectChangeVariant is one variant of a Change (a prompt), usually
	// evaluated on a release that carries it.
	SubjectChangeVariant SubjectKind = "change_variant"
)

// Subject names what one results file evaluated. Only the fields its kind
// uses are set; Release and ReleaseDigest may accompany a Change variant
// (the release that carried the variant's prompt file).
type Subject struct {
	Kind          SubjectKind `json:"kind"`
	ID            string      `json:"id"`
	Model         string      `json:"model,omitempty"`
	ModelDigest   string      `json:"model_digest,omitempty"`
	Release       string      `json:"release,omitempty"`
	ReleaseDigest string      `json:"release_digest,omitempty"`
	ChangeKey     string      `json:"change_key,omitempty"`
	ChangeVariant string      `json:"change_variant,omitempty"`
}

// Subject is the subject the header names: a Change variant when it names
// one, else a release when it names one, else the model. ID is the
// subject's stable name: key=variant, the release version (else its
// digest), the model digest (else its name). Nil when the header names
// nothing at all.
func (h Header) Subject() *Subject {
	s := &Subject{Model: h.Model, ModelDigest: h.ModelDigest, Release: h.Release, ReleaseDigest: h.ReleaseDigest,
		ChangeKey: h.ChangeKey, ChangeVariant: h.ChangeVariant}
	switch {
	case h.ChangeKey != "":
		s.Kind, s.ID = SubjectChangeVariant, h.ChangeKey+"="+h.ChangeVariant
	case h.Release != "" || h.ReleaseDigest != "":
		s.Kind, s.ID = SubjectRelease, firstNonEmpty(h.Release, h.ReleaseDigest)
	case h.ModelDigest != "" || h.Model != "":
		s.Kind, s.ID = SubjectModel, firstNonEmpty(h.ModelDigest, h.Model)
	default:
		return nil
	}
	return s
}

// ParseChange reads a `key=variant` Change reference.
func ParseChange(ref string) (key, variant string, err error) {
	key, variant, ok := strings.Cut(ref, "=")
	key, variant = strings.TrimSpace(key), strings.TrimSpace(variant)
	if !ok || key == "" || variant == "" {
		return "", "", fmt.Errorf("change %q: want <change key>=<variant>, e.g. support-system-prompt=v4", ref)
	}
	return key, variant, nil
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}
