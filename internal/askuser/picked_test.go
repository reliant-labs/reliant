// Copyright (c) 2026 Reliant Labs
package askuser

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPickedOptions(t *testing.T) {
	lists := Question{Question: "Go on?", Options: []Option{{Label: "Continue"}, {Label: "Stop"}}}
	other := Question{Question: "Merge it?", Options: []Option{{Label: "Merge"}}}
	for name, tc := range map[string]struct {
		answer Answer
		asked  []Question
		i      int
		want   []string
	}{
		"listed":                      {Answer{Question: "Go on?", Selected: []string{"Continue"}}, []Question{lists}, 0, []string{"Continue"}},
		"not listed":                  {Answer{Question: "Merge it?", Selected: []string{"Merge", "", "Continue"}}, []Question{other}, 0, []string{"Merge"}},
		"no card":                     {Answer{Question: "Go on?", Selected: []string{"Continue", "Stop"}}, nil, 0, []string{"Stop"}},
		"listed by another question":  {Answer{Question: "Merge it?", Selected: []string{"Continue"}}, []Question{lists, other}, 0, []string{}},
		"found by its text":           {Answer{Question: "Go on?", Selected: []string{"Continue"}}, []Question{other, lists}, 0, []string{"Continue"}},
		"found by its position":       {Answer{Selected: []string{"Continue"}}, []Question{other, lists}, 1, []string{"Continue"}},
		"another question's position": {Answer{Selected: []string{"Continue"}}, []Question{other, lists}, 0, []string{}},
		"names a question not asked":  {Answer{Question: "Ship it?", Selected: []string{"Continue"}}, []Question{lists}, 0, []string{}},
		"past the end":                {Answer{Selected: []string{"Continue"}}, []Question{lists}, 1, []string{}},
		"spelled another way":         {Answer{Question: "Go on?", Selected: []string{"continue"}}, []Question{lists}, 0, []string{"continue"}},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, PickedOptions(tc.answer, tc.asked, tc.i))
		})
	}
}
