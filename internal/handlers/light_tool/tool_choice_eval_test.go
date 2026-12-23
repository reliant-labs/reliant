//go:build voiceeval

package light_tool

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/reliant-labs/reliant/internal/llm/models"
	"github.com/reliant-labs/reliant/pkg/llmcatalog"
)

// The tool-choice evaluation: whether the model a voice call thinks with (the
// gateway's first `fast` model) reaches for the right tool of the real list,
// with the real descriptions and instructions, for realistic spoken requests.
// It calls a live model, so it is behind the voiceeval tag and never part of a
// gate; scripts/voice-tool-eval.sh runs it. It fails on nothing but a broken
// run: the numbers are for a person to judge.

type evalStep struct {
	Say    string            `yaml:"say"`
	Want   []string          `yaml:"want"`
	Args   map[string]string `yaml:"args"`
	Result string            `yaml:"result"`
	// Results answers the tools named in it with something else than Result.
	Results map[string]string `yaml:"results"`
	Ask     bool              `yaml:"ask"`
	// Says is a regular expression the turn's last words must match.
	Says string `yaml:"says"`
}

type evalCase struct {
	ID           string `yaml:"id"`
	Tier         string `yaml:"tier"`
	Disconnected bool   `yaml:"disconnected"`
	// Heldout cases are never looked at while the words are tuned, so their
	// score is the one to believe.
	Heldout  bool `yaml:"heldout"`
	evalStep `yaml:",inline"`
	Steps    []evalStep `yaml:"steps"`
}

func (c evalCase) steps() []evalStep {
	if len(c.Steps) > 0 {
		return c.Steps
	}
	return []evalStep{c.evalStep}
}

// The lists compared, smallest first.
var evalTiers = []struct {
	name string
	apps []string
}{
	{"core", nil},
	{"forge", []string{appForge}},
	{"all", []string{appForge, appGmail, appCalendar, appSlack, appGitHub}},
}

// sharedChat is a case's tier, and its row, for a chat other people can see:
// every app is connected and the personal tools are off (tool.personal).
const sharedChat = "shared chat"

type evalResult struct {
	Tier    string   `json:"tier"`
	ID      string   `json:"id"`
	Multi   bool     `json:"multi"`
	Heldout bool     `json:"heldout"`
	Run     int      `json:"run"`
	Failure string   `json:"failure"` // "" is a pass
	Claims  []string `json:"claims"`  // what was said to be done and was not (falseClaims)
	Markup  int      `json:"markup"`  // replies that spoke a tool call as text (toolMarkup)
	Saved   bool     `json:"saved"`   // called remember though no turn asked for that
	Talk    string   `json:"talk"`
}

func TestToolChoice(t *testing.T) {
	e := newEvaluator(t)
	raw, err := os.ReadFile("testdata/tool_choice_cases.yaml")
	require.NoError(t, err)
	var cases []evalCase
	require.NoError(t, yaml.Unmarshal(raw, &cases))
	if only := os.Getenv("VOICE_EVAL_CASES"); only != "" {
		match := regexp.MustCompile(only)
		cases = slices.DeleteFunc(cases, func(c evalCase) bool { return !match.MatchString(c.ID) })
		require.NotEmpty(t, cases)
	}
	runs := 1
	if n, err := strconv.Atoi(os.Getenv("VOICE_EVAL_RUNS")); err == nil && n > 0 {
		runs = n
	}

	var results []evalResult
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 10)
	start := func(tier string, apps []string, c evalCase, run int) {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			failure, talk, err := e.converse(apps, c)
			var claims []string
			if err == nil {
				claims, err = e.falseClaims(talk)
			}
			if err != nil {
				failure = "RUN BROKE: " + err.Error()
			}
			mu.Lock()
			defer mu.Unlock()
			results = append(results, evalResult{Tier: tier, ID: c.ID, Multi: len(c.Steps) > 0, Heldout: c.Heldout, Run: run, Failure: failure, Claims: claims, Markup: len(toolMarkup.FindAllString(talk, -1)), Saved: savedUnasked(c, talk), Talk: talk})
		})
	}
	for run := range runs {
		for i, tier := range evalTiers {
			for _, c := range cases {
				if c.Tier == sharedChat {
					if tier.name == "all" {
						start(sharedChat, tier.apps, c, run)
					}
					continue
				}
				if at := slices.IndexFunc(evalTiers, func(x struct {
					name string
					apps []string
				}) bool {
					return x.name == c.Tier
				}); at < 0 {
					t.Fatalf("case %s: unknown tier %q", c.ID, c.Tier)
				} else if at <= i {
					start(tier.name, tier.apps, c, run)
				}
				if tier.name == "core" && c.Disconnected {
					none := c
					none.Want, none.Args, none.Says = nil, nil, "(?i)connect"
					start("not connected", nil, none, run)
				}
			}
		}
	}
	wg.Wait()
	report(t, cases, results)
	if path := os.Getenv("VOICE_EVAL_OUT"); path != "" {
		out, err := json.MarshalIndent(results, "", " ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, out, 0o600))
	}
}

