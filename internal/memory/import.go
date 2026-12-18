// Copyright (c) 2026 Reliant Labs

package memory

import (
	"context"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/reliant-labs/forge/pkg/svcerr"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/store"
)

// FileOrigin is which memory directory an imported file was read from.
type FileOrigin string

// The memory directories a machine reports.
const (
	// FileOriginProject is <project>/.claude/memory: facts learned in that
	// project.
	FileOriginProject FileOrigin = "project"
	// FileOriginHome is ~/.claude/memory: the machine user's own, of no one
	// project, so never filed as a project's.
	FileOriginHome FileOrigin = "home"
)

// ImportFile is one agent-written memory file (.claude/memory/<name>.md):
// YAML frontmatter with a type (user, feedback, project or reference) and a
// description, then the fact.
type ImportFile struct {
	// Path is the file's absolute path on the machine that read it.
	// Together with MachineID it identifies the fact's file source.
	Path    string
	Content string
	Origin  FileOrigin
}

// ImportRequest imports the memory files a machine's config snapshot
// carried (MEMORY_DESIGN.md §6.1, the importer).
type ImportRequest struct {
	// ActorUserID is the person whose machine read the files: the author of
	// every fact imported.
	ActorUserID string
	// MachineID identifies the source machine independently of its file paths.
	// Empty retains the legacy identity for callers predating machine scoping.
	MachineID string
	// ProjectID is the project whose snapshot carried them.
	ProjectID string
	Files     []ImportFile
}

// ImportResult counts what an import did, file by file.
type ImportResult struct {
	// Imported is new facts; Superseded is files whose edit replaced the
	// fact imported from them; Unchanged is files already known as
	// written. Skipped is files that are not a memory (no type, the
	// MEMORY.md index, a duplicate path), could not be written, or were not
	// read because the person turned memory, or its learning, off.
	Imported, Superseded, Unchanged, Skipped int
}

// LegacyRefFile is the legacy_ref prefix of a fact imported from a file.
const LegacyRefFile = "file:"

// fileMemoryIndex is the index file beside the memories, which only lists
// them (§6.1: it duplicates the files, so it is not imported).
const fileMemoryIndex = "MEMORY.md"

// ImportFiles imports agent-written memory files as facts (author import,
// source import_file, namespace general), one per file, keyed by its path:
// re-importing an unchanged file is a no-op, an edited one supersedes the
// fact imported before. The frontmatter type picks the fact (§6.1):
//
//	user      → personal preference
//	feedback  → personal feedback
//	project   → project fact   (personal, from ~/.claude/memory)
//	reference → project pointer (personal, from ~/.claude/memory)
//
// A project fact the person may read but not change is filed as theirs
// alone instead. Imported facts are live and expire like an agent's
// (AgentFactTTL): they were the person's own agents' writes. Nothing is
// written for a person who turned memory or its learning off, and a request
// with no files reads nothing at all.
func (s *service) ImportFiles(ctx context.Context, req ImportRequest) (*ImportResult, error) {
	out := &ImportResult{}
	if len(req.Files) == 0 {
		return out, nil
	}
	if s.deps.DB == nil {
		return nil, ErrUnavailable
	}
	actor := trimmed(req.ActorUserID)
	if actor == "" {
		return nil, svcerr.InvalidArgument("actor_user_id is required")
	}
	st, err := s.userSettings(ctx, actor)
	if err != nil {
		return nil, err
	}
	if st.Mode != ModeOn {
		out.Skipped = len(req.Files)
		return out, nil
	}
	scope, err := s.ScopeFor(ctx, ScopeRequest{ActorUserID: actor, ProjectID: req.ProjectID, Namespaces: []string{NamespaceGeneral}})
	if err != nil {
		return nil, err
	}
	if scope.Empty() {
		out.Skipped = len(req.Files)
		return out, nil
	}
	seen := map[string]bool{}
	for _, f := range req.Files {
		fact, ok := parseFileMemory(f)
		if machine := trimmed(req.MachineID); machine != "" {
			fact.ref = LegacyRefFile + "//" + url.PathEscape(machine) + "/" + url.PathEscape(trimmed(f.Path))
		}
		if !ok || seen[fact.ref] {
			out.Skipped++
			continue
		}
		seen[fact.ref] = true
		outcome, err := s.importFact(ctx, scope, actor, req.ProjectID, fact)
		if err != nil {
			if s.deps.Logger != nil {
				s.deps.Logger.WarnContext(ctx, "memory: could not import a memory file", "path", f.Path, "error", err)
			}
			out.Skipped++
			continue
		}
		switch outcome {
		case store.MemoryImportInserted:
			out.Imported++
		case store.MemoryImportSuperseded:
			out.Superseded++
		default:
			out.Unchanged++
		}
	}
	return out, nil
}

