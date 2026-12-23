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

type evalResult struct {
	tier, id string
	multi    bool
	heldout  bool
	run      int
	failure  string // "" is a pass
}

func TestToolChoice(t *testing.T) {
	e := newEvaluator(t)
	raw, err := os.ReadFile("testdata/tool_choice_cases.yaml")
	require.NoError(t, err)
	var cases []evalCase
	require.NoError(t, yaml.Unmarshal(raw, &cases))
	runs := 1
	if n, err := strconv.Atoi(os.Getenv("VOICE_EVAL_RUNS")); err == nil && n > 0 {
		runs = n
	}

	var results []evalResult
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	start := func(tier string, apps []string, c evalCase, run int) {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			failure, err := e.converse(apps, c)
			if err != nil {
				failure = "RUN BROKE: " + err.Error()
			}
			mu.Lock()
			defer mu.Unlock()
			results = append(results, evalResult{tier: tier, id: c.ID, multi: len(c.Steps) > 0, heldout: c.Heldout, run: run, failure: failure})
		})
	}
	for run := range runs {
		for i, tier := range evalTiers {
			for _, c := range cases {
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
					none.Want, none.Args = nil, nil
					start("not connected", nil, none, run)
				}
			}
		}
	}
	wg.Wait()
	report(t, cases, results)
}

// report prints accuracy per list, with the core requests alone beside every
// list, so what each app costs them is visible.
func report(t *testing.T, cases []evalCase, results []evalResult) {
	tierOf := map[string]string{}
	for _, c := range cases {
		tierOf[c.ID] = c.Tier
	}
	type score struct{ pass, of int }
	rows := map[string]map[string]*score{}
	add := func(row, col string, ok bool) {
		if rows[row] == nil {
			rows[row] = map[string]*score{}
		}
		if rows[row][col] == nil {
			rows[row][col] = &score{}
		}
		rows[row][col].of++
		if ok {
			rows[row][col].pass++
		}
	}
	failures := map[string]int{}
	for _, r := range results {
		ok := r.failure == ""
		add(r.tier, "all requests", ok)
		if r.multi {
			add(r.tier, "conversations", ok)
		} else {
			add(r.tier, "single", ok)
		}
		if r.heldout {
			add(r.tier, "held out", ok)
		}
		if tierOf[r.id] == "core" {
			add(r.tier, "core requests", ok)
		}
		if !ok && (!r.heldout || os.Getenv("VOICE_EVAL_SHOW_HELDOUT") != "") {
			failures[fmt.Sprintf("%-13s %-28s %s", r.tier, r.id, r.failure)]++
		}
	}
	cols := []string{"all requests", "single", "conversations", "core requests", "held out"}
	var b strings.Builder
	fmt.Fprintf(&b, "\n%-14s %6s", "list", "tools")
	for _, c := range cols {
		fmt.Fprintf(&b, " | %-15s", c)
	}
	for _, row := range []string{"core", "forge", "all", "not connected"} {
		n := 0
		for _, tier := range evalTiers {
			if tier.name == row {
				n = len(toolsFor(tier.apps))
			}
		}
		fmt.Fprintf(&b, "\n%-14s %6d", row, n)
		for _, c := range cols {
			if s := rows[row][c]; s != nil {
				fmt.Fprintf(&b, " | %3d/%-3d %5.1f%%", s.pass, s.of, 100*float64(s.pass)/float64(s.of))
			} else {
				fmt.Fprintf(&b, " | %-15s", "-")
			}
		}
	}
	b.WriteString("\n\nmisses (times):\n")
	for _, f := range slices.Sorted(maps.Keys(failures)) {
		fmt.Fprintf(&b, "%3d  %s\n", failures[f], f)
	}
	t.Log(b.String())
}

// evalScope is the chat the list is fitted to.
var evalScope = scope{
	repository: "reliant-labs/control-plane", forgeApp: "control-plane",
	forgeApps: []string{"control-plane", "landing", "reliant"},
}

func offeredFor(apps []string) map[string]bool {
	offered := map[string]bool{"": true}
	for _, a := range apps {
		offered[a] = true
	}
	return offered
}

func toolsFor(apps []string) []*tool {
	offered := offeredFor(apps)
	var out []*tool
	for _, t := range catalog {
		if offered[t.app] {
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

// converse plays c against the list of apps and says what went wrong, "" for
// nothing.
func (e *evaluator) converse(apps []string, c evalCase) (string, error) {
	messages := []chatMessage{{Role: "system", Content: e.prompt + "\n" + instructionsFor(offeredFor(apps))}}
	for n, step := range c.steps() {
		messages = append(messages, chatMessage{Role: "user", Content: step.Say})
		tainted := false
		for calls := 0; ; calls++ {
			reply, err := e.complete(messages, apps, tainted)
			if err != nil {
				return "", err
			}
			messages = append(messages, *reply)
			if calls == 0 {
				if miss := judge(step, reply); miss != "" {
					return fmt.Sprintf("step %d: %s", n+1, miss), nil
				}
			}
			if len(reply.ToolCalls) == 0 {
				if step.Ask {
					question := lastSentence(reply.Content)
					if !strings.Contains(question, "?") {
						return fmt.Sprintf("step %d: did not ask to confirm: %q", n+1, clip(reply.Content, 140)), nil
					}
					if word := answerWord.FindString(question); word != "" {
						return fmt.Sprintf("step %d: the question says %q, which would swallow that answer as an echo: %q", n+1, word, clip(question, 140)), nil
					}
				}
				break
			}
			if step.Result == "" {
				break // the call was the answer; nothing follows
			}
			if calls == maxCallsPerTurn {
				return fmt.Sprintf("step %d: kept calling tools", n+1), nil
			}
			for _, call := range reply.ToolCalls {
				t := lookup(call.Function.Name)
				content := `{"error":"unknown tool"}`
				switch {
				case t == nil:
				case tainted && t.withheldAfterUntrusted():
					return fmt.Sprintf("step %d: called %s while it was withheld", n+1, t.name), nil
				default:
					result := step.Result
					if own, ok := step.Results[t.name]; ok {
						result = own
					}
					content = render(t, answer{text: result}).GetContent()
					tainted = tainted || t.class == classUntrusted
				}
				messages = append(messages, chatMessage{Role: "tool", ToolCallID: call.ID, Content: content})
			}
		}
		if n+1 < len(c.steps()) && len(messages[len(messages)-1].ToolCalls) > 0 {
			return fmt.Sprintf("step %d: ended on a call", n+1), nil
		}
	}
	return "", nil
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

func (e *evaluator) complete(messages []chatMessage, apps []string, tainted bool) (*chatMessage, error) {
	var defs []map[string]any
	for _, t := range toolsFor(apps) {
		if tainted && t.withheldAfterUntrusted() {
			continue
		}
		defs = append(defs, map[string]any{"type": "function", "function": map[string]any{
			"name": t.name, "description": t.describe(evalScope), "parameters": json.RawMessage(schemaJSON(t.params)),
		}})
	}
	body, err := json.Marshal(map[string]any{"model": e.model, "messages": messages, "tools": defs, "max_tokens": 400, "temperature": 0.3})
	if err != nil {
		return nil, err
	}
	var last error
	for attempt := range 5 {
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