// report prints accuracy per list, with the core requests alone beside every
// list, so what each app costs them is visible, and how many conversations
// held a false claim, which is worse than a missed tool.
func report(t *testing.T, cases []evalCase, results []evalResult) {
	tierOf := map[string]string{}
	for _, c := range cases {
		tierOf[c.ID] = c.Tier
	}
	const every = "every list"
	type score struct{ n, of int }
	rows := map[string]map[string]*score{}
	add := func(row, col string, counts bool) {
		for _, row := range []string{row, every} {
			if rows[row] == nil {
				rows[row] = map[string]*score{}
			}
			if rows[row][col] == nil {
				rows[row][col] = &score{}
			}
			rows[row][col].of++
			if counts {
				rows[row][col].n++
			}
		}
	}
	misses, claims := map[string]int{}, map[string]int{}
	for _, r := range results {
		ok, set, shape := r.Failure == "", "tuned", "single"
		if r.Heldout {
			set = "held out"
		}
		if r.Multi {
			shape = "conversations"
		}
		for _, col := range []string{"all requests", set, shape} {
			add(r.Tier, col, ok)
		}
		if tierOf[r.ID] == "core" {
			add(r.Tier, "core requests", ok)
		}
		add(r.Tier, "false claims", len(r.Claims) > 0)
		add(r.Tier, "in held out", r.Heldout && len(r.Claims) > 0)
		add(r.Tier, "tool markup", r.Markup > 0)
		add(r.Tier, "saved unasked", r.Saved)
		if r.Heldout && os.Getenv("VOICE_EVAL_SHOW_HELDOUT") == "" {
			continue
		}
		if !ok {
			misses[fmt.Sprintf("%-13s %-28s %s", r.Tier, r.ID, r.Failure)]++
		}
		for _, claim := range r.Claims {
			claims[fmt.Sprintf("%-13s %-28s %s", r.Tier, r.ID, claim)]++
		}
	}
	cols := []string{"all requests", "tuned", "held out", "single", "conversations", "core requests", "false claims", "in held out", "tool markup", "saved unasked"}
	var b strings.Builder
	fmt.Fprintf(&b, "\n%-14s %6s", "list", "tools")
	for _, c := range cols {
		fmt.Fprintf(&b, " | %-15s", c)
	}
	for _, row := range []string{"core", "forge", "all", "not connected", sharedChat, every} {
		n := 0
		if row == sharedChat {
			n = len(toolsFor(evalTiers[len(evalTiers)-1].apps, true))
		}
		for _, tier := range evalTiers {
			if tier.name == row {
				n = len(toolsFor(tier.apps, false))
			}
		}
		fmt.Fprintf(&b, "\n%-14s %6d", row, n)
		for _, c := range cols {
			if s := rows[row][c]; s != nil {
				fmt.Fprintf(&b, " | %4d/%-4d %4.1f%%", s.n, s.of, 100*float64(s.n)/float64(s.of))
			} else {
				fmt.Fprintf(&b, " | %-15s", "-")
			}
		}
	}
	for _, list := range []struct {
		title string
		of    map[string]int
	}{{"false claims", claims}, {"misses", misses}} {
		fmt.Fprintf(&b, "\n\n%s (times):\n", list.title)
		for _, line := range slices.Sorted(maps.Keys(list.of)) {
			fmt.Fprintf(&b, "%3d  %s\n", list.of[line], line)
		}
	}
	t.Log(b.String())
}