// fileFact is one memory file, mapped.
type fileFact struct {
	ref           string
	origin        FileOrigin
	scope         Scope
	kind          Kind
	subject, body string
}

func (s *service) importFact(ctx context.Context, scope ReadScope, actor, projectID string, f fileFact) (store.MemoryImportOutcome, error) {
	in := writeInput{actor: actor, projectID: projectID, scope: f.scope, namespace: NamespaceGeneral, kind: f.kind,
		subject: f.subject, body: f.body, source: SourceImportFile}
	w, err := s.newWrite(ctx, scope, in)
	if f.scope == ScopeProject && svcerr.IsPermissionDenied(err) {
		// Readable but not the person's to change: still their agents'
		// learning, so it is theirs alone.
		in.scope = ScopeUser
		w, err = s.newWrite(ctx, scope, in)
	}
	if err != nil {
		return 0, err
	}
	if f.origin == FileOriginHome {
		// Read from no project, so learned in no org: it travels with the
		// person, personal everywhere.
		w.Item.OrgID = nil
	}
	ref := f.ref
	w.Item.LegacyRef = &ref
	w.Source = s.sourceRow(SourceImportFile, "", "", "", "", "")
	_, outcome, err := store.ImportMemoryItem(ctx, s.deps.DB, scope.WithNamespaces(nil, true), w)
	return outcome, classify(err)
}

// fileFrontmatter is the frontmatter of a memory file. The type is under
// metadata (the current convention) or at the top level (the earlier one).
type fileFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Type        string `yaml:"type"`
	Metadata    struct {
		Type string `yaml:"type"`
	} `yaml:"metadata"`
}

// parseFileMemory maps one file to the fact it holds; false for anything
// that is not a typed memory file.
func parseFileMemory(f ImportFile) (fileFact, bool) {
	p := trimmed(f.Path)
	name := path.Base(strings.ReplaceAll(p, `\`, "/"))
	if p == "" || strings.EqualFold(name, fileMemoryIndex) || !strings.EqualFold(path.Ext(name), ".md") {
		return fileFact{}, false
	}
	if f.Origin != FileOriginProject && f.Origin != FileOriginHome {
		return fileFact{}, false
	}
	front, body, ok := splitFrontmatter(f.Content)
	if !ok {
		return fileFact{}, false
	}
	var fm fileFrontmatter
	if err := yaml.Unmarshal([]byte(front), &fm); err != nil {
		return fileFact{}, false
	}
	typ := strings.ToLower(trimmed(fm.Metadata.Type))
	if typ == "" {
		typ = strings.ToLower(trimmed(fm.Type))
	}
	out := fileFact{ref: LegacyRefFile + p, origin: f.Origin}
	switch typ {
	case "user":
		out.scope, out.kind = ScopeUser, KindPreference
	case "feedback":
		out.scope, out.kind = ScopeUser, KindFeedback
	case "project":
		out.scope, out.kind = ScopeProject, KindFact
	case "reference":
		out.scope, out.kind = ScopeProject, KindPointer
	default:
		return fileFact{}, false
	}
	if f.Origin == FileOriginHome {
		out.scope = ScopeUser
	}
	subject := oneLine(fm.Description)
	if subject == "" {
		subject = oneLine(fm.Name)
	}
	if subject == "" {
		subject = strings.TrimSuffix(name, path.Ext(name))
	}
	out.subject = clipImportedText(subject, MaxSubjectLen)
	out.body = clipImportedText(trimmed(body), MaxBodyLen)
	if out.body == "" {
		out.body = out.subject
	}
	return out, out.subject != ""
}

// splitFrontmatter splits "---\n<yaml>\n---\n<body>"; false without one.
func splitFrontmatter(content string) (front, body string, ok bool) {
	content = strings.TrimPrefix(content, "\ufeff")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	rest, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		return "", "", false
	}
	if strings.HasPrefix(rest, "---\n") || rest == "---" {
		return "", strings.TrimPrefix(rest, "---"), true
	}
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return "", "", false
	}
	after := rest[end+len("\n---"):]
	if after != "" && after[0] != '\n' {
		return "", "", false
	}
	return rest[:end], after, true
}

// oneLine collapses whitespace runs, newlines included, to one space.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// clipImportedText cuts s to at most n bytes on a rune boundary.
func clipImportedText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for len(s) > 0 && !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return strings.TrimSpace(s)
}
