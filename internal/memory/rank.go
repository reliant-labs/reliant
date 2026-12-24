// Copyright (c) 2026 Reliant Labs

package memory

import (
	"math"
	"slices"
	"sort"
	"time"
)

// Ranking multipliers (MEMORY_DESIGN.md §4.2). The full-text rank comes from
// the database (ts_rank_cd over the OR'ed query, store.memoryOrQuery); these
// fold in what full-text search cannot see. Each is one place to tune.
const (
	// RecencyHalfLife halves a fact's weight every 60 days since it was last
	// used (or created).
	RecencyHalfLife = 60 * 24 * time.Hour
	// PinnedBoost favours a fact a person pinned.
	PinnedBoost = 1.5
	// NamespaceStep is how much less each later namespace of the read set
	// weighs: 1.0, 0.85, 0.7, … (floored at NamespaceFloor).
	NamespaceStep  = 0.15
	NamespaceFloor = 0.25
)

// namespacePriority is the weight of a fact in ns for a read set in priority
// order; a namespace outside it (named explicitly by the caller) weighs the
// floor.
func namespacePriority(read []string, ns string) float64 {
	i := slices.Index(read, ns)
	if i < 0 {
		return NamespaceFloor
	}
	return math.Max(NamespaceFloor, 1-NamespaceStep*float64(i))
}

// recencyDecay is 1 for a fact used now, ½ after one half-life, and so on.
func recencyDecay(now, last time.Time) float64 {
	age := now.Sub(last)
	if age <= 0 {
		return 1
	}
	return math.Pow(0.5, float64(age)/float64(RecencyHalfLife))
}

// score is a fact's final rank: its full-text rank (1 with no query) scaled
// by confidence, recency, pin and namespace priority.
func score(m *Memory, textRank float64, hasQuery bool, read []string, now time.Time) float64 {
	base := 1.0
	if hasQuery {
		base = textRank
	}
	last := m.CreatedAt
	if m.LastUsedAt != nil && m.LastUsedAt.After(last) {
		last = *m.LastUsedAt
	}
	s := base * (0.5 + 0.5*m.Confidence) * recencyDecay(now, last) * namespacePriority(read, m.Namespace)
	if m.Pinned {
		s *= PinnedBoost
	}
	return s
}

type ranked struct {
	m     *Memory
	score float64
}

// rankAndCollapse orders facts best first and keeps one fact per content
// hash (two authors' copies of one sentence are one answer), then cuts to
// limit.
func rankAndCollapse(in []ranked, limit int) []*Memory {
	sort.SliceStable(in, func(i, j int) bool {
		if in[i].score != in[j].score {
			return in[i].score > in[j].score
		}
		return in[i].m.ID < in[j].m.ID
	})
	seen := map[string]bool{}
	out := make([]*Memory, 0, min(limit, len(in)))
	for _, r := range in {
		if seen[r.m.ContentHash] {
			continue
		}
		seen[r.m.ContentHash] = true
		out = append(out, r.m)
		if len(out) == limit {
			break
		}
	}
	return out
}