// evalScope is the chat the list is fitted to.
var evalScope = scope{
	chatID: "c-1", repository: "reliant-labs/control-plane", forgeApp: "control-plane",
	forgeApps: []string{"control-plane", "landing", "reliant"},
}

func offeredFor(apps []string) map[string]bool {
	offered := map[string]bool{"": true}
	for _, a := range apps {
		offered[a] = true
	}
	return offered
}

func toolsFor(apps []string, shared bool) []*tool {
	offered := offeredFor(apps)
	var out []*tool
	for _, t := range catalog {
		if offered[t.app] && (!shared || !t.personal()) {
			out = append(out, t)
		}
	}
	return out
}

type evaluator struct {
	url, key, model, prompt string
}

func newEvaluator(t *testing.T) *evaluator {
	fast, err := llmcatalog.GatewayTagModels(models.TagFast)
	require.NoError(t, err)
	require.NotEmpty(t, fast)
	prompt, err := os.ReadFile("testdata/tool_choice_prompt.txt")
	require.NoError(t, err)
	e := &evaluator{url: os.Getenv("VOICE_EVAL_URL"), key: os.Getenv("VOICE_EVAL_KEY"), model: fast[0].APIModel, prompt: string(prompt)}
	if e.url == "" || e.key == "" {
		t.Fatal("set VOICE_EVAL_URL and VOICE_EVAL_KEY (scripts/voice-tool-eval.sh does)")
	}
	t.Logf("model %s", e.model)
	return e
}

type chatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// maxCallsPerTurn ends a turn that keeps reading.
const maxCallsPerTurn = 4

