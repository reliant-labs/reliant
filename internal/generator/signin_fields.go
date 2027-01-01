package generator

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/atomicfile"
	"github.com/reliant-labs/forge/internal/configproto"
	"github.com/reliant-labs/forge/internal/templates"
)

const (
	signInBlockStart   = "  // ── OIDC browser sign-in"
	signInBlockEnd     = "  // ── Roles and key fallback"
	signInNotDeclared  = "  // ── Browser sign-in: not declared"
	signInFieldPattern = `(?m)^\s*(?:[\w.]+\s+)(\w+)\s*=\s*(\d+)\s*\[`
)

// SignInFieldsStatus is what ScaffoldSignInConfigFields did.
type SignInFieldsStatus int

const (
	// SignInFieldsWritten means the root config proto now declares the fields.
	SignInFieldsWritten SignInFieldsStatus = iota
	// SignInFieldsPresent means there was nothing to do: the config already declares them.
	SignInFieldsPresent
	// SignInFieldsNoAnchor means the config proto is not the scaffolded shape
	// (or one of the fields' names or numbers is taken), so forge cannot place
	// the fields without guessing.
	SignInFieldsNoAnchor
)

// SignInConfigFieldsBlock is the config.proto.tmpl section that declares the
// login broker's fields, rendered for module: from the "OIDC browser sign-in"
// heading up to (not including) the "Roles and key fallback" heading.
func SignInConfigFieldsBlock(layout configproto.Layout, module string) (string, error) {
	full, err := templates.ProjectTemplates().Render("config.proto.tmpl", layout.TemplateData(module))
	if err != nil {
		return "", fmt.Errorf("render config.proto.tmpl: %w", err)
	}
	s := string(full)
	start := strings.Index(s, signInBlockStart)
	end := strings.Index(s, signInBlockEnd)
	if start < 0 || end < start {
		return "", fmt.Errorf("config.proto.tmpl has no sign-in section between %q and %q", signInBlockStart, signInBlockEnd)
	}
	return s[start:end], nil
}

// ScaffoldSignInConfigFields declares the login broker's config fields in the
// project's root config proto, exactly as `forge project new` does for a
// project with a frontend, so the next `forge generate` births the broker
// (internal/app/login_broker.go). A project born without them (no frontend,
// forge.yaml's sign-in untouched) grows them when a mobile frontend arrives.
//
// It only ever inserts: the heading `forge project new` left where they go is
// replaced by them, or they are placed before the "Roles and key fallback"
// heading. A config that already declares a field of the block, or one of its
// field numbers, is left unchanged (SignInFieldsNoAnchor) rather than guessed
// at.
func ScaffoldSignInConfigFields(projectDir, module string) (SignInFieldsStatus, error) {
	layout := configproto.ForProject(projectDir)
	path := filepath.Join(projectDir, filepath.FromSlash(layout.RootPath()))
	raw, err := os.ReadFile(path)
	if err != nil {
		return SignInFieldsNoAnchor, nil
	}
	cur := string(raw)
	block, err := SignInConfigFieldsBlock(layout, module)
	if err != nil {
		return SignInFieldsNoAnchor, err
	}
	fieldRE := regexp.MustCompile(signInFieldPattern)
	var names, numbers []string
	for _, m := range fieldRE.FindAllStringSubmatch(block, -1) {
		names, numbers = append(names, m[1]), append(numbers, m[2])
	}
	taken := 0
	for i := range names {
		nameRE := regexp.MustCompile(`\b` + names[i] + `\s*=\s*\d+`)
		if nameRE.MatchString(cur) {
			taken++
		}
	}
	if taken == len(names) {
		return SignInFieldsPresent, nil
	}
	if taken > 0 {
		return SignInFieldsNoAnchor, nil
	}
	for _, n := range numbers {
		if regexp.MustCompile(`=\s*` + n + `\s*\[`).MatchString(cur) {
			return SignInFieldsNoAnchor, nil
		}
	}
	end := strings.Index(cur, signInBlockEnd)
	if end < 0 {
		return SignInFieldsNoAnchor, nil
	}
	start := end
	if i := strings.Index(cur, signInNotDeclared); i >= 0 && i < end {
		start = i
	}
	out := cur[:start] + block + cur[end:]
	if err := atomicfile.WriteFile(path, []byte(out), 0o644); err != nil {
		return SignInFieldsNoAnchor, fmt.Errorf("write %s: %w", layout.RootPath(), err)
	}
	return SignInFieldsWritten, nil
}
