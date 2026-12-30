// Copyright (c) 2026 Reliant Labs
package askuser

import "slices"

// continueLabel is the selection that means "no answer, go on", unless the
// question lists it as an option of its own.
const continueLabel = "Continue"

// PickedOptions is the option labels a picked, where a is the answer at
// position i to asked, the questions of an async question's card. "Continue"
// is one of them only when its question lists it as an option: otherwise it is
// no answer, and is left out. The answer to a question that waits is read
// without it: there a listed "Continue" too means "no feedback".
func PickedOptions(a Answer, asked []Question, i int) []string {
	picked := make([]string, 0, len(a.Selected))
	for _, label := range a.Selected {
		if label == "" || (label == continueLabel && !listsOption(a.Question, asked, i, label)) {
			continue
		}
		picked = append(picked, label)
	}
	return picked
}

// listsOption reports whether question has label among its options, spelled
// exactly so. An answer that does not say its question is to the one at
// position i.
func listsOption(question string, asked []Question, i int, label string) bool {
	if question != "" && (i >= len(asked) || asked[i].Question != question) {
		i = slices.IndexFunc(asked, func(q Question) bool { return q.Question == question })
	}
	return i >= 0 && i < len(asked) && slices.ContainsFunc(asked[i].Options, func(o Option) bool { return o.Label == label })
}
