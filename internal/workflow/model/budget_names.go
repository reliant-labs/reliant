// Copyright (c) 2025 Reliant Labs
package model

import (
	"slices"
	"strings"
)

// BudgetKey is a loop's budget, and BudgetCaps the caps it takes
// (LoopArgs.budget). The builtin agents take the caps as inputs of the same
// names.
const BudgetKey = "budget"

var BudgetCaps = []string{"max_cost_usd", "max_minutes", "max_tool_calls"}

// LooksLikeBudgetCap reports whether key is a cap or a likely misspelling of
// one: max_cost, max_minute, maxToolCalls. max_turns and max_tokens are not.
func LooksLikeBudgetCap(key string) bool {
	key = foldKey(key)
	return slices.ContainsFunc(BudgetCaps, func(name string) bool {
		name = foldKey(name)
		return len(key) >= len("maxcost") && strings.HasPrefix(name, key) || EditDistance(key, name) <= 2
	})
}

// LooksLikeBudget reports whether key, holding a mapping with the keys within
// (none for any other value), is `budget` or a likely misspelling of it. Two
// letters off is a word of its own (gadget) unless it holds caps.
func LooksLikeBudget(key string, within []string) bool {
	distance := EditDistance(foldKey(key), BudgetKey)
	return distance <= 1 || distance == 2 && slices.ContainsFunc(within, LooksLikeBudgetCap)
}

func foldKey(key string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(key))
}

// EditDistance is the Levenshtein distance between a and b.
func EditDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			substitute := diagonal
			if a[i-1] != b[j-1] {
				substitute++
			}
			diagonal = row[j]
			row[j] = min(row[j]+1, row[j-1]+1, substitute)
		}
	}
	return row[len(b)]
}
