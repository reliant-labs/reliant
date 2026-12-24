// Copyright (c) 2026 Reliant Labs

package gtm_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/gtm"
	"github.com/reliant-labs/reliant/internal/llm/models"
	wfcel "github.com/reliant-labs/reliant/internal/workflow/cel"
)

// voicedTemplates are the seeds that draft outward text, each with the
// voice passes after its draft step, and their seed version.
var voicedTemplates = map[string]int32{
	"drafter":           6,
	"teardown-outreach": 5,
	"investor-update":   5,
	"event-follow-up":   5,
	"deck-writer":       4,
	"rebuild-outreach":  3,
}

// voiceTestInputs adds banned_phrases' default to a check's inputs.
func voiceTestInputs(in map[string]any) map[string]any {
	var banned []any
	for _, p := range gtm.DefaultVoiceBannedPhrases() {
		banned = append(banned, p)
	}
	in["banned_phrases"] = banned
	return in
}

// voiceInputDefaults decodes a seed's voice inputs.
func voiceInputDefaults(t *testing.T, def string) map[string]map[string]any {
	t.Helper()
	var doc struct {
		Inputs map[string]map[string]any `yaml:"inputs"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(def), &doc))
	return doc.Inputs
}

// selector is a model input's default as the registry reads it.
func selector(t *testing.T, in map[string]any) models.ModelSelector {
	t.Helper()
	def, ok := in["default"].(map[string]any)
	require.True(t, ok, "a model input with a default")
	var sel models.ModelSelector
	for _, tag := range def["tags"].([]any) {
		sel.Tags = append(sel.Tags, tag.(string))
	}
	for _, p := range def["providers"].([]any) {
		sel.Providers = append(sel.Providers, p.(string))
	}
	sel.RequireOutputModality = models.ModalityText
	return sel
}

// Every drafting seed runs the same voice passes: the draft and redraft on
// draft_model; a critique on critic_model that rewrites nothing and an edit
// on editor_model, neither able to fail the run; then the voice step and the
// checks, which reject banned_phrases. The version is bumped so an unedited
// copy is refreshed.
func TestVoicePassesInEveryDraftingTemplate(t *testing.T) {
	for key, version := range voicedTemplates {
		t.Run(key, func(t *testing.T) {
			seed, nodes := seedNodes(t, key)
			assert.Equal(t, version, seed.Version)
			assert.Contains(t, seed.DescriptionMD, "critic_model")
			inputs := voiceInputDefaults(t, seed.Definition)
			for _, in := range []string{"draft_model", "critic_model", "editor_model"} {
				assert.Equal(t, "model", inputs[in]["type"], in)
			}
			assert.Equal(t, "array", inputs["banned_phrases"]["type"])
			var banned []string
			for _, p := range inputs["banned_phrases"]["default"].([]any) {
				banned = append(banned, p.(string))
			}
			assert.Equal(t, gtm.DefaultVoiceBannedPhrases(), banned, "the YAML default is the Go list, unescaped")

			for _, id := range []string{"draft", "redraft"} {
				if n, ok := nodes[id]; ok {
					assert.Equal(t, "{{ inputs.draft_model }}", n["args"].(map[string]any)["model"], id)
				}
			}
			critique, edit := nodes["critique"], nodes["edit"]
			assert.Equal(t, true, critique["tolerate_failure"])
			assert.Equal(t, true, edit["tolerate_failure"])
			assert.Equal(t, "{{ inputs.critic_model }}", critique["args"].(map[string]any)["model"])
			assert.Equal(t, "{{ inputs.editor_model }}", edit["args"].(map[string]any)["model"])
			assert.Equal(t, []string{"get_gtm_drafting_brief"}, agentTools(t, critique), "the critic only reads the org's voice")
			assert.Contains(t, agentTools(t, edit), "check_gtm_claims")
			prompt := critique["thread"].(map[string]any)["inject"].(map[string]any)["content"].(string)
			for _, s := range []string{"You never rewrite", "quote the shortest exact span", "get_gtm_drafting_brief", "inputs.banned_phrases"} {
				assert.Contains(t, prompt, s)
			}
			assert.Contains(t, edit["condition"], "nodes.?critique.?completed.orValue(false) == true")
			assert.Contains(t, nodes["voice"]["outputs"].(map[string]any)["note"], "Voice passes: drafted by ")
			assert.Contains(t, seed.Definition, "inputs.banned_phrases.filter(p", "the checks reject banned_phrases")

			var doc struct {
				Edges []map[string]any `yaml:"edges"`
			}
			require.NoError(t, yaml.Unmarshal([]byte(seed.Definition), &doc))
			next := map[string]any{}
			for _, e := range doc.Edges {
				next[e["from"].(string)] = e["default"]
			}
			assert.Equal(t, "edit", next["critique"])
			assert.Equal(t, "voice", next["edit"])
			assert.Equal(t, "check", next["voice"])
		})
	}
}

// The model defaults name providers the registry knows, resolve to three
// model families when every provider is connected, and resolve to some
// model whatever one provider an org has: a missing provider never fails a
// run.
func TestVoiceModelDefaultsResolve(t *testing.T) {
	seed, _ := seedNodes(t, "drafter")
	inputs := voiceInputDefaults(t, seed.Definition)
	reg := models.MustGetRegistry()
	known := map[string]bool{}
	for d := range models.ProviderPriority {
		known[d] = true
	}
	family := func(id string) string {
		switch {
		case strings.Contains(id, "claude"):
			return "anthropic"
		case strings.HasPrefix(id, "gpt"):
			return "openai"
		case strings.Contains(id, "gemini"):
			return "google"
		}
		return id
	}

	all := []string{"claude", "anthropic", "codex", "openai", "gemini", "antigravity", "reliant", "openrouter"}
	families := map[string]string{}
	for _, in := range []string{"draft_model", "critic_model", "editor_model"} {
		sel := selector(t, inputs[in])
		for _, p := range sel.Providers {
			assert.True(t, known[p], "%s names a provider the registry knows: %s", in, p)
		}
		got, err := reg.Resolve(sel, all)
		require.NoError(t, err, in)
		families[in] = family(got.Definition.ID)
		for _, only := range all {
			_, err := reg.Resolve(sel, []string{only})
			assert.NoError(t, err, "%s with only %s connected", in, only)
		}
	}
	assert.Equal(t, map[string]string{"draft_model": "anthropic", "critic_model": "openai", "editor_model": "google"}, families)
}

// voiceSamples holds, for each default banned phrase or shape, a line that
// holds it. A pattern added to the default needs a sample here.
var voiceSamples = map[string]string{
	`\bhope (?:this|my) (?:email |message |note )?finds you\b`:   "I hope this email finds you well.",
	`\bhope you.?re (?:doing )?well\b`:                           "Hope you’re doing well.",
	`\bI came across\b`:                                          "I came across your post.",
	`\bwanted to reach out\b`:                                    "I wanted to reach out about your API.",
	`\bquick question\b`:                                         "Quick question about your stack.",
	`\bas a fellow\b`:                                            "As a fellow founder, I get it.",
	`\bin today.?s (?:fast-paced|digital|ever-changing|rapidly)`: "In today's fast-paced world, teams ship daily.",
	`\bhave you ever wondered\b`:                                 "Have you ever wondered why builds are slow?",
	`(?m)^(?:have you ever|ever wondered|what if|did you know|are you tired of|imagine (?:a|if))\b`: "Hi Sam,\n\nWhat if deploys took a minute?",
	`\bdelv(?:e|es|ed|ing)\b`: "Let's delve into the numbers.",
	`\b(?:to|we|you|they|can|will|and) leverage\b|\bleverag(?:es|ed|ing)\b`: "We leverage open standards.",
	`\butili[sz](?:e|es|ed|ing|ation)\b`:                                    "Teams utilize the cache.",
	`\brobust(?:ly|ness)?\b`:                                                "A robust pipeline.",
	`\bseamless(?:ly)?\b`:                                                   "It works seamlessly.",
	`\bstreamlin(?:e|es|ed|ing)\b`:                                          "This streamlines review.",
	`\bempower(?:s|ed|ing|ment)?\b`:                                         "We empower developers.",
	`\bunlock(?:s|ed|ing)?\b`:                                               "Unlock faster builds.",
	`\belevate(?:s)? (?:your|the|our|their)\b|\belevating\b`:                "Elevate your workflow.",
	`\bcutting[- ]edge\b`:                                                   "A cutting-edge tool.",
	`\bgame[- ]?chang(?:er|ers|ing)\b`:                                      "It is a game-changer.",
	`\brevolutioni[sz](?:e|es|ed|ing)\b`:                                    "This will revolutionize testing.",
	`\bsynerg(?:y|ies|istic)\b`:                                             "Real synergy between teams.",
	`\bholistic(?:ally)?\b`:                                                 "A holistic view.",
	`\blandscape\b`:                                                         "The tooling landscape.",
	`\brealms?\b`:                                                           "In the realm of CI.",
	`\btapestry\b`:                                                          "A rich tapestry of tools.",
	`\btestament\b`:                                                         "A testament to the team.",
	`\bnavigat(?:e|es|ed|ing) the (?:complex|complexities|challenges|landscape|world)`: "Navigate the complexities of scale.",
	`\b(?:your|our|their) (?:\w+ )?journey\b`:                                          "Your cloud journey starts here.",
	`\bembark(?:s|ed|ing)?\b`:                                                          "We embark on a new release.",
	`(?-i:\bfoster(?:s|ed|ing)?\b)`:                                                    "We foster collaboration.",
	`\bbolster(?:s|ed|ing)?\b`:                                                         "This bolsters security.",
	`\bcrucial(?:ly)?\b`:                                                               "Testing is crucial.",
	`\bpivotal\b`:                                                                      "A pivotal moment.",
	`(?-i:\bparamount\b)`:                                                              "Speed is paramount.",
	`\bmyriad\b`:                                                                       "A myriad of options.",
	`\bplethora\b`:                                                                     "A plethora of plugins.",
	`\bmeticulous(?:ly)?\b`:                                                            "Meticulously tested.",
	`\beffortless(?:ly)?\b`:                                                            "Effortless setup.",
	`\bsupercharg(?:e|es|ed|ing)\b`:                                                    "Supercharge your builds.",
	`\bharness(?:es|ed|ing)? (?:the|its|this|that|their|your|our)\b`: "Harness the power of caching.",
	`\bspearhead(?:s|ed|ing)?\b`:                                     "We spearheaded the effort.",
	`\btransformative\b`:                                             "A transformative release.",
	`\bat the end of the day\b`:                                      "At the end of the day, it ships.",
	`\bit.?s worth noting\b`:                                         "It's worth noting that builds pass.",
	`\bneedless to say\b`:                                            "Needless to say, it works.",
	`\brest assured\b`:                                               "Rest assured, nothing breaks.",
	`\b(?:it|this|that).?s not just\b`:                               "It's not just a linter, it's a platform.",
	`\bisn.?t (?:just )?about\b[^.!?\n]*[.!?]\s+it.?s about\b`:       "Security isn't about checklists. It's about habits.",
	`\bnot (?:just|only|merely) [^.!?\n]{1,60}\bbut (?:also )?`:      "Not only faster but also cheaper.",
	`\blet me know if you have any questions\b`:                      "Let me know if you have any questions.",
	`\bwould love to hear your thoughts\b`:                           "Would love to hear your thoughts.",
}

// cleanEmail is a first email in the voice the checks want: no banned
// phrase or shape, no semicolon, no bullet list.
const cleanEmail = "Hi Sam,\n\nI ran your repo's CI config and the deploy job has no timeout, so a stuck step holds the runner for 6 hours. Adding `timeout-minutes: 15` to that job fixes it, and https://example.com/a;b shows the change.\n\nWant the patch as a pull request?\n\nAlex"

// drafterViolations runs the drafter's check node on one cold email.
func drafterViolations(t *testing.T, nodes map[string]map[string]any, body string) []string {
	t.Helper()
	draft := map[string]any{"key": "d", "format": "COLD_OUTREACH", "channel_key": "email", "channel_id": "c", "contact_id": "p1", "email_subject": "ci timeouts",
		"title": "CI timeouts", "body_md": body, "claims_checked": true}
	ctx := &wfcel.NodeResolutionContext{
		Inputs: voiceTestInputs(map[string]any{"channel_keys": []string{}, "hashtag_channels": []string{}}),
		Nodes:  map[string]any{"voice": map[string]any{"drafts": []any{draft}}},
	}
	rows := investorEval(t, nodes, "check", "results", ctx).([]any)
	require.Len(t, rows, 1)
	return toStrings(rows[0].(map[string]any)["violations"])
}

// Every default banned phrase and shape fails a draft, named for the
// redraft; a clean first email passes; a name that happens to be a banned
// word in another case does not fail; and a first email's semicolon or
// bullet list fails.
func TestVoiceBannedPhrasesChecks(t *testing.T) {
	_, nodes := seedNodes(t, "drafter")
	assert.Empty(t, drafterViolations(t, nodes, cleanEmail))
	for _, p := range gtm.DefaultVoiceBannedPhrases() {
		sample, ok := voiceSamples[p]
		if !assert.True(t, ok, "no sample for banned phrase %s", p) {
			continue
		}
		t.Run(sample, func(t *testing.T) {
			got := drafterViolations(t, nodes, cleanEmail+"\n\n"+sample)
			assert.Contains(t, got, "a banned phrase or shape (banned_phrases: "+p+")")
		})
	}
	assert.Len(t, voiceSamples, len(gtm.DefaultVoiceBannedPhrases()), "a sample for a pattern no longer in the default")

	assert.Empty(t, drafterViolations(t, nodes, strings.Replace(cleanEmail, "Hi Sam,", "Hi Foster,", 1)), "Foster is a name, not the verb")
	assert.Empty(t, drafterViolations(t, nodes, cleanEmail+"\n\nWe met at the Paramount theatre."), "Paramount is a name")
	assert.Equal(t, []string{"a semicolon (an email has none: write two sentences)"}, drafterViolations(t, nodes, cleanEmail+"\n\nIt is small; it is safe."))
	assert.Equal(t, []string{"a bullet list (a first email has none: write sentences)"}, drafterViolations(t, nodes, cleanEmail+"\n\n- one\n- two"))
}

// The voice step: an edit replaces only a flagged draft's wording (its key,
// format, channel and contact stay as drafted); the note names the model of
// each pass, why one did not run, and warns when the critique ran on the
// drafter's provider; each saved draft ends with its review notes.
func TestVoiceStep(t *testing.T) {
	_, nodes := seedNodes(t, "drafter")
	d1 := map[string]any{"key": "k1", "format": "LONG_POST", "channel_key": "blog", "channel_id": "c-blog", "title": "Why builds are slow", "body_md": "A robust look at builds.", "claims_checked": true, "notes": "check the 6 hours"}
	d2 := map[string]any{"key": "k2", "format": "SHORT_POST", "channel_key": "x", "channel_id": "c-x", "title": "Short", "body_md": "Builds take 6 hours.", "claims_checked": true}
	edited := map[string]any{"key": "k1", "format": "EMAIL", "channel_key": "x", "channel_id": "c-x", "title": "Why builds are slow", "body_md": "A close look at builds.", "claims_checked": true}
	critique := func(model string, n int) map[string]any {
		var fs []any
		for range n {
			fs = append(fs, map[string]any{"quote": "robust", "problem": "stock word", "kind": "banned"})
		}
		return map[string]any{"completed": true, "model": model, "response": map[string]any{"critiques": []any{
			map[string]any{"key": "k1", "findings": fs}, map[string]any{"key": "k2", "findings": []any{}}}}}
	}
	eval := func(ns map[string]any, out string) any {
		ns["select"] = map[string]any{"drafts": []any{d1, d2}}
		ns["draft"] = map[string]any{"completed": true, "model": "claude-5.5-opus"}
		return investorEval(t, nodes, "voice", out, &wfcel.NodeResolutionContext{Inputs: voiceTestInputs(map[string]any{}), Nodes: ns})
	}

	full := map[string]any{"critique": critique("gpt-6.2-sol", 2), "edit": map[string]any{"completed": true, "model": "gemini-3.8-flash", "response": map[string]any{"drafts": []any{edited}}}}
	drafts := eval(full, "drafts").([]any)
	require.Len(t, drafts, 2)
	k1 := drafts[0].(map[string]any)
	assert.Equal(t, "A close look at builds.", k1["body_md"])
	assert.Equal(t, "LONG_POST", k1["format"], "the edit changes wording only")
	assert.Equal(t, "c-blog", k1["channel_id"])
	assert.Equal(t, "check the 6 hours", k1["notes"])
	assert.NotContains(t, k1, "email_subject", "no subject is added to a post")
	assert.Equal(t, d2, drafts[1], "a draft the editor did not return stays as drafted")
	assert.Equal(t, "Voice passes: drafted by claude-5.5-opus; critique by gpt-6.2-sol; edit by gemini-3.8-flash.", eval(full, "note"))

	same := map[string]any{"critique": critique("claude-5-opus", 1), "edit": map[string]any{"completed": true, "model": "claude-5-opus", "response": map[string]any{"drafts": []any{}}}}
	assert.Contains(t, eval(same, "note"), "The critique ran on the same provider as the draft (Anthropic)")

	failed := map[string]any{"critique": map[string]any{"failed": true, "error": "no available provider"}}
	assert.Equal(t, "Voice passes: drafted by claude-5.5-opus; critique skipped, its step failed (no available provider); edit not run.", eval(failed, "note"))
	assert.Equal(t, []any{d1, d2}, eval(failed, "drafts"), "with no critique the drafts stand as written")

	clean := map[string]any{"critique": critique("gpt-6.2-sol", 0)}
	assert.Equal(t, "Voice passes: drafted by claude-5.5-opus; critique by gpt-6.2-sol; edit not needed, the critique flagged nothing.", eval(clean, "note"))

	editFailed := map[string]any{"critique": critique("gpt-6.2-sol", 1), "edit": map[string]any{"failed": true, "error": "boom"}}
	assert.Contains(t, eval(editFailed, "note"), "edit skipped, its step failed (boom), so the draft stands as written")

	// The saved body ends with the review notes: the passes, the redraft,
	// and the drafter's notes.
	ctx := &wfcel.NodeResolutionContext{Inputs: voiceTestInputs(map[string]any{"channel_keys": []string{}, "hashtag_channels": []string{}}), Nodes: map[string]any{
		"voice":    map[string]any{"note": "Voice passes: drafted by a; critique by b; edit by c."},
		"critique": full["critique"],
		"check":    map[string]any{"results": []any{map[string]any{"key": "k1", "draft": d1, "violations": []any{}}, map[string]any{"key": "k2", "draft": d2, "violations": []any{"x"}}}},
		"recheck":  map[string]any{"results": []any{map[string]any{"key": "k2", "draft": d2, "violations": []any{}}}},
		"redraft":  map[string]any{"completed": true, "model": "claude-5.5-opus"},
	}}
	passed := investorEval(t, nodes, "final", "passed", ctx).([]any)
	require.Len(t, passed, 2)
	b1, b2 := passed[0].(map[string]any)["body_md"].(string), passed[1].(map[string]any)["body_md"].(string)
	assert.Equal(t, "A robust look at builds.\n\n---\n\n## Review notes (delete this section before it goes out)\n\n"+
		"- Voice passes: drafted by a; critique by b; edit by c. The critique flagged 2 lines in this one.\n- check the 6 hours", b1)
	assert.Contains(t, b2, "The critique flagged nothing in this one. Redrafted by claude-5.5-opus after failing the checks.")
}
