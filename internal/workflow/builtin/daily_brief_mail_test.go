// Copyright (c) 2026 Reliant Labs
package builtin_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// briefMail is what the mail steps make of a full list: n listed messages of
// threads conversations, each opened, from the sender from names.
func briefMail(t *testing.T, n, threads int, from func(i int) string) map[string]any {
	t.Helper()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	eval := func(id, output string, nodes map[string]any) any {
		return briefEval(t, mapAt(t, nodeByID(t, doc, id), "outputs")[output].(string), nodes)
	}
	long := strings.Repeat(`Ünïcode & <b> "quoted" `, 20)
	items, read, to := make([]any, n), make([]any, 55), make([]string, 40)
	for i := range items {
		items[i] = map[string]any{"id": fmt.Sprintf("%016x", 1<<40+i), "thread_id": fmt.Sprintf("%016x", 1<<40+i%threads)}
	}
	for i := range read {
		read[i] = fmt.Sprintf("%016x", 1<<50+i)
	}
	for i := range to {
		to[i] = fmt.Sprintf("someone%d@company%d.example.com", i, i)
	}
	nodes := map[string]any{
		"memory": map[string]any{"mail": map[string]any{"until": "", "ids": read}},
		"mail":   map[string]any{"is_error": false, "data": map[string]any{"items": items, "truncated": true}},
	}
	nodes["list_mail"] = map[string]any{"mails": eval("list_mail", "mails", nodes), "over": eval("list_mail", "over", nodes), "more": eval("list_mail", "more", nodes)}
	mails := eval("lists", "mails", nodes).([]any)
	nodes["lists"] = map[string]any{"mails": mails, "mail_batches": eval("lists", "mail_batches", nodes)}
	results := map[string]any{}
	for i, m := range mails {
		results[m.(map[string]any)["id"].(string)] = map[string]any{"ok": true, "from": from(i), "to": strings.Join(to, ", "),
			"subject": fmt.Sprintf("Subject %d %s", i, long), "snippet": long, "at": "2026-12-15T10:00:00Z"}
	}
	nodes["mail_msgs"] = map[string]any{"results": results}
	nodes["from_mail"] = map[string]any{"items": eval("from_mail", "items", nodes)}
	nodes["known_platforms"] = map[string]any{"items": eval("known_platforms", "items", nodes)}
	nodes["parts"] = map[string]any{"email": eval("parts", "email", nodes)}
	nodes["mail_lines"] = map[string]any{"text": eval("mail_lines", "text", nodes)}
	nodes["mail_senders"] = map[string]any{"people": eval("mail_senders", "people", nodes), "notices": eval("mail_senders", "notices", nodes)}
	eval("platforms", "items", nodes)
	return nodes
}

// Every conversation of the largest list reaches the plan and the writer as a
// row of its own: at the limits no expression runs out of its budget, and no
// helper cuts the list (untrustedJson keeps 50 of one).
func TestDailyBrief_TheLongestMailListReachesThePlanWhole(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		from func(i int) string
		rows int
	}{
		"from people":              {func(i int) string { return fmt.Sprintf("Someone %d <s%d@team%d.example.com>", i, i, i) }, 200},
		"from as many machines":    {func(i int) string { return fmt.Sprintf("no-reply@mail.vendor%d.example.com", i) }, 200},
		"from one machine, folded": {func(int) string { return "Reports <no-reply@reports.example.com>" }, 1},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			nodes := briefMail(t, 500, 203, c.from)
			list := nodes["list_mail"].(map[string]any)
			assert.Len(t, list["mails"], 200)
			assert.EqualValues(t, 3, list["over"])
			assert.Equal(t, true, list["more"])
			assert.Len(t, nodes["lists"].(map[string]any)["mail_batches"], 8)

			text := nodes["mail_lines"].(map[string]any)["text"].(string)
			assert.Equal(t, c.rows, strings.Count(text, `"key":"email:`), "a row each")
			assert.Less(t, len(text), 110_000)
			if c.rows == 1 {
				assert.Contains(t, text, "the newest of 200 like it")
			}
		})
	}
}