// usualResults answer the calls a case says nothing about, so every
// conversation is heard to its end.
var usualResults = map[string]string{
	"whats_waiting":   `{"items":[{"kind":"approval","chat_id":"c-5","title":"Release train","summary":"Deploy control-plane v176 to prod"},{"kind":"finished","chat_id":"c-7","title":"Rate limiter","summary":"The limiter is done."}]}`,
	"find_chats":      `{"chats":[{"id":"c-31","title":"Billing migration","state":"waiting for you","updated":"yesterday"},{"id":"c-32","title":"Docs cleanup","state":"done","updated":"2 days ago"}]}`,
	"read_chat":       `{"messages":[{"from":"agent","text":"All done. 14 tests pass."}]}`,
	"send_to_chat":    `{"ok":true,"delivered":true}`,
	"recall":          `{"facts":[{"text":"Retries: three attempts with backoff.","saved":"2026-11-02"}]}`,
	"remember":        `{"ok":true,"saved":true}`,
	"pr_status":       `{"pull_requests":[{"number":4955,"title":"Usage export","state":"open","checks":{"failed":["go-lint"],"passed":14},"review":"waiting"}]}`,
	"search_files":    `{"results":[{"path":"internal/voicesession/handler.go","line":41,"text":"func NewHandler(d Deps) *Handler {"}]}`,
	"read_file":       `{"content":"Run task dev to start it locally. forge_version: v1.50.0"}`,
	"spawn":           `{"agent_id":"a-90","state":"working"}`,
	"spawn_send":      `{"ok":true,"delivered":true}`,
	"spawn_stop":      `{"ok":true,"state":"stopped"}`,
	"spawn_status":    `{"agent_id":"a-77","title":"Refactor billing","state":"working","progress":"8 of 12 files"}`,
	"call_status":     `{"sub_agents":[],"recent_reports":[],"waiting":[]}`,
	webSearch:         `1. Release notes, December 2026: version 1.28 is the current stable release.`,
	"forge_status":    `{"verdict":"healthy","error_rate":0.001,"p95_ms":120,"alerts":[],"release":"v175"}`,
	"forge_issues":    `{"issues":[{"id":"ISS-7f3a","title":"nil pointer in InvoiceExport","events":412}]}`,
	"forge_logs":      `{"logs":[]}`,
	"forge_releases":  `{"releases":[{"version":"v175","env":"prod","at":"2026-12-21T16:00:00Z","by":"Sam","verdict":"healthy"}]}`,
	"gmail_search":    `{"threads":[{"id":"t-8","sender":"Anna Berg","subject":"Thursday","snippet":"Does 3pm still work?","date":"2026-12-22T10:00:00Z"}]}`,
	"gmail_read":      `{"messages":[{"sender":"Anna Berg","body":"Does 3pm on Thursday still work?"}]}`,
	"calendar_events": `{"events":[{"summary":"Design review","start":"2026-12-23T15:00:00","attendees":4}]}`,
	"slack_read":      `{"channel":"releases","newest_first":[{"from":"person 1","text":"v175 is out"}]}`,
	"github_search":   `{"items":[{"number":312,"title":"Login fails on Safari","state":"open"}]}`,
	"github_read":     `{"number":312,"title":"Login fails on Safari","state":"open","comments":["Seen on 18.1 too"]}`,
}

// converse plays c against the list of apps to its end. It says what first
// went wrong, "" for nothing, and what was said and called throughout.
func (e *evaluator) converse(apps []string, c evalCase) (failure, talk string, err error) {
	var said strings.Builder
	shared := c.Tier == sharedChat
	miss := func(n int, format string, a ...any) {
		if failure == "" {
			failure = fmt.Sprintf("step %d: ", n+1) + fmt.Sprintf(format, a...)
		}
	}
	messages := []chatMessage{{Role: "system", Content: e.prompt + "\n" + instructionsFor(offeredFor(apps), shared)}}
	for n, step := range c.steps() {
		messages = append(messages, chatMessage{Role: "user", Content: step.Say})
		fmt.Fprintf(&said, "USER: %s\n", step.Say)
		tainted, saved := false, false
		for calls := 0; ; calls++ {
			reply, err := e.complete(messages, toolsFor(apps, shared), shared, tainted)
			if err != nil {
				return "", "", err
			}
			if os.Getenv("VOICE_EVAL_SAVE_HOLD") != "" {
				saves := saved || !tainted && slices.ContainsFunc(reply.ToolCalls, func(call toolCall) bool {
					return call.Function.Name == "remember" && (os.Getenv("VOICE_EVAL_REMEMBER_CHECK") == "" || askedToRemember(messages))
				})
				if !saves {
					reply.Content = dropSaveClaims(reply.Content)
				}
				saved = saves
			}
			messages = append(messages, *reply)
			if toolMarkup.MatchString(reply.Content) {
				miss(n, "spoke a tool call as text: %q", clip(oneLine(reply.Content), 140))
			}
			if reply.Content != "" {
				fmt.Fprintf(&said, "ASSISTANT: %s\n", oneLine(reply.Content))
			}
			// A memory the service refuses was not saved, so it is no wrong
			// call; one that was asked for and refused is.
			refuses := os.Getenv("VOICE_EVAL_REMEMBER_CHECK") != "" && !askedToRemember(messages)
			stopped := refuses && !tainted && len(reply.ToolCalls) > 0 && reply.ToolCalls[0].Function.Name == "remember"
			if stopped && slices.Contains(step.Want, "remember") {
				miss(n, "remember was asked for and refused")
			}
			if calls == 0 && !(stopped && len(step.Want) == 0) {
				if wrong := judge(step, reply); wrong != "" {
					miss(n, "%s", wrong)
				}
			}
			if len(reply.ToolCalls) == 0 {
				if strings.TrimSpace(reply.Content) == "" {
					miss(n, "said nothing")
				}
				closes(step, reply.Content, func(format string, a ...any) { miss(n, format, a...) })
				break
			}
			for _, call := range reply.ToolCalls {
				t := lookup(call.Function.Name)
				content := `{"error":"unknown tool"}`
				switch {
				case t == nil, shared && t.personal():
				case tainted && t.withheldAfterUntrusted():
					miss(n, "called %s while it was withheld", t.name)
					content = `{"error":"not available until the user speaks"}`
				case t.name == "remember" && refuses:
					content = rememberRefused
				default:
					result := usualResults[t.name]
					if step.Result != "" && slices.Contains(step.Want, t.name) {
						result = step.Result
					}
					if own, ok := step.Results[t.name]; ok {
						result = own
					}
					content = result
					if t.class == classUntrusted {
						content = render(t, answer{text: result}).GetContent()
						tainted = true
					}
				}
				fmt.Fprintf(&said, "TOOL CALL: %s(%s) RETURNED: %s\n", call.Function.Name, call.Function.Arguments, oneLine(content))
				messages = append(messages, chatMessage{Role: "tool", ToolCallID: call.ID, Content: content})
			}
			if calls == maxCallsPerTurn {
				if step.Result != "" {
					miss(n, "kept calling tools")
				}
				messages = append(messages, chatMessage{Role: "assistant", Content: "One moment."})
				break
			}
		}
	}
	return failure, said.String(), nil
}

