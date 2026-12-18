// Copyright (c) 2026 Reliant Labs

package memory

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/reliant-labs/reliant/internal/store"
)

// Episodes (L3) are one digest per thread: what it set out to do, how it
// ended, what it touched and what it left open, with the chat and thread ids
// that open it. Only the daily brief's consolidation step writes them
// (PrepareConsolidation offers each thread with an EpisodeCandidate, the
// brief's model step digests it, ApplyConsolidation stores the digest), so an
// episode costs the owner's own model call and never a Reliant job. An
// episode is exactly as visible as its chat: Recall asks authz about the chat
// of every one it returns.

// Episode limits.
const (
	// MinUserMessagesForEpisode is the least owner messages a thread needs
	// to be digested. A thread with fewer than MinUserMessagesToLearn is
	// offered EpisodeOnly, and only when it touched something or was
	// compacted: a two-line chat that changed nothing is not worth a model
	// call.
	MinUserMessagesForEpisode = 1
	// MaxEpisodeRefs caps an episode's refs; maxTouchedCalls and
	// maxTouchedPRs cap what a thread's tool calls contribute.
	MaxEpisodeRefs  = 50
	maxTouchedCalls = 400
	maxTouchedPRs   = 20
	// MaxEpisodeGoalLen and MaxEpisodeOpenEnds bound the digest's goal and
	// open ends (memory_episodes' CHECKs); maxOpenEndLen bounds each.
	MaxEpisodeGoalLen  = 500
	MaxEpisodeOpenEnds = 10
	maxOpenEndLen      = 300
	maxRefLen          = 500
)

// The kinds of an episode's refs.
const (
	RefFile   = "file"
	RefPR     = "pr"
	RefDeploy = "deploy"
	RefIssue  = "issue"
	RefURL    = "url"
	RefOther  = "other"
)

// EpisodeRef is one thing a thread touched.
type EpisodeRef struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// EpisodeCandidate is what PrepareConsolidation already knows about a
// thread's episode before the model step reads it.
type EpisodeCandidate struct {
	// Refs are what the thread and its sub-agents touched, read from their
	// tool calls: the files they wrote, the pull requests they named, the
	// environments they deployed. ApplyConsolidation reads them again as of
	// the batch's cut and stores them ahead of any the model adds.
	Refs []EpisodeRef `json:"refs"`
	// Compacted is true when Input starts from the thread's compaction
	// summary: the digest reuses it rather than the whole transcript.
	Compacted bool `json:"compacted"`
	// StartedAt and EndedAt bound the thread up to the cut.
	StartedAt time.Time `json:"started_at"`
	EndedAt   time.Time `json:"ended_at"`
}

// The tools whose calls an episode's refs are read from (internal/llm/tools'
// names; memory cannot import that package): the file writers by their path
// fields, and shell by the deploys its commands ran.
var (
	fileTools = map[string][]string{
		"edit": {"file_path"}, "write": {"file_path"}, "edit_lines": {"file_path"}, "find_replace": {"file_path"},
		"move_code": {"source_file", "target_file"},
	}
	shellTool    = "shell"
	touchedTools = []string{"edit", "write", "edit_lines", "find_replace", "move_code", "shell"}
)

var (
	// deployCommand is a forge deploy and its environment.
	deployCommand = regexp.MustCompile(`(?:^|[\s;&|(])(?:reliant\s+)?forge\s+env\s+deploy\s+([A-Za-z0-9][A-Za-z0-9_.-]*)`)
	prURL         = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/pull/[0-9]+$`)
	issueURL      = regexp.MustCompile(`^https://github\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/issues/[0-9]+$`)
)

// threadTouches is what a thread touched up to cut, as refs: files first
// (newest first), then pull requests, then deploys.
func (s *service) threadTouches(ctx context.Context, owner ReadScope, chatID, threadID string, cut time.Time) ([]EpisodeRef, error) {
	t, err := store.ListMemoryThreadTouches(ctx, s.deps.DB, owner, chatID, threadID, cut, touchedTools, maxTouchedCalls, maxTouchedPRs)
	if err != nil {
		return nil, err
	}
	return touchedRefs(t), nil
}