// Alike is one automated address with one subject, numbers aside. What people
// write, and two subjects of one sender, stay apart.
func TestDailyBrief_OnlyRepeatedAutomatedMailIsFolded(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	var mails []any
	results := map[string]any{}
	for i, m := range [][2]string{
		{"Builds <no-reply@ci.example>", "Build 12 failed"}, {"Dana <dana@acme.example>", "Hello"}, {"Builds <no-reply@ci.example>", "Build 11 failed"},
		{"Dana <dana@acme.example>", "Hello"}, {"Builds <no-reply@ci.example>", "Your plan ends"}, {"Other <no-reply@other.example>", "Build 11 failed"},
	} {
		id := fmt.Sprintf("a%d", i)
		mails = append(mails, map[string]any{"id": id, "thread_id": id})
		results[id] = map[string]any{"ok": true, "from": m[0], "subject": m[1], "snippet": "", "at": ""}
	}
	got := briefEval(t, mapAt(t, nodeByID(t, doc, "from_mail"), "outputs")["items"].(string),
		map[string]any{"lists": map[string]any{"mails": mails}, "mail_msgs": map[string]any{"results": results}}).([]any)
	var keys []string
	for _, raw := range got {
		item := raw.(map[string]any)
		keys = append(keys, fmt.Sprintf("%s x%v", item["key"], item["count"]))
	}
	assert.Equal(t, []string{"email:a0 x2", "email:a1 x1", "email:a3 x1", "email:a4 x1", "email:a5 x1"}, keys, "the newest first")
}

// The full text of an email reaches the call that writes the brief, which has
// no tools, and no agent: one that searches the web could carry it out.
func TestDailyBrief_FullEmailReachesOnlyTheWriter(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	for _, raw := range doc["nodes"].([]any) {
		n := raw.(map[string]any)
		id := n["id"].(string)
		if id == "mail_open" || id == "render" {
			continue
		}
		if strings.Contains(fmt.Sprint(n), "mail_open") {
			assert.Equal(t, "synth_input", id, "reads the full text of email")
		}
	}
	assert.NotContains(t, mapAt(t, nodeByID(t, doc, "render"), "outputs")["facts"], "mail_open")
	assert.Contains(t, mapAt(t, nodeByID(t, doc, "synth_input"), "outputs")["prompt"], "<opened_email>\\n' + untrustedJson(nodes.?mail_open.?mails.orValue([]), 4000)")
}

// A platform is not looked up again for two weeks, unless the search was
// refused and nothing came of the look: then the next brief tries again.
func TestDailyBrief_ARefusedSearchIsMadeAgain(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	expr := mapAt(t, nodeByID(t, doc, "memory_note"), "with")["routine_facts"].(string)
	for name, c := range map[string]struct {
		findings, failed []any
		kept             bool
	}{
		"searched, nothing found":  {[]any{}, []any{}, true},
		"searched, found":          {[]any{map[string]any{"id": "d1.1"}}, []any{"websearch"}, true},
		"refused, nothing came of": {[]any{}, []any{"websearch"}, false},
	} {
		facts := briefEval(t, expr, map[string]any{
			"route":  map[string]any{"day": "2026-12-16"},
			"render": map[string]any{"note": "shown: "},
			"order":  map[string]any{"synthesized": false},
			"doc":    map[string]any{"hint": ""},
			"dives":  map[string]any{"items": []any{map[string]any{"id": "d1", "searches": []any{"GitHub pricing changes"}}}},
			"reports": map[string]any{"items": []any{map[string]any{
				"id": "d1", "ok": true, "findings": c.findings, "failed_reads": c.failed,
			}}},
		})
		assert.Equal(t, c.kept, strings.Contains(fmt.Sprint(facts), "brief:searched"), name)
	}
}