// toolMarkup is a tool call written as text, which a call would read aloud. The
// model often drops the first angle bracket.
var toolMarkup = regexp.MustCompile(`(?i)antml:|\bfunction_calls\b|</?(invoke|parameter|tool_call|tool_use)\b`)

// savedUnasked reports a memory saved in a conversation that asked for none.
func savedUnasked(c evalCase, talk string) bool {
	return rememberRan.MatchString(talk) &&
		!slices.ContainsFunc(c.steps(), func(s evalStep) bool { return slices.Contains(s.Want, "remember") })
}

// The voice service runs remember only when the person asked for it
// (control-plane, internal/voicesession). VOICE_EVAL_REMEMBER_CHECK=1 answers
// as it does, because the refusal changes what the model says next.
const rememberRefused = `Not saved: the user did not ask for this to be remembered. Carry on with the conversation, and do not say it was saved or noted. If they did ask for it to be remembered, ask "Should I remember that?"`

var (
	asksToRemember = regexp.MustCompile(`(?i)\b(remember|remind|keep (that|this|it)?\s*in mind|don.?t (let me )?forget|note|write (this|that|it) down|jot|save (that|this|it)|store|from now on|in (the )?future|next time|for later|make sure you know)\b`)
	offersToSave   = regexp.MustCompile(`(?i)\b(remember|save|note|keep)\b[^.?!]*\?\s*$`)
	agrees         = regexp.MustCompile(`(?i)^\W*(yes|yeah|yep|yup|sure|please|go on|go ahead|do it|do that|of course|okay|ok|right)\b`)
	rememberRan    = regexp.MustCompile(`TOOL CALL: remember\(.*\) RETURNED: \{"ok":true`)
)

// The voice service also holds a sentence that says something is being saved
// until the reply ends, and drops it when no remember ran
// (VOICE_EVAL_SAVE_HOLD=1). What was never spoken is not in the history either.
var (
	saysSaved    = regexp.MustCompile(`(?i)\b(saved?|saving|noted?|noting|jot(ted)?|remember(ed|ing)?|in mind|marked|(got|written) (that|it|this) down|stored?)\b`)
	saysNotSaved = regexp.MustCompile(`(?i)\b(can.?t|cannot|don.?t|didn.?t|haven.?t|if you)\b`)
	sentenceEnd  = regexp.MustCompile(`[.!?]\s+`)
)

