// Copyright (c) 2026 Reliant Labs

package main

import (
	"strings"
	"testing"

	"github.com/reliant-labs/reliant/internal/featuregate"
	"github.com/reliant-labs/reliant/internal/llm/tools"
)

// The public tool reference never documents a tool gated behind a feature not
// every org is offered: neither the shipped ones (GTM's) nor websearch, gated
// for the test.
func TestReferenceSkipsFeatureGatedTools(t *testing.T) {
	tools.GateToolForTest(t, tools.ToolWebSearch, featuregate.GTM)

	toolInfos, tagInfos := extractFromRegistry()
	gated := map[string]bool{}
	for name := range tools.FeatureGatedTools() {
		if tools.HiddenWithoutCaller(name) {
			gated[name] = true
		}
	}
	for _, info := range toolInfos {
		if gated[info.Name] {
			t.Fatalf("the reference documents the gated tool %q", info.Name)
		}
	}
	if want := len(tools.GetToolRegistry()) - len(gated); len(toolInfos) != want {
		t.Fatalf("documented %d tools, want every registered tool but the %d gated ones (%d)", len(toolInfos), len(gated), want)
	}
	if markdown := generateMarkdown(toolInfos, tagInfos, true); strings.Contains(markdown, "### "+tools.ToolWebSearch+"\n") {
		t.Fatalf("the rendered reference has a section for the gated tool")
	}
}

// A tag made only of feature-gated tools (gtm) is not in the public
// reference's tag table, nor anywhere in the rendered page.
func TestReferenceSkipsFeatureGatedTags(t *testing.T) {
	toolInfos, tagInfos := extractFromRegistry()
	for _, info := range tagInfos {
		if info.Name == string(tools.TagGTM) {
			t.Fatalf("the reference lists the gated tag %q", info.Name)
		}
	}
	if markdown := generateMarkdown(toolInfos, tagInfos, true); strings.Contains(markdown, "tag:gtm") || strings.Contains(markdown, "`gtm`") {
		t.Fatalf("the rendered reference names the gated tag")
	}
}

// A deprecated tool stays in the reference, marked deprecated with its
// replacement in its row and its section.
func TestReferenceMarksDeprecatedTools(t *testing.T) {
	tools.DeprecateToolForTest(t, "gmail__message_send", "Use gmail__send_message.")

	toolInfos, tagInfos := extractFromRegistry()
	markdown := generateMarkdown(toolInfos, tagInfos, true)
	if !strings.Contains(markdown, "| [`gmail__message_send`](#gmail__message_send) | integration | **Deprecated.** Use gmail__send_message. |") {
		t.Fatalf("the deprecated tool's row does not say it is deprecated")
	}
	if !strings.Contains(markdown, "### gmail__message_send\n\n**Tags:** `integration`\n\n**Deprecated:** Use gmail__send_message.") {
		t.Fatalf("the deprecated tool's section does not say it is deprecated")
	}
}

// Tasks is offered to every org, so its tools and tag are public documentation.
func TestReferenceDocumentsPublicFeatureTools(t *testing.T) {
	toolInfos, tagInfos := extractFromRegistry()
	markdown := generateMarkdown(toolInfos, tagInfos, true)
	for _, want := range []string{"### " + tools.ToolClaimWorkTask + "\n", "### " + tools.ToolListWork + "\n", "`tag:" + string(tools.TagWork) + "`"} {
		if !strings.Contains(markdown, want) {
			t.Errorf("the reference does not have %q", want)
		}
	}
}
