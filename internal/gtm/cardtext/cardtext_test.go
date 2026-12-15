// Copyright (c) 2026 Reliant Labs

package cardtext_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/reliant-labs/reliant/internal/gtm/cardtext"
)

// Invisible, filler and control characters (but tab) are shown as their
// escapes, so none can reorder or hide the text around it.
func TestEscapeInvisible(t *testing.T) {
	for in, want := range map[string]string{
		"plain text":             "plain text",
		"tab\tstays":             "tab\tstays",
		"Pay \u202Eevil\u202C":   `Pay \u202Eevil\u202C`,
		"zero\u200bwidth":        `zero\u200Bwidth`,
		"tag\U000E0041":          `tag\U000E0041`,
		"bell\a\u2028sep":        `bell\u0007\u2028sep`,
		"fill\u3164\u2800\uFE0F": `fill\u3164\u2800\uFE0F`,
	} {
		assert.Equal(t, want, cardtext.EscapeInvisible(in), "%q", in)
	}
}

func TestHasVisibleText(t *testing.T) {
	for _, s := range []string{"", " \t ", "\u3164", " \u2800 \u2800", "\u115F\u1160", "\u034F", "\uFFA0", "\u3000\u3164", "\uFE0F", "\u200b"} {
		assert.False(t, cardtext.HasVisibleText(s), "%q", s)
	}
	for _, s := range []string{"x", "\u3164 Launch", "l'été"} {
		assert.True(t, cardtext.HasVisibleText(s), "%q", s)
	}
}

func TestHasHidden(t *testing.T) {
	for _, s := range []string{"a\nb", "a\x00", "a\u202eb", "a\u200bb", "\ufeffa", "a\u2028b"} {
		assert.True(t, cardtext.HasHidden(s), "%q", s)
	}
	for _, s := range []string{"Launch week", `l'été: "v2"`, "\u3164 Launch"} {
		assert.False(t, cardtext.HasHidden(s), "%q", s)
	}
}

// Every body line, blank ones too, is behind the marker, so no body line
// reads as a row or as the technical-details heading.
func TestBodyLines(t *testing.T) {
	assert.Equal(t, []string{
		"│ To: everyone@example.com",
		"│",
		"│ Technical details",
		`│ evil\u202E`,
	}, cardtext.BodyLines("To: everyone@example.com  \r\n\t\nTechnical details\nevil\u202E"))
}

func TestOneLineAndClip(t *testing.T) {
	assert.Equal(t, `Founder newsletter\u202E`, cardtext.OneLine("Founder\n newsletter\u202e", 120))
	assert.Equal(t, "a b…", cardtext.OneLine("a  b\tc d", 3))
	assert.Equal(t, "ééé…", cardtext.Clip(strings.Repeat("é", 5), 3), "bounded in runes, not bytes")
	assert.Equal(t, "short", cardtext.Clip("short", 5))
}
