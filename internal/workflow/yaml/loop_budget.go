// Copyright (c) 2025 Reliant Labs
package wfyaml

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"

	"google.golang.org/protobuf/reflect/protoreflect"
	"gopkg.in/yaml.v3"

	reliantv1 "github.com/reliant-labs/reliant/gen/reliant/v1"
	"github.com/reliant-labs/reliant/internal/workflow/model"
)

// refuseEmptyCap refuses a budget cap with no value, or one that a whole number
// cuts to 0: read as nothing, it would leave the loop uncapped.
func refuseEmptyCap(budgetCap protoreflect.FieldDescriptor, val *yaml.Node) error {
	if val.Kind != yaml.ScalarNode {
		return nil
	}
	if val.Tag == "!!null" || val.Value == "" {
		return fmt.Errorf("budget: %s has no value; give it a number, 0 for no cap", budgetCap.Name())
	}
	var number float64
	if celWrapperTypeMap[budgetCap.Message().FullName()] == "CelInt" && val.Decode(&number) == nil && number != 0 && math.Abs(number) < 1 {
		return fmt.Errorf("budget: %s must be a whole number, got %s; 0 is no cap", budgetCap.Name(), val.Value)
	}
	return nil
}

// refuseMisplacedBudget refuses a misspelt `budget`, or a cap written beside
// the loop's own keys, on a loop with an inline body. A key the loop does not
// have is handed to its body as an input, so one the body neither declares nor
// reads would leave the loop uncapped. keys is the loop's, without what an
// explicit `args:` holds: there an author names inputs, and a definition
// marshalled again has these keys there, a recorded run's included.
func refuseMisplacedBudget(keys map[string]*yaml.Node, known map[string]struct{}) error {
	body := keys["inline"]
	if body == nil || body.Kind != yaml.MappingNode {
		return nil
	}
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		if _, ok := known[key]; ok {
			continue
		}
		misspelt := model.LooksLikeBudget(key, mappingKeys(keys[key]))
		if !misspelt && !slices.Contains(model.BudgetCaps, key) {
			continue
		}
		if declares := getYAMLField(body, "inputs"); declares != nil && getYAMLField(declares, key) != nil {
			continue
		}
		if readsInput(body, key, false) || readsInput(keys["while"], key, true) {
			continue
		}
		advice := fmt.Sprintf("write `budget: {%s: ...}`", key)
		if misspelt {
			advice = "did you mean `budget`?"
		}
		if p := keys["parallel"]; p != nil && p.Value != "" && p.Value != "false" {
			advice = "a parallel loop takes no budget; set one on the loop inside each iteration, or on a sequential loop around this one"
		}
		return fmt.Errorf("%q is no key of a loop, and its inline body has no input of that name, so it would limit nothing: %s", key, advice)
	}
	return nil
}

func mappingKeys(node *yaml.Node) []string {
	var keys []string
	if node != nil && node.Kind == yaml.MappingNode {
		for i := 0; i < len(node.Content); i += 2 {
			keys = append(keys, node.Content[i].Value)
		}
	}
	return keys
}

// ReadsInput reports whether wf may read the input name, declared or not.
func ReadsInput(wf *reliantv1.Workflow, name string) bool {
	node, err := marshalWorkflow(wf)
	return err != nil || readsInput(node, name, false)
}

// bareExpressionKeys hold an expression with no braces around it.
var bareExpressionKeys = []string{"condition", "while", "when"}

var (
	// From the first hole to the last: an expression may hold braces itself.
	templateHoles = regexp.MustCompile(`(?s)\{\{.*\}\}`)
	inputsRef     = regexp.MustCompile(`\binputs\b(?:\s*\.\s*\??\s*(\w+)\s*(\()?|\s*([\[)]))?`)
)

// readsInput reports whether a value under node may read inputs.<name>: by
// name, through all of `inputs`, or by a passthrough. In doubt it says yes. expr
// says node is an expression with no braces around it.
func readsInput(node *yaml.Node, name string, expr bool) bool {
	if node == nil {
		return false
	}
	switch node.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i].Value
			if key != "description" && readsInput(node.Content[i+1], name, slices.Contains(bareExpressionKeys, key)) {
				return true
			}
		}
	case yaml.ScalarNode:
		if node.Value == name {
			return true
		}
		// Text with no expression in it may still say "inputs".
		text := templateHoles.FindString(node.Value)
		prose := text == "" && !expr
		if text == "" {
			text = node.Value
		}
		for _, ref := range inputsRef.FindAllStringSubmatch(text, -1) {
			field, call, whole := ref[1], ref[2], ref[3]
			if field == name || call != "" || whole != "" || field == "" && !prose {
				return true
			}
		}
	default:
		for _, child := range node.Content {
			if readsInput(child, name, expr) {
				return true
			}
		}
	}
	return false
}
