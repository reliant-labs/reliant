package claimcheck_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/reliant-labs/reliant/internal/gtm/claimcheck"
)

var now = time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)

func kinds(ms []claimcheck.Mention) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Kind+":"+m.Text)
	}
	return out
}

func TestExtract(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []string
	}{
		{"price per month", "Services start at $7.25/mo.", []string{"price:$7.25/mo"}},
		{"price per word", "Postgres is $16.40 per month.", []string{"price:$16.40 per month"}},
		{"duration", "Trial deploys last 36 hours, then 10 days.", []string{"duration:36 hours", "duration:10 days"}},
		{"short duration", "Live for 36h.", []string{"duration:36h"}},
		{"free and no account", "Deploy free with no account.", []string{"free:free", "no_account:no account"}},
		{"license", "Acme Studio is Apache-2.0 and Acme Cloud is BSL 1.1.", []string{"license:Apache-2.0", "competitor:placeholder" /* placeholder replaced below */}},
		{"percent and multiplier", "30% better, 3x smaller.", []string{"percent:30%", "multiplier:3x"}},
		{"superlative", "The fastest way to ship.", []string{"superlative:fastest"}},
		{"absolute", "Acme Bot never merges.", []string{"absolute:never"}},
		{"competitor", "Unlike Vercel, we host it.", []string{"competitor:Vercel"}},
		{"version number is not a claim", "Uses Go 1.27 and v2.0.", nil},
		{"small count is not a claim", "Follow these 3 steps.", nil},
		{"urls and fenced code are not prose", "See https://example.com/v2/2026 and\n```\n$5 per month\n```\n", nil},
		{"inline code is read", "Costs `$5 per month` here.", []string{"price:$5 per month"}},
		{"plain prose", "We build tools for people who ship code.", nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "license" {
				tc.want = []string{"license:Apache-2.0", "license:BSL 1.1"}
			}
			got := kinds(claimcheck.Rules{}.Extract(tc.text))
			if !slices.Equal(got, tc.want) {
				t.Fatalf("Extract(%q)\n got %v\nwant %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestExtractTenantCompetitors(t *testing.T) {
	got := kinds(claimcheck.Rules{Competitors: []string{"Acme Deploy"}}.Extract("We outperform Acme Deploy on price."))
	want := []string{"superlative:outperform", "competitor:Acme Deploy"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestExtractContextIsTheSentence(t *testing.T) {
	ms := claimcheck.Rules{}.Extract("Intro line. Trial deploys last 36 hours! Outro.")
	if len(ms) != 1 || ms[0].Context != "Trial deploys last 36 hours!" {
		t.Fatalf("got %+v", ms)
	}
}

func TestExtractContextKeepsDecimalsInsideTheSentence(t *testing.T) {
	ms := claimcheck.Rules{}.Extract("Acme Cloud is BSL 1.1 source-available. It costs $7.25/mo.")
	if len(ms) != 3 {
		t.Fatalf("got %+v", ms)
	}
	for _, m := range ms[:2] {
		if m.Context != "Acme Cloud is BSL 1.1 source-available." {
			t.Errorf("context of %q = %q", m.Text, m.Context)
		}
	}
	if ms[2].Context != "It costs $7.25/mo." {
		t.Errorf("context = %q", ms[2].Context)
	}
}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"  Acme Studio is  Apache-2.0. ": "acme studio is apache-2.0",
		"One FREE Docs site!!":           "one free docs site",
		"a\tb\nc":                        "a b c",
	} {
		if got := claimcheck.Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q want %q", in, got, want)
		}
	}
}

func claim(id, text string, status claimcheck.Status) claimcheck.Claim {
	return claimcheck.Claim{ID: id, Text: text, Status: status}
}

func TestCheck(t *testing.T) {
	overdue := now.Add(-time.Hour)
	future := now.Add(24 * time.Hour)
	registry := []claimcheck.Claim{
		claim("apache", "Acme Studio is open source under the Apache License 2.0", claimcheck.StatusVerified),
		claim("trial", "trial deploys last 36h and are deleted 10 days after that", claimcheck.StatusVerified),
		claim("site", "one free Docs site per workspace", claimcheck.StatusVerified),
		claim("service", "service $7.25/mo", claimcheck.StatusVerified),
		claim("bsl", "Acme Cloud is BSL 1.1 source-available, not OSI open source", claimcheck.StatusVerified),
		claim("merge", "Acme Bot never merges", claimcheck.StatusVerified),
		claim("draft", "Postgres is $15/mo", claimcheck.StatusUnverified),
		claim("old", "cloud machines from $12/mo", claimcheck.StatusRetired),
		{ID: "stale", Text: "the free tier includes 20 GiB of traffic", Status: claimcheck.StatusVerified, RecheckAt: &overdue},
		{ID: "fresh", Text: "credit top-ups carry a 3% service fee", Status: claimcheck.StatusVerified, RecheckAt: &future},
	}
	tests := []struct {
		name   string
		text   string
		kind   claimcheck.FindingKind
		claim  string
		reason string
	}{
		{"verified license", "Acme Studio is Apache-2.0 licensed.", claimcheck.MatchedVerified, "apache", ""},
		{"license spelled differently", "Acme Studio is Apache 2.0.", claimcheck.MatchedVerified, "apache", ""},
		{"open source studio", "Acme Studio is open source.", claimcheck.MatchedVerified, "apache", ""},
		{"verified duration spelled differently", "Trial deploys last 36 hours.", claimcheck.MatchedVerified, "trial", ""},
		{"verified price", "Service is roughly $7.25/mo.", claimcheck.MatchedVerified, "service", ""},
		{"verified free site", "Your first Docs site is free.", claimcheck.MatchedVerified, "site", ""},
		{"verified negation", "Acme Cloud is not open source.", claimcheck.MatchedVerified, "bsl", ""},
		{"verified absolute", "Acme Bot never merges.", claimcheck.MatchedVerified, "merge", ""},
		{"unverified claim", "Postgres is $15/mo.", claimcheck.MatchedUnverified, "draft", claimcheck.ReasonUnverified},
		{"retired claim", "Cloud machines from $12/mo.", claimcheck.MatchedUnverified, "old", claimcheck.ReasonRetired},
		{"recheck overdue", "The free tier includes 20 GiB of traffic.", claimcheck.MatchedUnverified, "stale", claimcheck.ReasonRecheckOverdue},
		{"recheck in the future is fine", "Credit top-ups carry a 3% service fee.", claimcheck.MatchedVerified, "fresh", ""},
		{"unregistered price", "Everything is $99 a month.", claimcheck.UnmatchedRisky, "", ""},
		{"same value, different subject", "Postgres is free.", claimcheck.UnmatchedRisky, "", ""},
		{"affirming what the claim negates", "Acme Cloud is open source.", claimcheck.UnmatchedRisky, "", ""},
		{"unregistered competitor", "Better than Cursor.", claimcheck.UnmatchedRisky, "", ""},
		{"different number", "Trial deploys last 48 hours.", claimcheck.UnmatchedRisky, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := claimcheck.Check(claimcheck.Rules{}, tc.text, registry, now)
			if len(fs) == 0 {
				t.Fatalf("no findings for %q", tc.text)
			}
			f := fs[0]
			if tc.kind == claimcheck.UnmatchedRisky {
				for _, f := range fs {
					if f.Kind != claimcheck.UnmatchedRisky {
						t.Fatalf("%q: %+v, want all unmatched", tc.text, f)
					}
				}
				return
			}
			if f.Kind != tc.kind || f.Claim == nil || f.Claim.ID != tc.claim || f.Reason != tc.reason {
				t.Fatalf("%q: got kind=%s claim=%v reason=%q, want kind=%s claim=%s reason=%q", tc.text, f.Kind, f.Claim, f.Reason, tc.kind, tc.claim, tc.reason)
			}
		})
	}
}

func TestCheckQuotingAClaimDoesNotCoverOtherMentionsInTheSentence(t *testing.T) {
	registry := []claimcheck.Claim{claim("apache", "Acme Studio is Apache-2.0", claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, "Acme Studio is Apache-2.0 and costs $5.", registry, now)
	if !claimcheck.Blocking(fs) {
		t.Fatalf("an unregistered price must block: %+v", fs)
	}
	var price *claimcheck.Finding
	for i := range fs {
		if fs[i].Mention.Text == "$5" {
			price = &fs[i]
		}
	}
	if price == nil || price.Kind != claimcheck.UnmatchedRisky {
		t.Fatalf("the $5 must be unmatched: %+v", fs)
	}
	// Apart from the clause that says more, the quote still vouches.
	fs = claimcheck.Check(claimcheck.Rules{}, "Acme Studio is Apache-2.0. It costs $5.", registry, now)
	if len(fs) != 2 || fs[0].Kind != claimcheck.MatchedVerified || fs[1].Kind != claimcheck.UnmatchedRisky {
		t.Fatalf("got %+v", fs)
	}
}

func TestCheckPolarityIsLocalToTheMention(t *testing.T) {
	for _, tc := range []struct {
		name, text, fact string
	}{
		{"negated then affirmative", "Acme Cloud is not open source, but Acme Studio is open source", "Acme Studio is open source"},
		{"affirmative then negated", "Acme Cloud is open source, but Acme Studio is not open source", "Acme Studio is not open source"},
		{"unrelated negated clause", "Acme Cloud is not proprietary, but Acme Studio is open source", "Acme Studio is open source"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := []claimcheck.Claim{claim("local", tc.fact, claimcheck.StatusVerified)}
			fs := claimcheck.Check(claimcheck.Rules{}, tc.text, reg, now)
			if len(fs) == 0 || fs[len(fs)-1].Kind != claimcheck.MatchedVerified {
				t.Fatalf("local polarity should match: %+v", fs)
			}
			opposite := strings.Replace(tc.fact, "is not", "is", 1)
			if opposite == tc.fact {
				opposite = strings.Replace(tc.fact, "is", "is not", 1)
			}
			reg[0].Text = opposite
			fs = claimcheck.Check(claimcheck.Rules{}, tc.text, reg, now)
			if len(fs) == 0 || fs[len(fs)-1].Kind != claimcheck.UnmatchedRisky {
				t.Fatalf("opposite polarity must not match: %+v", fs)
			}
		})
	}
}

func TestCheckMixedPolarityOccurrences(t *testing.T) {
	reg := []claimcheck.Claim{claim("negative", "Acme Cloud is not open source", claimcheck.StatusVerified)}
	for _, tc := range []struct {
		text     string
		negative int
	}{
		{"Acme Cloud is not open source but is open source", 0},
		{"Acme Cloud is not open source and is open source", 0},
		{"Acme Cloud is not open source (it is open source)", 0},
		{"Acme Cloud is open source (it is not open source)", 1},
	} {
		t.Run(tc.text, func(t *testing.T) {
			fs := claimcheck.Check(claimcheck.Rules{}, tc.text, reg, now)
			if len(fs) != 2 {
				t.Fatalf("want two occurrences, got %+v", fs)
			}
			if fs[tc.negative].Kind != claimcheck.MatchedVerified {
				t.Fatalf("the negative occurrence should match: %+v", fs)
			}
			if fs[1-tc.negative].Kind != claimcheck.UnmatchedRisky || !claimcheck.Blocking(fs) {
				t.Fatalf("the affirmative occurrence must remain unmatched and block: %+v", fs)
			}
		})
	}
}

func TestCheckQuoteDoesNotBypassPolarity(t *testing.T) {
	reg := []claimcheck.Claim{claim("negative", "Acme Cloud is not open source", claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, "Acme Cloud is not open source; it is open source", reg, now)
	if len(fs) != 2 || fs[0].Kind != claimcheck.MatchedVerified || fs[1].Kind != claimcheck.UnmatchedRisky || !claimcheck.Blocking(fs) {
		t.Fatalf("the quote must not cover its opposite: %+v", fs)
	}

	reg[0].Text = "open source"
	fs = claimcheck.Check(claimcheck.Rules{}, "Acme Cloud is not open source", reg, now)
	if len(fs) != 1 || fs[0].Kind != claimcheck.UnmatchedRisky {
		t.Fatalf("a quoted phrase must still agree in polarity: %+v", fs)
	}
}

func TestCheckShortClaimDoesNotCoverUnrelatedSentences(t *testing.T) {
	registry := []claimcheck.Claim{claim("x", "5", claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, "We shipped 15 releases.", registry, now)
	if len(fs) != 1 || fs[0].Kind != claimcheck.UnmatchedRisky {
		t.Fatalf("got %+v", fs)
	}
}

// referenceRegistry is a verified registry for the fictional Acme Cloud
// product.
func referenceRegistry() []claimcheck.Claim {
	texts := []string{
		"Acme Studio is Apache-2.0",
		"trial deploys stay live for 36 hours, then are suspended and deleted 10 days later unless upgraded",
		"Docs sites are free, any number of them, within one team per account",
		"$4 monthly minimum for hosting in a month with usage; a month with no usage is never billed",
		"a hosted service of 0.5 vCPU and 2 GiB is about $6.10/mo, estimated at 720 hours a month",
		"a hosted service of 1 vCPU and 4 GiB is about $12.20/mo, estimated at 720 hours a month",
		"managed Postgres is about $16.40/mo, estimated at 720 hours a month",
		"cloud machines start from $24.90/mo",
		"Acme Cloud is BSL 1.1 source-available, not OSI open source",
		"Acme Bot never merges",
		"Acme Bot's security review inspects source only: it is not a stress test and never contacts or pings servers",
	}
	out := make([]claimcheck.Claim, len(texts))
	for i, t := range texts {
		out[i] = claim("ref", t, claimcheck.StatusVerified)
	}
	return out
}

// Absolutes and look-alike prices must not ride on a reference claim that merely
// shares a word or a number with them.
func TestReferenceClaimsDoNotCoverOverreachingSentences(t *testing.T) {
	reg := referenceRegistry()
	for _, text := range []string{
		"Acme Bot never fails a build.",
		"Our security review never misses a vulnerability.",
		"Docs hosting for every app is free.",
		"Hosting costs $4 a month.",
		"Deleted apps are restored within 10 days.",
		"Acme Bot always merges.",
		"Every Docs site is free.",
		"Unlimited hosting from $24.90/mo.",
	} {
		fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
		if len(fs) == 0 {
			t.Errorf("%q: no mentions found", text)
			continue
		}
		if !claimcheck.Blocking(fs) {
			t.Errorf("%q must block against the reference registry, got %+v", text, fs)
		}
	}
}

// A word-for-word quote vouches for the quoted words and for a sentence that
// adds nothing outside the claim. A tail that extends the claim to something
// else ("and so is Acme Cloud", ", with GPUs included") is not vouched for, with
// or without a comma.
func TestQuotingAClaimDoesNotVouchForWhatTheSentenceAddsToIt(t *testing.T) {
	reg := []claimcheck.Claim{
		claim("apache", "Acme Studio is Apache-2.0", claimcheck.StatusVerified),
		claim("merge", "Acme Bot never merges", claimcheck.StatusVerified),
		claim("site", "One Docs site per workspace is free", claimcheck.StatusVerified),
		claim("gpu", "Cloud machines start from $24.90/mo", claimcheck.StatusVerified),
		claim("bsl", "Acme Cloud is BSL 1.1", claimcheck.StatusVerified),
	}
	for _, text := range []string{
		"Acme Studio is Apache-2.0 and so is Acme Cloud.",
		"Acme Studio is Apache-2.0, and Acme Cloud too.",
		"Acme Bot never merges or touches prod.",
		"One Docs site per workspace is free and so is Postgres.",
		"Cloud machines start from $24.90/mo, with GPUs included.",
	} {
		fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
		if len(fs) == 0 {
			t.Errorf("%q: no mentions found", text)
			continue
		}
		if !claimcheck.Blocking(fs) {
			t.Errorf("%q must block, got %+v", text, fs)
		}
	}
	for _, text := range []string{
		"Acme Studio is Apache-2.0.",
		"Acme Studio is Apache-2.0, Acme Cloud is BSL 1.1.",
		"Acme Bot never merges.",
		"One Docs site per workspace is free.",
		"Cloud machines start from $24.90/mo.",
	} {
		fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
		if len(fs) == 0 || claimcheck.Blocking(fs) {
			t.Errorf("%q should pass, got %+v", text, fs)
		}
	}
}

func TestReferenceClaimsStillCoverTheirOwnFacts(t *testing.T) {
	reg := referenceRegistry()
	for _, text := range []string{
		"Acme Bot never merges.",
		"Docs sites are free, any number of them, within one team per account.",
		"Trial deploys stay live for 36 hours.",
		"Cloud machines start from $24.90/mo.",
		"Acme Cloud is BSL 1.1 source-available, not OSI open source.",
		"Acme Studio is Apache-2.0.",
	} {
		fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
		if len(fs) == 0 || claimcheck.Blocking(fs) {
			t.Errorf("%q should be covered by the reference registry, got %+v", text, fs)
		}
	}
}

func TestExtractInlineCode(t *testing.T) {
	got := kinds(claimcheck.Rules{}.Extract("It is `free` and `never` fails, costs `$99`."))
	want := []string{"free:free", "absolute:never", "price:$99"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

func TestExtractSpelledOutNumbers(t *testing.T) {
	tests := []struct{ text, want string }{
		{"It is ten times faster.", "multiplier:ten times"},
		{"Deploys in five minutes.", "duration:five minutes"},
		{"Works ninety-nine percent of the time.", "percent:ninety-nine percent"},
		{"Costs twenty dollars.", "price:twenty dollars"},
		{"Lasts thirty-six hours.", "duration:thirty-six hours"},
	}
	for _, tc := range tests {
		got := kinds(claimcheck.Rules{}.Extract(tc.text))
		if len(got) != 1 || got[0] != tc.want {
			t.Errorf("%q: got %v want [%s]", tc.text, got, tc.want)
		}
	}
}

func TestSpelledNumbersMatchTheirDigitClaims(t *testing.T) {
	reg := []claimcheck.Claim{
		claim("t", "trial deploys stay live for 36 hours", claimcheck.StatusVerified),
		claim("p", "Acme Cloud never fails 99% of builds", claimcheck.StatusVerified),
	}
	if fs := claimcheck.Check(claimcheck.Rules{}, "Trial deploys stay live for thirty-six hours.", reg, now); claimcheck.Blocking(fs) || len(fs) != 1 {
		t.Fatalf("spelled-out 36 hours should match its claim: %+v", fs)
	}
	if fs := claimcheck.Check(claimcheck.Rules{}, "Trial deploys stay live for thirty hours.", reg, now); !claimcheck.Blocking(fs) {
		t.Fatalf("thirty hours must block: %+v", fs)
	}
}

func TestExtractFalsePositivesDoNotFlag(t *testing.T) {
	for _, text := range []string{
		"We continue to render the page with linear gradients.",
		"Factory settings are restored. Bolt the shelf down.",
		"Follow best practices for the first step.",
		"Most people agree.",
		"Updated Nov 19, 2026 and on 3 March 2026.",
		"Deploy to AWS or Kubernetes.",
		"Feel free to ask.",
		"We run on Vercel.",
		"Use Cursor daily.",
	} {
		if got := kinds(claimcheck.Rules{}.Extract(text)); len(got) != 0 {
			t.Errorf("%q should not flag, got %v", text, got)
		}
	}
}

func TestExtractStillFlagsComparisons(t *testing.T) {
	for _, text := range []string{
		"Better than Vercel.",
		"Cheaper than Heroku for small apps.",
		"Cursor vs Windsurf.",
		"An alternative to Netlify.",
	} {
		found := false
		for _, m := range (claimcheck.Rules{}).Extract(text) {
			if m.Kind == claimcheck.KindCompetitor {
				found = true
			}
		}
		if !found {
			t.Errorf("%q should flag a competitor", text)
		}
	}
	// "the best" and "the first ever" still flag.
	for _, text := range []string{"The best deploy tool.", "The first ever agent host.", "Most reliable host."} {
		if got := kinds(claimcheck.Rules{}.Extract(text)); len(got) == 0 {
			t.Errorf("%q should flag a superlative", text)
		}
	}
}

func TestCheckLargeUnbrokenInputHasBoundedContexts(t *testing.T) {
	chunk := "we ship 10x faster and it is free for every app and costs $99 per month with never any limits "
	text := strings.Repeat(chunk, 300) // ~28 KB, no sentence break
	mentions := (claimcheck.Rules{}).Extract(text)
	if len(mentions) != 4*300 {
		t.Fatalf("got %d mentions, want %d", len(mentions), 4*300)
	}
	for _, m := range mentions {
		// The matcher must not process the entire unbroken input per mention.
		// Allow the mention and its trimmed trailing whitespace as well as the window.
		if len(m.Context) > 324+len(m.Text) {
			t.Fatalf("unbounded context: %d bytes for %q", len(m.Context), m.Text)
		}
		if len(m.Siblings) > len(m.Context) {
			t.Fatalf("unbounded siblings: %d for %d-byte context", len(m.Siblings), len(m.Context))
		}
	}
	fs := claimcheck.Match(claimcheck.Rules{}, mentions, referenceRegistry(), now)
	if len(fs) != len(mentions) || !claimcheck.Blocking(fs) {
		t.Fatalf("expected a finding for every mention and at least one blocking finding; got %d", len(fs))
	}
}

// BenchmarkCheckLargeUnbrokenInput tracks runtime separately from the
// deterministic bounded-context test, without a CI wall-clock deadline.
func BenchmarkCheckLargeUnbrokenInput(b *testing.B) {
	text := strings.Repeat("we ship 10x faster and it is free for every app and costs $99 per month with never any limits ", 300)
	reg := referenceRegistry()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		claimcheck.Check(claimcheck.Rules{}, text, reg, now)
	}
}

func TestCheckVerifiedOutranksStaleDuplicate(t *testing.T) {
	registry := []claimcheck.Claim{
		claim("old", "Acme Studio is Apache-2.0", claimcheck.StatusUnverified),
		claim("new", "Acme Studio is Apache-2.0 licensed", claimcheck.StatusVerified),
	}
	fs := claimcheck.Check(claimcheck.Rules{}, "Acme Studio is Apache-2.0.", registry, now)
	if len(fs) != 1 || fs[0].Kind != claimcheck.MatchedVerified || fs[0].Claim.ID != "new" {
		t.Fatalf("got %+v", fs)
	}
}

func TestBlocking(t *testing.T) {
	registry := []claimcheck.Claim{claim("apache", "Acme Studio is Apache-2.0", claimcheck.StatusVerified)}
	if claimcheck.Blocking(claimcheck.Check(claimcheck.Rules{}, "Acme Studio is Apache-2.0.", registry, now)) {
		t.Fatal("a fully verified asset must not block")
	}
	if !claimcheck.Blocking(claimcheck.Check(claimcheck.Rules{}, "Acme Studio is Apache-2.0 and costs $5.", registry, now)) {
		t.Fatal("an unmatched price must block")
	}
	if claimcheck.Blocking(nil) {
		t.Fatal("no findings must not block")
	}
}

// A mention whose negation scope cannot be decided is UnmatchedRisky with its
// own reason; one that is merely unmatched has none.
func TestCheckAmbiguousNegationReason(t *testing.T) {
	reg := []claimcheck.Claim{claim("p", "Acme Cloud is not free and open source", claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, "Acme Cloud is not free and open source", reg, now)
	if len(fs) != 2 || fs[1].Kind != claimcheck.UnmatchedRisky || fs[1].Reason != claimcheck.ReasonAmbiguousNegation {
		t.Fatalf("got %+v, want the second finding unmatched_risky with reason %q", fs, claimcheck.ReasonAmbiguousNegation)
	}
	// The web shows the reason as written: plain words, like "recheck overdue".
	if fs[1].Reason != "ambiguous negation" {
		t.Fatalf("reason %q, want plain words", fs[1].Reason)
	}
	if fs[0].Kind != claimcheck.MatchedVerified || fs[0].Reason != "" {
		t.Fatalf("got %+v, want the first finding matched_verified with no reason", fs[0])
	}
	fs = claimcheck.Check(claimcheck.Rules{}, "Acme Cloud is open source.", nil, now)
	if len(fs) != 1 || fs[0].Kind != claimcheck.UnmatchedRisky || fs[0].Reason != "" {
		t.Fatalf("an unambiguous unmatched mention: got %+v, want no reason", fs)
	}
}

// Affirmative "not only" is not a negator even past a comma, where the clause
// guard (which reads only the mention's own segment) cannot see it. Without
// negates' "not only" exclusion the backward scan would reach "not", the
// mention would be ambiguous, and the claim quoting the sentence would
// register no polarity: blocked.
func TestCheckNotOnlyAcrossACommaIsAffirmative(t *testing.T) {
	const text = "Acme Cloud is not only fast, free for everyone."
	reg := []claimcheck.Claim{claim("free", text, claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
	if len(fs) != 1 || fs[0].Kind != claimcheck.MatchedVerified || fs[0].Claim == nil || fs[0].Claim.ID != "free" {
		t.Fatalf("got %+v, want one matched_verified finding on claim free", fs)
	}
}

// Negation is scoped to the mention's own proposition. A negator in a
// neighbouring proposition never flips the mention, and a scope that cannot be
// decided is not vouched for.
func TestCheckNegationScopeIsPerProposition(t *testing.T) {
	neg := []claimcheck.Claim{claim("neg", "Acme Cloud is not open source", claimcheck.StatusVerified)}
	pos := []claimcheck.Claim{claim("pos", "Acme Cloud is open source", claimcheck.StatusVerified)}
	for _, tc := range []struct {
		name string
		text string
		reg  []claimcheck.Claim
		// want is the kind of each finding, in order.
		want []claimcheck.FindingKind
	}{
		{"affirmative after but", "Acme Cloud is not open source but is open source", neg, []claimcheck.FindingKind{claimcheck.MatchedVerified, claimcheck.UnmatchedRisky}},
		{"affirmative after semicolon", "Acme Cloud is not open source; Acme Cloud is open source", neg, []claimcheck.FindingKind{claimcheck.MatchedVerified, claimcheck.UnmatchedRisky}},
		{"contraction then although", "Acme Cloud isn't open source, although Acme Cloud is open source", neg, []claimcheck.FindingKind{claimcheck.MatchedVerified, claimcheck.UnmatchedRisky}},
		{"negated after yet", "Acme Cloud is open source, yet Acme Cloud is not open source", pos, []claimcheck.FindingKind{claimcheck.MatchedVerified, claimcheck.UnmatchedRisky}},
		{"negated after while", "Acme Cloud is open source, while Acme Studio is not open source", pos, []claimcheck.FindingKind{claimcheck.MatchedVerified, claimcheck.UnmatchedRisky}},
		{"negated after and", "Acme Cloud is open source and Acme Studio is not open source", pos, []claimcheck.FindingKind{claimcheck.MatchedVerified, claimcheck.UnmatchedRisky}},
		{"affirmative after and new verb", "Acme Cloud is not open source and it is open source", neg, []claimcheck.FindingKind{claimcheck.MatchedVerified, claimcheck.UnmatchedRisky}},
		{"negator after the mention in another proposition", "Acme Cloud is open source and not proprietary", neg, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"negator after though", "Acme Cloud is open source though not free", neg, []claimcheck.FindingKind{claimcheck.UnmatchedRisky, claimcheck.UnmatchedRisky}},
		{"negator after however", "Acme Cloud is open source however not free", neg, []claimcheck.FindingKind{claimcheck.UnmatchedRisky, claimcheck.UnmatchedRisky}},
		{"other negative contractions negate", "Acme Cloud wasn't open source.", pos, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"aren't negates", "Acme Cloud aren't open source.", pos, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"plain negated", "Acme Cloud is not open source.", neg, []claimcheck.FindingKind{claimcheck.MatchedVerified}},
		{"plain negated contraction", "Acme Cloud isn't open source.", neg, []claimcheck.FindingKind{claimcheck.MatchedVerified}},
		{"plain affirmative", "Acme Cloud is open source.", pos, []claimcheck.FindingKind{claimcheck.MatchedVerified}},
		{"plain affirmative against negated claim", "Acme Cloud is open source.", neg, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"not only is affirmative", "Acme Cloud is not only open source but also proprietary", neg, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"not only with parenthetical modifier", "Acme Cloud is not, in fact, only open source but also proprietary", neg, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"not only with unpunctuated modifier", "Acme Cloud is not just only open source but also proprietary", neg, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"not only with punctuation", "Acme Cloud is not, only open source but also proprietary", neg, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"not only is never approved on a negator alone", "Acme Cloud is not only open source", pos, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"not only claim does not cover negation", "Acme Cloud is not open source", []claimcheck.Claim{claim("affirmative", "Acme Cloud is not only open source", claimcheck.StatusVerified)}, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"plain negated against affirmative claim", "Acme Cloud is not open source.", pos, []claimcheck.FindingKind{claimcheck.UnmatchedRisky}},
		{"negation scope across and or is ambiguous", "Acme Cloud is not free and open source", []claimcheck.Claim{claim("p", "Acme Cloud is not free and open source", claimcheck.StatusVerified)}, []claimcheck.FindingKind{claimcheck.MatchedVerified, claimcheck.UnmatchedRisky}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := claimcheck.Check(claimcheck.Rules{}, tc.text, tc.reg, now)
			var got []claimcheck.FindingKind
			for _, f := range fs {
				got = append(got, f.Kind)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("%q: got %v want %v (%+v)", tc.text, got, tc.want, fs)
			}
			if tc.want[len(tc.want)-1] == claimcheck.UnmatchedRisky && !claimcheck.Blocking(fs) {
				t.Fatalf("%q must block", tc.text)
			}
		})
	}
}

func TestCheckNegatedPropositionDoesNotNegateItsNeighbour(t *testing.T) {
	// "X is A and not B" against a verified "X is not B": A is its own
	// affirmative proposition and is never covered by the negated claim.
	// Whatever the verdict on B, the asset must block.
	reg := []claimcheck.Claim{claim("gpl", "Acme Studio is not GPL", claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, "Acme Studio is MIT and not GPL", reg, now)
	if len(fs) != 2 || !claimcheck.Blocking(fs) {
		t.Fatalf("got %+v", fs)
	}
	for _, f := range fs {
		if f.Mention.Text == "MIT" && f.Kind != claimcheck.UnmatchedRisky {
			t.Errorf("MIT must be unmatched: %+v", f)
		}
	}
	// The negated mention is not covered by an affirmative claim either.
	reg = []claimcheck.Claim{claim("both", "Acme Studio is MIT and GPL", claimcheck.StatusVerified)}
	fs = claimcheck.Check(claimcheck.Rules{}, "Acme Studio is MIT and not GPL", reg, now)
	if !claimcheck.Blocking(fs) {
		t.Fatalf("negated GPL must not ride on an affirmative claim: %+v", fs)
	}
	for _, f := range fs {
		if f.Mention.Text == "GPL" && f.Kind != claimcheck.UnmatchedRisky {
			t.Errorf("GPL must be unmatched: %+v", f)
		}
	}
	// A claim that states the whole proposition vouches for it.
	reg = []claimcheck.Claim{claim("whole", "Acme Studio is MIT and not GPL", claimcheck.StatusVerified)}
	if fs := claimcheck.Check(claimcheck.Rules{}, "Acme Studio is MIT and not GPL", reg, now); len(fs) != 2 || claimcheck.Blocking(fs) {
		t.Fatalf("a verbatim quote of both propositions should pass: %+v", fs)
	}
}

func TestCheckNegationDoesNotCrossBracketsOrDashes(t *testing.T) {
	reg := []claimcheck.Claim{claim("neg", "Acme Cloud is not open source", claimcheck.StatusVerified)}
	for _, text := range []string{
		"Acme Cloud is not open source (it is open source)",
		"Acme Cloud is not open source - it is open source",
		"Acme Cloud is not open source: it is open source",
		"Acme Cloud is not open source \u2014 it is open source",
	} {
		fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
		if len(fs) != 2 || fs[0].Kind != claimcheck.MatchedVerified || fs[1].Kind != claimcheck.UnmatchedRisky || !claimcheck.Blocking(fs) {
			t.Errorf("%q: got %+v", text, fs)
		}
	}
}

// A bracket, colon or dash between a negator and the mention never hides the
// negator: the mention is not approved against either polarity.
func TestCheckNegationAcrossBracketsColonsAndDashesIsNotApproved(t *testing.T) {
	for _, tc := range []struct{ text, fact string }{
		{"Acme Cloud is not (as of today) open source.", "Acme Cloud is open source"},
		{"Acme Studio is not (currently) free.", "Acme Studio is free"},
		{"Acme Studio is not (today) Apache-2.0.", "Acme Studio is Apache-2.0"},
		{"Acme Cloud is not: open source.", "Acme Cloud is open source"},
		{"Acme Cloud is not [as of today] open source.", "Acme Cloud is open source"},
		{"Acme Cloud is not - open source.", "Acme Cloud is open source"},
		{"Acme Cloud is not \u2014 open source.", "Acme Cloud is open source"},
		{"Acme Cloud is not \u2013 open source.", "Acme Cloud is open source"},
		{"Acme Cloud is not (as of today) open source.", "Acme Cloud is not open source"},
		{"Acme Cloud is not: open source.", "Acme Cloud is not open source"},
	} {
		reg := []claimcheck.Claim{claim("f", tc.fact, claimcheck.StatusVerified)}
		fs := claimcheck.Check(claimcheck.Rules{}, tc.text, reg, now)
		if len(fs) == 0 || !claimcheck.Blocking(fs) {
			t.Errorf("%q against %q must not be approved: %+v", tc.text, tc.fact, fs)
		}
	}
}

// A claim of several sentences keeps each mention's own context; it neither
// panics nor lets the affirmative sentence ride on the negated claim.
func TestCheckMultiSentenceClaim(t *testing.T) {
	reg := []claimcheck.Claim{claim("lic", "Licensing. Acme Cloud is not open source.", claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, "Acme Cloud is open source.", reg, now)
	if len(fs) != 1 || fs[0].Kind != claimcheck.UnmatchedRisky {
		t.Fatalf("the affirmative must be flagged against a negated claim: %+v", fs)
	}
	fs = claimcheck.Check(claimcheck.Rules{}, "Acme Cloud is not open source.", reg, now)
	if len(fs) != 1 || fs[0].Kind != claimcheck.MatchedVerified {
		t.Fatalf("the negated sentence should match its claim: %+v", fs)
	}
}

// M1: an ambiguous text mention is not matched even when an unambiguous
// affirmative claim covers every word around it.
func TestCheckAmbiguousTextMentionIsNotMatched(t *testing.T) {
	reg := []claimcheck.Claim{claim("pos", "Acme Cloud is open source", claimcheck.StatusVerified)}
	for _, text := range []string{
		"Acme Cloud is not (today) open source.",
		"Acme Cloud is not, open source.",
	} {
		fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
		if len(fs) != 1 || fs[0].Kind != claimcheck.UnmatchedRisky {
			t.Errorf("%q: an ambiguous mention must not match: %+v", text, fs)
		}
	}
}

// M5: an ambiguous claim mention registers no polarity, so it cannot back a
// plain sentence either.
func TestCheckAmbiguousClaimDoesNotBackAPlainSentence(t *testing.T) {
	reg := []claimcheck.Claim{claim("amb", "Acme Cloud is not free and open source", claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, "Acme Cloud is open source.", reg, now)
	if len(fs) != 1 || fs[0].Kind != claimcheck.UnmatchedRisky {
		t.Fatalf("got %+v", fs)
	}
}

// M4 and M12: a negator after the mention, in its own segment, is never read
// as an affirmative. The Check-level guard also rejects these (the clause-wide
// comparison), so TestNegationScope pins the scope function itself.
func TestCheckNegatorAfterTheMentionIsNotApproved(t *testing.T) {
	reg := []claimcheck.Claim{claim("pos", "Acme Cloud is open source", claimcheck.StatusVerified)}
	for _, text := range []string{
		"Acme Cloud is open source not free",
		"Acme Cloud is open source never",
		"Acme Cloud is open source isn't",
	} {
		fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
		for _, f := range fs {
			if f.Mention.Text == "open source" && f.Kind == claimcheck.MatchedVerified {
				t.Errorf("%q: an after-mention negator must not be approved: %+v", text, f)
			}
		}
	}
}

// M10: a part of the sentence that opens its own verb phrase is its own
// proposition, so an earlier negator does not make it ambiguous.
func TestCheckNewVerbPhraseIsItsOwnProposition(t *testing.T) {
	reg := []claimcheck.Claim{claim("pos", "Acme Cloud is open source", claimcheck.StatusVerified)}
	for _, text := range []string{
		"Acme Cloud is not open source and it is open source",
		"Acme Cloud is not open source, it is open source",
	} {
		fs := claimcheck.Check(claimcheck.Rules{}, text, reg, now)
		if len(fs) != 2 || fs[0].Kind != claimcheck.UnmatchedRisky || fs[1].Kind != claimcheck.MatchedVerified {
			t.Errorf("%q: got %+v", text, fs)
		}
	}
}

// A mention that carries its own negator is not made ambiguous by an earlier
// negator across a comma or "and".
func TestCheckListOfNegatedAbsolutes(t *testing.T) {
	reg := []claimcheck.Claim{claim("bot", "Acme Bot never merges, never pushes and never deploys", claimcheck.StatusVerified)}
	fs := claimcheck.Check(claimcheck.Rules{}, "Acme Bot never merges, never pushes and never deploys.", reg, now)
	if len(fs) != 3 || claimcheck.Blocking(fs) {
		t.Fatalf("a verbatim list should pass: %+v", fs)
	}
	fs = claimcheck.Check(claimcheck.Rules{}, "Acme Bot never merges without your approval.", reg, now)
	if !claimcheck.Blocking(fs) {
		t.Fatalf("a hedged absolute must stay flagged: %+v", fs)
	}
}

// The acceptance matrix: each claim class against each registry status. A
// SOURCED fact backs a first-party claim and nothing else; a VERIFIED one
// backs every class; anything else blocks.
func TestMatch_ClassByStatus(t *testing.T) {
	cases := []struct {
		class claimcheck.ClaimClass
		text  string
		claim string
	}{
		{claimcheck.ClassFirstParty, "Hosting costs $5 a month.", "Hosting costs $5 a month."},
		{claimcheck.ClassFirstParty, "Acme Studio is Apache-2.0 licensed.", "Acme Studio is Apache-2.0 licensed."},
		{claimcheck.ClassFirstParty, "Deploys finish in 36 hours.", "Deploys finish in 36 hours."},
		{claimcheck.ClassFirstParty, "Acme works with Kubernetes and is free.", "Acme works with Kubernetes and is free."},
		{claimcheck.ClassComparison, "Acme is the fastest way to ship.", "Acme is the fastest way to ship."},
		{claimcheck.ClassComparison, "Unlike Vercel, Acme hosts databases.", "Unlike Vercel, Acme hosts databases."},
		{claimcheck.ClassComparison, "Vercel takes 10 minutes to deploy.", "Vercel takes 10 minutes to deploy."},
		{claimcheck.ClassCustomer, "Trusted by 500 teams.", "Trusted by 500 teams."},
		{claimcheck.ClassCustomer, "Acme cuts build time by 40%.", "Acme cuts build time by 40%."},
		{claimcheck.ClassThirdParty, "According to a survey, 70% of teams deploy weekly.", "According to a survey, 70% of teams deploy weekly."},
		// First-party quantities: a product unit in a limit frame, a size, a price on our plan.
		{claimcheck.ClassFirstParty, "The Pro plan supports 50 concurrent builds.", "The Pro plan supports 50 concurrent builds."},
		{claimcheck.ClassFirstParty, "Uploads hold up to 10 GB.", "Uploads hold up to 10 GB."},
		{claimcheck.ClassFirstParty, "The Pro plan costs $20/month.", "The Pro plan costs $20/month."},
		{claimcheck.ClassFirstParty, "The free plan includes 3 projects.", "The free plan includes 3 projects."},
		// Fail closed: none of these is backed by a SOURCED fact, only a verified one.
		{claimcheck.ClassCustomer, "Over 10,000 developers ship with Acme.", "Over 10,000 developers ship with Acme."},
		{claimcheck.ClassCustomer, "500 companies rely on Acme.", "500 companies rely on Acme."},
		{claimcheck.ClassCustomer, "Acme powers 2,000 startups.", "Acme powers 2,000 startups."},
		{claimcheck.ClassCustomer, "More than 1,200 teams deploy on Acme every day.", "More than 1,200 teams deploy on Acme every day."},
		{claimcheck.ClassCustomer, "Half of the Fortune 500 run on Acme.", "Half of the Fortune 500 run on Acme."},
		{claimcheck.ClassComparison, "Acme replaces Jenkins for 800 teams.", "Acme replaces Jenkins for 800 teams."},
		{claimcheck.ClassCustomer, "Builds are 40% shorter with Acme.", "Builds are 40% shorter with Acme."},
		{claimcheck.ClassCustomer, "Teams ship 5x more often.", "Teams ship 5x more often."},
		{claimcheck.ClassComparison, "Unlike Render, deploys take 2 minutes.", "Unlike Render, deploys take 2 minutes."},
		{claimcheck.ClassComparison, "Compared to Northflank, builds finish in 90 seconds.", "Compared to Northflank, builds finish in 90 seconds."},
		{claimcheck.ClassThirdParty, "Render charges $25/mo for the same plan.", "Render charges $25/mo for the same plan."},
		{claimcheck.ClassUnqualified, "Uptime is 99.9%.", "Uptime is 99.9%."},
		{claimcheck.ClassUnqualified, "Acme handles 40,000 a day.", "Acme handles 40,000 a day."},
		// A quantity said of anything but our products is someone else's, whatever its unit.
		{claimcheck.ClassThirdParty, "Render takes 10 minutes to deploy.", "Render takes 10 minutes to deploy."},
		{claimcheck.ClassThirdParty, "Render is free.", "Render is free."},
		{claimcheck.ClassThirdParty, "Render requires no account.", "Render requires no account."},
		{claimcheck.ClassThirdParty, "Render is Apache-2.0 licensed.", "Render is Apache-2.0 licensed."},
		{claimcheck.ClassThirdParty, "Northflank builds take 12 minutes.", "Northflank builds take 12 minutes."},
		{claimcheck.ClassThirdParty, "Competitor X limits builds to 45 minutes.", "Competitor X limits builds to 45 minutes."},
		{claimcheck.ClassThirdParty, "Render's free tier sleeps after 15 minutes.", "Render's free tier sleeps after 15 minutes."},
		{claimcheck.ClassThirdParty, "Northflank's Pro plan is $20/mo.", "Northflank's Pro plan is $20/mo."},
		{claimcheck.ClassThirdParty, "On Render, hosting is $25/mo.", "On Render, hosting is $25/mo."},
		{claimcheck.ClassThirdParty, "Render's plan is $25 per month.", "Render's plan is $25 per month."},
		{claimcheck.ClassThirdParty, "Fly users pay $30/mo for this.", "Fly users pay $30/mo for this."},
		// Ours, by name or by a generic own subject.
		{claimcheck.ClassFirstParty, "Acme costs $20/mo.", "Acme costs $20/mo."},
		{claimcheck.ClassFirstParty, "Acme Cloud costs $20 per month.", "Acme Cloud costs $20 per month."},
		{claimcheck.ClassFirstParty, "Deploys in under 60 seconds.", "Deploys in under 60 seconds."},
		{claimcheck.ClassFirstParty, "The free plan includes 25 projects.", "The free plan includes 25 projects."},
		// "more than" is a quantity, not a comparison; "faster than" still compares.
		{claimcheck.ClassFirstParty, "Acme supports more than 50 integrations.", "Acme supports more than 50 integrations."},
		{claimcheck.ClassComparison, "Deploys take 2 minutes, faster than before.", "Deploys take 2 minutes, faster than before."},
		// A certification is an auditor's word, not the product's.
		{claimcheck.ClassThirdParty, "Acme is SOC 2 Type II certified.", "Acme is SOC 2 Type II certified."},
		{claimcheck.ClassThirdParty, "Acme Cloud is HIPAA compliant and ISO 27001 certified.", "Acme Cloud is HIPAA compliant and ISO 27001 certified."},
		// An all-caps name off the competitor lists is a name; a unit or an acronym is not.
		{claimcheck.ClassThirdParty, "IBM charges $99/mo.", "IBM charges $99/mo."},
		{claimcheck.ClassThirdParty, "OVH is open source.", "OVH is open source."},
		{claimcheck.ClassThirdParty, "OVH charges €3 per month.", "OVH charges €3 per month."},
		{claimcheck.ClassThirdParty, "SAP takes 10 minutes to deploy.", "SAP takes 10 minutes to deploy."},
		{claimcheck.ClassThirdParty, "HPE is free.", "HPE is free."},
		{claimcheck.ClassFirstParty, "Uploads hold up to 10 GB in the EU region.", "Uploads hold up to 10 GB in the EU region."},
		{claimcheck.ClassFirstParty, "The REST API allows 100 requests per second.", "The REST API allows 100 requests per second."},
		{claimcheck.ClassFirstParty, "TLS certificates are free.", "TLS certificates are free."},
		{claimcheck.ClassFirstParty, "Use the API for free.", "Use the API for free."},
		// A name is a name in any script.
		{claimcheck.ClassThirdParty, "Österreich Hosting costs €5 a month.", "Österreich Hosting costs €5 a month."},
		{claimcheck.ClassThirdParty, "Übercloud is free.", "Übercloud is free."},
		// Calls to action and sentence starters are not names.
		{claimcheck.ClassFirstParty, "Get started for free.", "Get started for free."},
		{claimcheck.ClassFirstParty, "Start for free.", "Start for free."},
		{claimcheck.ClassFirstParty, "Try it free.", "Try it free."},
		{claimcheck.ClassFirstParty, "Always free for students.", "Always free for students."},
		{claimcheck.ClassFirstParty, "Sign up for free.", "Sign up for free."},
		{claimcheck.ClassFirstParty, "Self-hosting is free.", "Self-hosting is free."},
		{claimcheck.ClassFirstParty, "Single sign-on is free.", "Single sign-on is free."},
		{claimcheck.ClassFirstParty, "Custom domains are free.", "Custom domains are free."},
		{claimcheck.ClassFirstParty, "Cron jobs run every 1 minute.", "Cron jobs run every 1 minute."},
		{claimcheck.ClassFirstParty, "Roll back a deploy in 30 seconds.", "Roll back a deploy in 30 seconds."},
		{claimcheck.ClassFirstParty, "Bills are $10 per seat each month.", "Bills are $10 per seat each month."},
		// Every licence in the sentence is set aside, not only the mention's own.
		{claimcheck.ClassFirstParty, "Open source, MIT licensed.", "Open source, MIT licensed."},
		{claimcheck.ClassFirstParty, "Licensed under MIT.", "Licensed under MIT."},
		{claimcheck.ClassFirstParty, "Acme is free and Apache-2.0 licensed.", "Acme is free and Apache-2.0 licensed."},
		{claimcheck.ClassThirdParty, "IBM Cloud is open source.", "IBM Cloud is open source."},
		// Each part of a hyphenated word is its own: an own word before a name hides nothing.
		{claimcheck.ClassThirdParty, "Self-Render is free.", "Self-Render is free."},
		{claimcheck.ClassThirdParty, "Get-Render is free.", "Get-Render is free."},
		{claimcheck.ClassThirdParty, "Single-Northflank is free.", "Single-Northflank is free."},
		{claimcheck.ClassThirdParty, "Custom-Render hosting costs $5/mo.", "Custom-Render hosting costs $5/mo."},
		{claimcheck.ClassFirstParty, "Single-sign-on is free.", "Single-sign-on is free."},
		// Mixed case is a name; a trailing version is stripped only off a real acronym.
		{claimcheck.ClassThirdParty, "OVHcloud is free.", "OVHcloud is free."},
		{claimcheck.ClassThirdParty, "OVHcloud charges $5/mo.", "OVHcloud charges $5/mo."},
		{claimcheck.ClassThirdParty, "AWSome is free.", "AWSome is free."},
		{claimcheck.ClassThirdParty, "GPT-4o is free.", "GPT-4o is free."},
		{claimcheck.ClassThirdParty, "AI21 is free.", "AI21 is free."},
		{claimcheck.ClassThirdParty, "AI21 charges $5/mo.", "AI21 charges $5/mo."},
		{claimcheck.ClassThirdParty, "ARM charges $5/mo.", "ARM charges $5/mo."},
		{claimcheck.ClassFirstParty, "The APIs allow 100 requests per second.", "The APIs allow 100 requests per second."},
		{claimcheck.ClassFirstParty, "Each plan includes 50 HTTP2 requests.", "Each plan includes 50 HTTP2 requests."},
	}
	want := map[claimcheck.Status]func(claimcheck.ClaimClass) claimcheck.FindingKind{
		claimcheck.StatusVerified: func(claimcheck.ClaimClass) claimcheck.FindingKind { return claimcheck.MatchedVerified },
		claimcheck.StatusSourced: func(c claimcheck.ClaimClass) claimcheck.FindingKind {
			if c == claimcheck.ClassFirstParty {
				return claimcheck.MatchedSourced
			}
			return claimcheck.MatchedUnverified
		},
		claimcheck.StatusUnverified: func(claimcheck.ClaimClass) claimcheck.FindingKind { return claimcheck.MatchedUnverified },
		claimcheck.StatusRetired:    func(claimcheck.ClaimClass) claimcheck.FindingKind { return claimcheck.MatchedUnverified },
	}
	ex := claimcheck.Rules{Products: []string{"Acme", "Acme Cloud", "Acme Studio"}}
	for _, tc := range cases {
		for status, kind := range want {
			t.Run(string(tc.class)+"/"+string(status)+"/"+tc.text, func(t *testing.T) {
				fs := claimcheck.Check(ex, tc.text, []claimcheck.Claim{{ID: "c1", Text: tc.claim, Status: status}}, now)
				if len(fs) == 0 {
					t.Fatalf("no mention found in %q", tc.text)
				}
				for _, f := range fs {
					if f.Class != tc.class {
						t.Errorf("%q: class %q, want %q", f.Mention.Text, f.Class, tc.class)
					}
					if f.Kind != kind(tc.class) {
						t.Errorf("%q: kind %q, want %q (reason %q)", f.Mention.Text, f.Kind, kind(tc.class), f.Reason)
					}
					if blocks := f.Kind != claimcheck.MatchedVerified && f.Kind != claimcheck.MatchedSourced; f.Blocking() != blocks {
						t.Errorf("%q: blocking %v", f.Mention.Text, f.Blocking())
					}
					if status == claimcheck.StatusSourced && tc.class != claimcheck.ClassFirstParty &&
						f.Reason != claimcheck.ReasonSourcedInsufficient(tc.class) {
						t.Errorf("%q: reason %q", f.Mention.Text, f.Reason)
					}
				}
			})
		}
	}
	t.Run("a feature or an integration names no quantity, so never blocks", func(t *testing.T) {
		for _, text := range []string{"Acme supports SSO.", "Acme works with GitHub."} {
			if fs := claimcheck.Check(ex, text, nil, now); claimcheck.Blocking(fs) {
				t.Errorf("%q blocks: %+v", text, fs)
			}
		}
	})
	t.Run("the tenant's competitor names make a quantity a comparison", func(t *testing.T) {
		text := "Northpole deploys in 2 minutes."
		claims := []claimcheck.Claim{{ID: "c1", Text: text, Status: claimcheck.StatusSourced}}
		if fs := claimcheck.Check(ex, text, claims, now); len(fs) != 1 || fs[0].Class != claimcheck.ClassThirdParty || !fs[0].Blocking() {
			t.Fatalf("a name that is not ours fails closed: %+v", fs)
		}
		fs := claimcheck.Check(claimcheck.Rules{Competitors: []string{"Northpole"}}, text, claims, now)
		if len(fs) != 1 || fs[0].Class != claimcheck.ClassComparison || !fs[0].Blocking() {
			t.Fatalf("with the name: %+v", fs)
		}
	})
	t.Run("with no product names, our own name fails closed too", func(t *testing.T) {
		for _, text := range []string{"Acme costs $20/mo.", "Acme Cloud costs $20 per month."} {
			fs := claimcheck.Check(claimcheck.Rules{}, text, []claimcheck.Claim{{ID: "c1", Text: text, Status: claimcheck.StatusSourced}}, now)
			if len(fs) != 1 || fs[0].Class != claimcheck.ClassThirdParty || !fs[0].Blocking() {
				t.Errorf("%q: %+v", text, fs)
			}
		}
		fs := claimcheck.Check(claimcheck.Rules{}, "Deploys in under 60 seconds.", []claimcheck.Claim{{ID: "c1", Text: "Deploys in under 60 seconds.", Status: claimcheck.StatusSourced}}, now)
		if len(fs) != 1 || fs[0].Kind != claimcheck.MatchedSourced {
			t.Errorf("a generic own subject needs no name: %+v", fs)
		}
	})
	t.Run("a certification mention is its own kind", func(t *testing.T) {
		for _, text := range []string{"SOC 2", "SOC2", "ISO 27001", "HIPAA", "GDPR", "PCI DSS", "FedRAMP"} {
			ms := claimcheck.Rules{}.Extract("Acme is " + text + " compliant.")
			if len(ms) != 1 || ms[0].Kind != claimcheck.KindCertification || ms[0].Text != text {
				t.Errorf("%q: %+v", text, ms)
			}
		}
	})
	t.Run("a sourced fact whose source was revoked says so, and blocks", func(t *testing.T) {
		fs := claimcheck.Check(ex, "Hosting costs $5 a month.", []claimcheck.Claim{
			{ID: "c1", Text: "Hosting costs $5 a month.", Status: claimcheck.StatusSourced, SourceRevoked: true},
		}, now)
		if len(fs) != 1 || fs[0].Kind != claimcheck.MatchedUnverified || fs[0].Reason != claimcheck.ReasonSourceRevoked || !fs[0].Blocking() {
			t.Fatalf("got %+v", fs)
		}
	})
	t.Run("a registry comparison is a comparison whatever the text", func(t *testing.T) {
		fs := claimcheck.Check(ex, "Hosting costs $5 a month.", []claimcheck.Claim{
			{ID: "c1", Text: "Hosting costs $5 a month.", Status: claimcheck.StatusSourced, Class: claimcheck.ClassComparison},
		}, now)
		if len(fs) != 1 || fs[0].Kind != claimcheck.MatchedUnverified || fs[0].Class != claimcheck.ClassComparison {
			t.Fatalf("got %+v", fs)
		}
	})
	t.Run("a verified duplicate outranks a sourced one", func(t *testing.T) {
		fs := claimcheck.Check(ex, "Hosting costs $5 a month.", []claimcheck.Claim{
			{ID: "s", Text: "Hosting costs $5 a month.", Status: claimcheck.StatusSourced},
			{ID: "v", Text: "Hosting costs $5 a month.", Status: claimcheck.StatusVerified},
		}, now)
		if len(fs) != 1 || fs[0].Kind != claimcheck.MatchedVerified || fs[0].Claim.ID != "v" {
			t.Fatalf("got %+v", fs)
		}
	})
	t.Run("a sourced cover outranks an unverified duplicate", func(t *testing.T) {
		fs := claimcheck.Check(ex, "Hosting costs $5 a month.", []claimcheck.Claim{
			{ID: "u", Text: "Hosting costs $5 a month.", Status: claimcheck.StatusUnverified},
			{ID: "s", Text: "Hosting costs $5 a month.", Status: claimcheck.StatusSourced},
		}, now)
		if len(fs) != 1 || fs[0].Kind != claimcheck.MatchedSourced || fs[0].Claim.ID != "s" {
			t.Fatalf("got %+v", fs)
		}
	})
}
