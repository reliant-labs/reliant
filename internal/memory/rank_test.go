// Copyright (c) 2026 Reliant Labs
package memory

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNamespacePriority(t *testing.T) {
	read := []string{"gtm", "general", "seo"}
	require.InDelta(t, 1.0, namespacePriority(read, "gtm"), 1e-9)
	require.InDelta(t, 0.85, namespacePriority(read, "general"), 1e-9)
	require.InDelta(t, 0.7, namespacePriority(read, "seo"), 1e-9)
	require.InDelta(t, NamespaceFloor, namespacePriority(read, "pr-review"), 1e-9, "named outside the read set")
}

// In a GTM chat an equally relevant GTM fact beats a general one; a fresher,
// surer or pinned fact beats an older one; one copy per content survives.
func TestRankAndCollapse(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)
	read := []string{"gtm", "general"}
	mk := func(id, ns, hash string, conf float64, age time.Duration, pinned bool) *Memory {
		return &Memory{ID: id, Namespace: ns, ContentHash: hash, Confidence: conf, CreatedAt: now.Add(-age), Pinned: pinned}
	}
	gtm := mk("gtm", "gtm", "h1", 0.6, 0, false)
	general := mk("general", "general", "h2", 0.6, 0, false)
	old := mk("old", "gtm", "h3", 0.6, 120*24*time.Hour, false)
	dupe := mk("dupe", "general", "h1", 0.6, 0, false)
	pinned := mk("pinned", "general", "h4", 0.6, 0, true)
	var rs []ranked
	for _, m := range []*Memory{general, old, dupe, gtm, pinned} {
		rs = append(rs, ranked{m: m, score: score(m, 0.5, true, read, now)})
	}
	got := rankAndCollapse(rs, 10)
	var ids []string
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	require.Equal(t, []string{"pinned", "gtm", "general", "old"}, ids)
	require.Len(t, rankAndCollapse(rs, 2), 2)
	require.InDelta(t, 0.5, recencyDecay(now, now.Add(-RecencyHalfLife)), 1e-9)
}
