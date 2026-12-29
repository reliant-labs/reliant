package activity

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

// queryColumns are the text columns Filter.Query matches, besides the values
// in detail.
var queryColumns = []string{"actor_id", "actor_name", "verb", "target_kind", "target_id", "target_label", "via", "procedure"}

// searchWhere appends the conditions for f's search fields (Query, Verbs,
// TargetKinds) to where and args.
func searchWhere(f Filter, where []string, args []any) ([]string, []any) {
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "$n", fmt.Sprintf("$%d", len(args))))
	}
	if len(f.Verbs) > 0 {
		add("verb = ANY($n)", f.Verbs)
	}
	if len(f.TargetKinds) > 0 {
		add("target_kind = ANY($n)", f.TargetKinds)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		var or []string
		for _, col := range queryColumns {
			or = append(or, col+` ILIKE $n ESCAPE '\'`)
		}
		// detail is a JSON object of strings (Event.Detail); match its
		// values, not its keys or its JSON quoting. A hand-written row
		// holding another JSON type is matched on its text.
		or = append(or, `CASE WHEN jsonb_typeof(detail) = 'object'
			THEN EXISTS (SELECT 1 FROM jsonb_each_text(detail) d WHERE d.value ILIKE $n ESCAPE '\')
			ELSE detail::text ILIKE $n ESCAPE '\' END`)
		add("("+strings.Join(or, " OR ")+")", "%"+likeEscape(q)+"%")
	}
	return where, args
}

// MaxFacetValues caps each list [Store.Facets] returns.
const MaxFacetValues = 100

// Facets is what the events a [Filter] selects hold: each distinct actor,
// verb, target kind and via, with how many events carry it, most frequent
// first (ties in byte order of the value). It feeds a search's pickers.
type Facets struct {
	Actors      []ActorCount
	Verbs       []ValueCount
	TargetKinds []ValueCount
	// Vias omits events with no via.
	Vias []ValueCount
	// Truncated reports that at least one list was cut at MaxFacetValues.
	Truncated bool
}

// ActorCount is one actor and the number of its events. Actor.Name is the
// name on the actor's most recent event in the window.
type ActorCount struct {
	Actor Actor
	Count int64
}

// ValueCount is one value and the number of events carrying it.
type ValueCount struct {
	Value string
	Count int64
}

// Facets returns the distinct actors, verbs, target kinds and vias among the
// events f selects, each list capped at MaxFacetValues. Every field of f
// applies as it does in [Store.List] (PageSize and PageToken are ignored), so
// a facet never names an event the caller could not list. For a search's
// pickers, pass only the scope and time bounds, so a picker offers every
// value in the window rather than only those the current search left.
func (s *Store) Facets(ctx context.Context, f Filter) (Facets, error) {
	where, args := filterWhere(f)
	args = append(args, MaxFacetValues+1)
	limit := fmt.Sprintf("$%d", len(args))
	// One scan of the window, grouped four ways. Each branch fetches one
	// row past the cap, so a cut list is known.
	q := `WITH ev AS MATERIALIZED (
		SELECT occurred_at, actor_id, actor_name, actor_kind, verb, target_kind, via FROM ` + s.table + `
		WHERE ` + strings.Join(where, " AND ") + `)
	(SELECT 'actor', actor_id, actor_kind, (array_agg(actor_name ORDER BY occurred_at DESC))[1], count(*)
		FROM ev GROUP BY actor_id, actor_kind ORDER BY count(*) DESC, actor_id, actor_kind LIMIT ` + limit + `)
	UNION ALL
	(SELECT 'verb', verb, '', '', count(*)
		FROM ev WHERE verb <> '' GROUP BY verb ORDER BY count(*) DESC, verb LIMIT ` + limit + `)
	UNION ALL
	(SELECT 'target_kind', target_kind, '', '', count(*)
		FROM ev WHERE target_kind <> '' GROUP BY target_kind ORDER BY count(*) DESC, target_kind LIMIT ` + limit + `)
	UNION ALL
	(SELECT 'via', via, '', '', count(*)
		FROM ev WHERE via <> '' GROUP BY via ORDER BY count(*) DESC, via LIMIT ` + limit + `)`

	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return Facets{}, fmt.Errorf("activity store: facets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out Facets
	for rows.Next() {
		var facet, value, kind, name string
		var n int64
		if err := rows.Scan(&facet, &value, &kind, &name, &n); err != nil {
			return Facets{}, fmt.Errorf("activity store: scan facet: %w", err)
		}
		switch facet {
		case "actor":
			out.Actors = append(out.Actors, ActorCount{Actor: Actor{ID: value, Name: name, Kind: ActorKind(kind)}, Count: n})
		case "verb":
			out.Verbs = append(out.Verbs, ValueCount{Value: value, Count: n})
		case "target_kind":
			out.TargetKinds = append(out.TargetKinds, ValueCount{Value: value, Count: n})
		case "via":
			out.Vias = append(out.Vias, ValueCount{Value: value, Count: n})
		}
	}
	if err := rows.Err(); err != nil {
		return Facets{}, fmt.Errorf("activity store: facet rows: %w", err)
	}
	// UNION ALL keeps each parenthesised branch's ORDER BY in practice but
	// does not promise it, so cut and order here.
	out.Actors, out.Truncated = capActors(out.Actors, out.Truncated)
	for _, l := range []*[]ValueCount{&out.Verbs, &out.TargetKinds, &out.Vias} {
		*l, out.Truncated = capValues(*l, out.Truncated)
	}
	return out, nil
}

func capActors(l []ActorCount, cut bool) ([]ActorCount, bool) {
	slices.SortFunc(l, func(a, b ActorCount) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Actor.ID, b.Actor.ID), cmp.Compare(a.Actor.Kind, b.Actor.Kind))
	})
	if len(l) > MaxFacetValues {
		return l[:MaxFacetValues], true
	}
	return l, cut
}

func capValues(l []ValueCount, cut bool) ([]ValueCount, bool) {
	slices.SortFunc(l, func(a, b ValueCount) int { return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Value, b.Value)) })
	if len(l) > MaxFacetValues {
		return l[:MaxFacetValues], true
	}
	return l, cut
}