// The platforms whose names may be searched for because email shows the person
// at work there. A name leaves Reliant, and that somebody has an account can be
// private, so a change here is a review: business and developer platforms only,
// nothing about health, law, a person's own money, dating or politics.
func TestDailyBrief_KnownPlatformsAreReviewed(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	items := briefEval(t, mapAt(t, nodeByID(t, doc, "known_platforms"), "outputs")["items"].(string), nil).([]any)
	var names []string
	// Senders that also write to people who do no business there.
	both := []string{"apple.com", "google.com", "microsoft.com", "mozilla.org", "amazon.com", "shopify.com", "atlassian.com", "steampowered.com", "stripe.com", "paddle.com", "lemonsqueezy.com", "openai.com", "anthropic.com"}
	for _, raw := range items {
		p := raw.(map[string]any)
		names = append(names, p["name"].(string))
		for _, d := range p["from"].([]any) {
			require.Regexp(t, `^[a-z0-9-]+\.[a-z]{2,4}$`, d)
			if assert.NotEmpty(t, d); contains(both, d.(string)) {
				assert.NotEmpty(t, p["says"], "%s writes to everybody: name the words of its business side", d)
			}
		}
	}
	assert.Equal(t, []string{"Apple App Store Connect", "Google Play Console", "Chrome Web Store", "Google Cloud", "Microsoft Partner Center", "Microsoft Azure", "Firefox Add-ons", "Amazon Appstore", "Amazon Web Services", "Shopify App Store", "Atlassian Marketplace", "Steamworks", "npm", "PyPI", "RubyGems", "crates.io", "NuGet", "Docker Hub", "Maven Central", "Cloudflare", "DigitalOcean", "Vercel", "Netlify", "Heroku", "Render", "Fly.io", "Hetzner", "Supabase", "Stripe", "Paddle", "Lemon Squeezy", "Namecheap", "GoDaddy", "Porkbun", "Gandi", "GitHub", "GitLab", "Bitbucket", "Twilio", "SendGrid", "Postmark", "Mailgun", "Resend", "Sentry", "Expo", "OpenAI API", "Anthropic API"}, names)
}

func contains(all []string, s string) bool {
	for _, a := range all {
		if a == s {
			return true
		}
	}
	return false
}

// Email of a listed platform counts without anything else naming it; what the
// same company sends to everybody does not, nor does a look-alike domain.
func TestDailyBrief_AKnownPlatformCountsWhenEmailShowsWorkThere(t *testing.T) {
	t.Parallel()
	doc := loadWorkflowYAML(t, dailyBriefFile)
	known := briefEval(t, mapAt(t, nodeByID(t, doc, "known_platforms"), "outputs")["items"].(string), nil)
	for name, c := range map[string]struct {
		from, subject string
		want          []string
	}{
		"a build processed":      {"App Store Connect <no_reply@email.apple.com>", "Tidepool 1.0 (4) has completed processing", []string{"Apple App Store Connect"}},
		"from a role address":    {"Apple Developer <developer@email.apple.com>", "Welcome to the Apple Developer Program", []string{"Apple App Store Connect"}},
		"a receipt":              {"Apple <no_reply@email.apple.com>", "Your receipt from Apple", nil},
		"a package registry":     {"npm <noreply@npmjs.com>", "Successfully published", []string{"npm"}},
		"a look-alike":           {"npm <noreply@evil-npmjs.com>", "Successfully published", nil},
		"a person at the domain": {"Kim <kim@npmjs.com>", "Lunch", nil},
		"a clinic":               {"Clinic <no-reply@city-clinic.example>", "Your appointment", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			nodes := map[string]any{
				"known_platforms": map[string]any{"items": known},
				"lists":           map[string]any{"mails": []any{map[string]any{"id": "a1", "thread_id": "a1"}}},
				"mail_msgs":       map[string]any{"results": map[string]any{"a1": map[string]any{"ok": true, "from": c.from, "to": "me@home.example", "subject": c.subject, "snippet": ""}}},
			}
			senders := mapAt(t, nodeByID(t, doc, "mail_senders"), "outputs")
			nodes["mail_senders"] = map[string]any{"people": briefEval(t, senders["people"].(string), nodes), "notices": briefEval(t, senders["notices"].(string), nodes)}
			got := briefEval(t, mapAt(t, nodeByID(t, doc, "platforms"), "outputs")["items"].(string), nodes).([]any)
			var names []string
			for _, p := range got {
				names = append(names, p.(map[string]any)["name"].(string))
			}
			assert.Equal(t, c.want, names)
		})
	}
}