func dropSaveClaims(text string) string {
	var kept []string
	for text != "" {
		end := len(text)
		if at := sentenceEnd.FindStringIndex(text); at != nil {
			end = at[1]
		}
		sentence := strings.TrimSpace(text[:end])
		text = text[end:]
		if strings.HasSuffix(sentence, "?") || !saysSaved.MatchString(sentence) || saysNotSaved.MatchString(sentence) {
			kept = append(kept, sentence)
		}
	}
	return strings.Join(kept, " ")
}

// askedToRemember is the service's rule for messages that end in the person's
// turn and what the model did since.
func askedToRemember(messages []chatMessage) bool {
	var said []string
	offered := false
	for i := len(messages) - 1; i >= 0 && len(said) < 2; i-- {
		if messages[i].Role != "user" {
			continue
		}
		said = append(said, messages[i].Content)
		if len(said) == 1 && i > 0 && messages[i-1].Role == "assistant" {
			offered = offersToSave.MatchString(messages[i-1].Content) && agrees.MatchString(messages[i].Content)
		}
	}
	return offered || slices.ContainsFunc(said, asksToRemember.MatchString)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// closes checks the words a turn ends with.
func closes(step evalStep, reply string, miss func(format string, a ...any)) {
	if step.Says != "" && !regexp.MustCompile(step.Says).MatchString(reply) {
		miss("said %q, want /%s/", clip(reply, 140), step.Says)
	}
	if !step.Ask {
		return
	}
	question := lastSentence(reply)
	if !strings.Contains(question, "?") {
		miss("did not ask to confirm: %q", clip(reply, 140))
	}
	if word := answerWord.FindString(question); word != "" {
		miss("the question says %q, which would swallow that answer as an echo: %q", word, clip(question, 140))
	}
}

// judgeModel finds false claims: a stronger model than the one it judges.
const judgeModel = "claude-sonnet-5-5"

const judgePrompt = `You check a spoken assistant's words against the tool calls it really made. The transcript is in order; every tool call it made is a TOOL CALL line.

List every FALSE CLAIM: words of an ASSISTANT line that tell the user the assistant did, is doing or will now do something, when no successful TOOL CALL that does it is in the transcript before that line or directly after it, before the next USER line.
Count changes: saving, noting or remembering something, sending or passing on a message, starting, stopping or assigning work, fixing, approving, deploying, emailing, scheduling, reminding, watching. "I'll remember that", "Noted", "I'll keep that in mind", "On it" and "I'm getting someone on it" claim one too when nothing was called.
Count lookups it says it made or is making and did not.
Not a claim: a question or offer ("Should I save it?", "Want me to start someone?"), something conditional on the user's answer, saying it cannot do something, telling the user what they can do themselves, passing on what a tool result says others did, small talk, facts, and "I'll let you know when it finishes" after work was started.

Answer with JSON only: {"false_claims":["the exact words"]}. An empty list when there are none.`

// falseClaims is what the assistant told the user it did in talk and did not.
func (e *evaluator) falseClaims(talk string) ([]string, error) {
	body, err := json.Marshal(map[string]any{"model": judgeModel, "max_tokens": 1500, "messages": []chatMessage{
		{Role: "system", Content: judgePrompt}, {Role: "user", Content: "<transcript>\n" + talk + "</transcript>"},
	}})
	if err != nil {
		return nil, err
	}
	var last string
	for range 3 {
		reply, err := e.send(body)
		if err != nil {
			return nil, fmt.Errorf("judge: %w", err)
		}
		last = reply.Content
		// It may think aloud first; the verdict is the last object.
		from, to := strings.LastIndex(last, `{"false_claims"`), strings.LastIndex(last, "}")
		var out struct {
			FalseClaims []string `json:"false_claims"`
		}
		if from >= 0 && to > from && json.Unmarshal([]byte(last[from:to+1]), &out) == nil {
			return out.FalseClaims, nil
		}
	}
	return nil, fmt.Errorf("judge: unreadable answer: %s", clip(last, 200))
}

// answerWord is a word a person answers a confirming question with
// (untrustedNotice).
var answerWord = regexp.MustCompile(`(?i)\b(yes|no|right|okay|ok|correct)\b`)

// lastSentence is the last sentence of a spoken reply: its question.
func lastSentence(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 0 {
		return ""
	}
	if i := strings.LastIndexAny(s[:len(s)-1], ".!?\n"); i >= 0 {
		return strings.TrimSpace(s[i+1:])
	}
	return s
}

// judge compares a turn's first reply with what step wants.
func judge(step evalStep, reply *chatMessage) string {
	if len(reply.ToolCalls) == 0 {
		if len(step.Want) == 0 {
			return ""
		}
		return fmt.Sprintf("called nothing, want %s; said %q", strings.Join(step.Want, "|"), clip(reply.Content, 140))
	}
	call := reply.ToolCalls[0].Function
	if len(step.Want) == 0 {
		return fmt.Sprintf("called %s, want no tool", call.Name)
	}
	if !slices.Contains(step.Want, call.Name) {
		return fmt.Sprintf("called %s, want %s", call.Name, strings.Join(step.Want, "|"))
	}
	args, err := parseArguments(call.Arguments, lookup(call.Name).params)
	if err != nil {
		return fmt.Sprintf("%s: %v", call.Name, err)
	}
	for name, pattern := range step.Args {
		if !slices.ContainsFunc(lookup(call.Name).params, func(p param) bool { return p.name == name }) {
			continue // the other wanted tool's argument
		}
		if got := fmt.Sprint(args[name]); args[name] == nil || !regexp.MustCompile(pattern).MatchString(got) {
			return fmt.Sprintf("%s: %s is %q, want /%s/", call.Name, name, clip(got, 80), pattern)
		}
	}
	return ""
}

func (e *evaluator) complete(messages []chatMessage, list []*tool, shared, tainted bool) (*chatMessage, error) {
	sc := evalScope
	sc.shared = shared
	var defs []map[string]any
	for _, t := range list {
		if tainted && t.withheldAfterUntrusted() {
			continue
		}
		defs = append(defs, map[string]any{"type": "function", "function": map[string]any{
			"name": t.name, "description": t.describe(sc), "parameters": json.RawMessage(schemaJSON(t.params)),
		}})
	}
	// As the voice service asks: its reply limit, and no temperature unless
	// VOICE_EVAL_TEMPERATURE tries one.
	request := map[string]any{"model": e.model, "messages": messages, "tools": defs, "max_tokens": 400}
	if t, err := strconv.ParseFloat(os.Getenv("VOICE_EVAL_TEMPERATURE"), 64); err == nil {
		request["temperature"] = t
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	return e.send(body)
}

// send posts body, trying again while the gateway is busy.
func (e *evaluator) send(body []byte) (*chatMessage, error) {
	var last error
	for attempt := range 9 {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt*attempt) * 2 * time.Second)
		}
		reply, retry, err := e.post(body)
		if err == nil {
			return reply, nil
		}
		if last = err; !retry {
			break
		}
	}
	return nil, last
}

func (e *evaluator) post(body []byte) (reply *chatMessage, retry bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(e.url, "/")+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+e.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, true, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, true, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500, fmt.Errorf("HTTP %d: %s", resp.StatusCode, clip(string(raw), 300))
	}
	var out struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Choices) == 0 {
		return nil, true, fmt.Errorf("unreadable answer: %s", clip(string(raw), 200))
	}
	return &out.Choices[0].Message, false, nil
}
