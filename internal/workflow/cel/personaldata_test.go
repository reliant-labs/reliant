// Copyright (c) 2026 Reliant Labs

package wfcel

import (
	"reflect"
	"strings"
	"testing"
)

func TestRedactPersonal(t *testing.T) {
	ctx := &EdgeEvalContext{Inputs: map[string]interface{}{}, Nodes: map[string]interface{}{"a": map[string]interface{}{
		"text":   "no user jane@example.com (issue 0b0c6d7e1f2a4b3c8d9e0f1a2b3c4d5e)",
		"labels": map[string]interface{}{"user_id": "jane@example.com", "api_key": "k", "count": int64(7), "at": []interface{}{"203.0.113.7", true}},
		"none":   nil,
		"base":   "Ask oncall@acme.example.",
		"long":   strings.Repeat("x ", 600_000),
	}}}
	for expr, want := range map[string]interface{}{
		`redactPersonal(nodes.a.text)`:                                               "no user [email] (issue 0b0c6d7e1f2a4b3c8d9e0f1a2b3c4d5e)",
		`'> ' + redactPersonal('call +14155550123')`:                                 "> call [phone]",
		`untrustedText(redactPersonal(nodes.a.text), 15)`:                            "no user [email…",
		`untrustedJson(redactPersonal(nodes.a.labels))`:                              `{"api_key":"[credential]","at":["[ip]",true],"count":7,"user_id":"[email]"}`,
		`redactPersonal(nodes.a.labels).user_id`:                                     "[email]",
		`redactPersonal(nodes.a.labels).count + 1`:                                   int64(8),
		`redactPersonal(['a@example.com', 'b'])[0]`:                                  "[email]",
		`redactPersonal(7)`:                                                          int64(7),
		`redactPersonal({'api_key': ['k-1']}).api_key[0]`:                            "[credential]",
		`redactPersonal('Ask oncall@acme.example.\nOr a@example.com', nodes.a.base)`: "Ask oncall@acme.example.\nOr [email]",
		`redactPersonal(nodes.a.base, '')`:                                           "Ask [email].",
		`redactCredentials('a@example.com password=x1')`:                             "a@example.com password=[credential]",
		`redactPersonal(nodes.a.none) == null`:                                       true,
		`redactPersonal({'a': {'b': 'c@example.com'}}).a.b`:                          "[email]",
		`redactPersonal(nodes.a.?missing.orValue('x@example.com'))`:                  "[email]",
	} {
		got, err := EvaluateValue(expr, ctx)
		if err != nil {
			t.Errorf("%s: %v", expr, err)
		} else if !reflect.DeepEqual(got, want) {
			t.Errorf("%s = %#v, want %#v", expr, got, want)
		}
	}

	// Text over the limit fails the expression instead of going out as it is
	// or holding a workflow task, alone and inside a value; calls in a loop
	// are stopped by their cost.
	for expr, want := range map[string]string{
		`redactPersonal(nodes.a.long)`:                                                    "the limit is",
		`redactPersonal({'a': nodes.a.long})`:                                             "the limit is",
		`lists.range(50).map(i, size(redactPersonal(nodes.a.long.substring(0, 100000))))`: "cost limit",
		`redactPersonal('x', nodes.a.long)`:                                               "the limit is",
		`redactCredentials(nodes.a.long)`:                                                 "the limit is",
		`redactPersonal('x', 7)`:                                                          "no matching overload",
		`lists.range(50).map(i, redactPersonal('x', nodes.a.long.substring(0, 100000)))`:  "cost limit",
	} {
		if _, err := EvaluateValue(expr, ctx); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want an error saying %q", expr, err, want)
		}
	}
}