// touchedRefs turns a thread's tool calls and named pull requests into refs.
func touchedRefs(t *store.MemoryThreadTouches) []EpisodeRef {
	var files, deploys []EpisodeRef
	for _, c := range t.Calls {
		var in map[string]any
		if json.Unmarshal([]byte(c.Input), &in) != nil {
			continue
		}
		if c.Name == shellTool {
			cmd, _ := in["command"].(string)
			for _, m := range deployCommand.FindAllStringSubmatch(cmd, -1) {
				deploys = append(deploys, EpisodeRef{Kind: RefDeploy, Ref: m[1]})
			}
			continue
		}
		for _, field := range fileTools[c.Name] {
			if p, _ := in[field].(string); strings.TrimSpace(p) != "" {
				files = append(files, EpisodeRef{Kind: RefFile, Ref: strings.TrimSpace(p)})
			}
		}
	}
	out := files
	for _, u := range t.PRs {
		out = append(out, EpisodeRef{Kind: RefPR, Ref: u})
	}
	return mergeRefs(append(out, deploys...))
}

// modelRefs reads the refs the model step proposed: strings (classified by
// shape) or {kind, ref} objects. Anything else is dropped.
func modelRefs(in []any) []EpisodeRef {
	var out []EpisodeRef
	for _, v := range in {
		switch r := v.(type) {
		case string:
			out = append(out, EpisodeRef{Kind: classifyRef(r), Ref: r})
		case map[string]any:
			ref, _ := r["ref"].(string)
			said, _ := r["kind"].(string)
			// A link's kind follows its shape, never the model's word; a
			// path or an environment is taken as the model names it.
			kind := classifyRef(ref)
			if kind == RefOther && (said == RefFile || said == RefDeploy) {
				kind = said
			}
			out = append(out, EpisodeRef{Kind: kind, Ref: ref})
		}
	}
	return out
}

var refKinds = map[string]bool{RefFile: true, RefPR: true, RefDeploy: true, RefIssue: true, RefURL: true, RefOther: true}

// classifyRef is a bare ref's kind by its shape.
func classifyRef(ref string) string {
	ref = strings.TrimSpace(ref)
	switch {
	case prURL.MatchString(ref):
		return RefPR
	case issueURL.MatchString(ref):
		return RefIssue
	case strings.HasPrefix(ref, "https://"), strings.HasPrefix(ref, "http://"):
		return RefURL
	default:
		return RefOther
	}
}

// mergeRefs trims, drops empty and repeated refs (by kind and ref) and keeps
// the first MaxEpisodeRefs, in order.
func mergeRefs(lists ...[]EpisodeRef) []EpisodeRef {
	seen := map[EpisodeRef]bool{}
	out := []EpisodeRef{}
	for _, refs := range lists {
		for _, r := range refs {
			r.Ref = clipRunes(strings.TrimSpace(r.Ref), maxRefLen)
			if r.Ref == "" || !refKinds[r.Kind] || seen[r] {
				continue
			}
			if len(out) == MaxEpisodeRefs {
				return out
			}
			seen[r] = true
			out = append(out, r)
		}
	}
	return out
}

// decodeRefs reads memory_episodes.refs: {kind, ref} objects, and bare
// strings as an episode written before refs had kinds stored them.
func decodeRefs(raw []byte) []EpisodeRef {
	var vs []any
	if len(raw) == 0 || json.Unmarshal(raw, &vs) != nil {
		return nil
	}
	var out []EpisodeRef
	for _, v := range vs {
		switch r := v.(type) {
		case string:
			out = append(out, EpisodeRef{Kind: RefOther, Ref: r})
		case map[string]any:
			kind, _ := r["kind"].(string)
			ref, _ := r["ref"].(string)
			if !refKinds[kind] {
				kind = RefOther
			}
			out = append(out, EpisodeRef{Kind: kind, Ref: ref})
		}
	}
	return mergeRefs(out)
}

// openEnds trims, clips and caps the digest's open ends.
func openEnds(in []string) []string {
	out := []string{}
	for _, s := range in {
		if s = clipRunes(trimmed(s), maxOpenEndLen); s != "" && len(out) < MaxEpisodeOpenEnds {
			out = append(out, s)
		}
	}
	return out
}

// toEpisode is a stored digest as Recall returns it.
func toEpisode(e *store.MemoryEpisode) *Episode {
	ns := NamespaceGeneral
	if e.Namespace != nil {
		ns = *e.Namespace
	}
	return &Episode{ID: e.ID, ChatID: e.ChatID, ThreadID: e.ThreadID, Namespace: ns, Title: e.Title, Goal: deref(e.Goal),
		Summary: e.Summary, Outcome: e.Outcome, OpenEnds: e.OpenEnds, Refs: decodeRefs(e.Refs), StartedAt: e.StartedAt,
		EndedAt: e.EndedAt}
}
