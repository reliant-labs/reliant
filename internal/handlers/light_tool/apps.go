package light_tool

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/reliant-labs/reliant/internal/authz"
	"github.com/reliant-labs/reliant/internal/llm/tools"
	"github.com/reliant-labs/reliant/internal/nomachine"
	"github.com/reliant-labs/reliant/internal/toolexec"
)

// The agents' tools the light ones run. Every one is a server-placed read;
// TestLightToolsRunOnlyReads holds the list to that.
const (
	toolGmailSearch     = "gmail__search_threads"
	toolGmailThread     = "gmail__get_thread"
	toolCalendarList    = "google_calendar__list_events"
	toolCalendarSearch  = "google_calendar__search_events"
	toolSlackChannels   = "slack__conversations_list"
	toolSlackHistory    = "slack__conversations_history"
	toolGitHubSearch    = "github__issue_search"
	toolGitHubIssue     = "github__issue_get"
	toolGitHubPR        = "github__pr_get"
	toolGitHubComments  = "github__issue_comment_list"
	toolGitHubCheckRuns = "github__check_run_list"
)

// executed are the executor's tools a light tool may run; execute refuses any
// other name.
var executed = []string{
	tools.ToolWebSearch, toolGmailSearch, toolGmailThread, toolCalendarList, toolCalendarSearch, toolSlackChannels,
	toolSlackHistory, toolGitHubSearch, toolGitHubIssue, toolGitHubPR, toolGitHubComments, toolGitHubCheckRuns,
}

// execute runs one of agents' tools through the executor, as the chat's
// owner, in the chat's project, with no machine: a light tool never wakes one.
func (c *call) execute(name string, input map[string]any) (answer, error) {
	if !slices.Contains(executed, name) {
		return answer{}, fmt.Errorf("light_tool: %s is not a tool a light tool runs", name)
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return answer{}, err
	}
	// No run is behind this call: the signed-in person makes it, so no launch
	// limits it (authz.WithNoLaunch).
	ctx := authz.WithNoLaunch(c.ctx, "a light tool is the signed-in person's own read, not a run's")
	res, err := c.s.deps.Executor.ExecuteTool(nomachine.With(ctx), &toolexec.ToolRequest{
		ToolName:    name,
		ToolInput:   string(raw),
		ToolCallID:  "light_" + uuid.NewString(),
		UserID:      c.userID,
		ChatID:      c.chatID,
		ProjectID:   c.projectID,
		ProjectName: c.project,
		OrgID:       c.orgID,
		Thread:      c.thread,
		Timeout:     runTimeout,
	})
	if err != nil {
		return answer{}, err
	}
	if !res.Success || res.IsError {
		if res.ErrorCode == toolexec.ErrorCodeEgressRateLimited {
			return answer{}, refuse("Too many lookups at once. Try again in a few seconds.")
		}
		return answer{}, &toolError{text: res.Content}
	}
	return answer{data: document(res), text: res.Content}, nil
}

// document is a result's structured output, or nil for plain text. An
// integration tool's metadata carries it whole, where its content is cut for
// a model at a length that can end it mid-document.
func document(res *toolexec.ToolResult) any {
	for _, raw := range []string{res.Metadata, res.Content} {
		var doc map[string]any
		if json.Unmarshal([]byte(raw), &doc) != nil {
			continue
		}
		delete(doc, "connection_id")
		if len(doc) > 0 {
			return doc
		}
	}
	return nil
}

// items is the list a REST action answers with (output.items).
func (a answer) items() []map[string]any {
	doc, _ := a.data.(map[string]any)
	list, _ := doc["items"].([]any)
	out := make([]map[string]any, 0, len(list))
	for _, e := range list {
		if m, ok := e.(map[string]any); ok {
			out = append(out, m)
		}
	}
	return out
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// some is a, or what to say when it holds nothing.
func some(a answer, err error, none string) (answer, error) {
	if err != nil {
		return a, err
	}
	if a.data == nil && strings.TrimSpace(a.text) == "" {
		return answer{text: none}, nil
	}
	if a.data != nil {
		if body, _ := compactJSON(a.data, maxContent); body == "null" {
			return answer{text: none}, nil
		}
	}
	return a, nil
}

func runWebSearch(c *call) (answer, error) {
	a, err := c.execute(tools.ToolWebSearch, map[string]any{"query": c.args.str("query"), "count": 6})
	a.data = nil // its text is the answer
	return a, err
}

func runGmailSearch(c *call) (answer, error) {
	a, err := c.execute(toolGmailSearch, map[string]any{"query": c.args.str("query"), "pageSize": 10})
	return some(a, err, "No email matches.")
}

func runGmailRead(c *call) (answer, error) {
	return c.execute(toolGmailThread, map[string]any{"threadId": c.args.str("thread_id"), "messageFormat": "PLAIN_TEXT"})
}

func runCalendarEvents(c *call) (answer, error) {
	from, to, query := c.args.str("from"), c.args.str("to"), c.args.str("query")
	if query != "" && from == "" && to == "" {
		a, err := c.execute(toolCalendarSearch, map[string]any{"query": query, "pageSize": 10})
		return some(a, err, "No event matches.")
	}
	in := map[string]any{"orderBy": "startTime", "pageSize": 20}
	for key, value := range map[string]string{"startTime": localTime(from), "endTime": localTime(to), "fullText": query} {
		if value != "" {
			in[key] = value
		}
	}
	a, err := c.execute(toolCalendarList, in)
	return some(a, err, "Nothing is on the calendar then.")
}

// localTime is a time as Google's calendar tools want one meant in the
// person's own time zone: no trailing Z, which a model adds out of habit, and
// midnight for a bare date.
func localTime(s string) string {
	s = strings.TrimSuffix(s, "Z")
	if _, err := time.Parse(time.DateOnly, s); err == nil {
		return s + "T00:00:00"
	}
	return s
}

// How far back slack_read looks: a channel's latest messages, or the ones
// holding some words.
const (
	slackRecent       = 14 * 24 * time.Hour
	slackSearched     = 90 * 24 * time.Hour
	slackMaxMessages  = 30
	slackNamesOffered = 15
)

func runSlackRead(c *call) (answer, error) {
	channels, err := c.execute(toolSlackChannels, map[string]any{})
	if err != nil {
		return answer{}, err
	}
	channel, near := findChannel(channels.items(), c.args.str("channel"))
	if channel == nil {
		// Channel names are other people's words: the answer is a result,
		// quoted, and not an error in Reliant's own.
		return answer{data: map[string]any{"error": "no channel has that name", "channels_i_can_read": near}}, nil
	}
	if member, _ := channel["is_member"].(bool); !member {
		return answer{}, refuse("Reliant's Slack app is not in that channel, so it cannot read it. Someone can invite it there with /invite.")
	}
	query := strings.Fields(strings.ToLower(c.args.str("query")))
	back, page := slackRecent, slackMaxMessages
	if len(query) > 0 {
		back, page = slackSearched, 200
	}
	history, err := c.execute(toolSlackHistory, map[string]any{
		"channel": str(channel, "id"), "limit": page, "oldest": strconv.FormatInt(time.Now().Add(-back).Unix(), 10),
	})
	if err != nil {
		return answer{}, err
	}
	messages := slackMessages(history.items(), query)
	if len(messages) == 0 {
		return answer{text: fmt.Sprintf("No messages found there in the last %d days.", int(back.Hours()/24))}, nil
	}
	return answer{data: map[string]any{"channel": str(channel, "name"), "newest_first": messages}}, nil
}

var notWord = regexp.MustCompile(`[^\p{L}\p{N}]+`)

// findChannel finds the channel a person named aloud ("the release channel"
// for #release), and the names of those Reliant can read when there is none.
func findChannel(channels []map[string]any, spoken string) (map[string]any, []string) {
	key := func(s string) string {
		s = strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "the "), " channel")
		return notWord.ReplaceAllString(s, "")
	}
	var readable []string
	for _, ch := range channels {
		if key(str(ch, "name")) == key(spoken) && key(spoken) != "" {
			return ch, nil
		}
		if member, _ := ch["is_member"].(bool); member {
			readable = append(readable, str(ch, "name"))
		}
	}
	sort.Strings(readable)
	return nil, readable[:min(len(readable), slackNamesOffered)]
}

// slackMention is a person or group mentioned by id. The connection's tools
// give no names for ids.
var slackMention = regexp.MustCompile(`<[@!][^>]*>`)

// slackMessages is a channel's messages holding every word of query, each
// with who wrote it as "person 1", "person 2", …: the same person keeps the
// same number, so a conversation can be followed without their names.
func slackMessages(items []map[string]any, query []string) []map[string]any {
	people := map[string]string{}
	var out []map[string]any
	for _, m := range items {
		text := slackMention.ReplaceAllString(str(m, "text"), "@someone")
		who := "an app"
		if id := str(m, "user"); id != "" {
			if people[id] == "" {
				people[id] = fmt.Sprintf("person %d", len(people)+1)
			}
			who = people[id]
		}
		lower := strings.ToLower(text)
		if slices.ContainsFunc(query, func(w string) bool { return !strings.Contains(lower, w) }) {
			continue
		}
		if len(out) == slackMaxMessages {
			break
		}
		entry := map[string]any{"from": who, "text": text}
		if secs, err := strconv.ParseFloat(str(m, "ts"), 64); err == nil {
			entry["at"] = time.Unix(int64(secs), 0).UTC().Format("2006-01-02 15:04 UTC")
		}
		if n, _ := m["reply_count"].(float64); n > 0 {
			entry["replies"] = n
		}
		out = append(out, entry)
	}
	return out
}

// scopedQuery matches a GitHub search that already says whose items it wants.
var scopedQuery = regexp.MustCompile(`(?i)(^|\s)-?(repo|org|user|author|assignee|mentions|involves|commenter|review-requested|user-review-requested|reviewed-by|team|team-review-requested):`)

func runGitHubSearch(c *call) (answer, error) {
	q := c.args.str("query")
	if !scopedQuery.MatchString(q) {
		if c.repository == "" {
			return answer{}, refuse("Say whose items to search: a repository, or the user's own.")
		}
		q += " repo:" + c.repository
	}
	kind := "is:pr"
	if c.args.str("kind") == "issue" {
		kind = "is:issue"
	}
	a, err := c.execute(toolGitHubSearch, map[string]any{"q": kind + " " + q, "sort": "updated", "per_page": 10})
	if err != nil {
		return answer{}, err
	}
	items := a.items()
	if len(items) == 0 {
		return answer{text: "No matches."}, nil
	}
	doc, _ := a.data.(map[string]any)
	out := make([]map[string]any, 0, len(items))
	for _, i := range items {
		repo := str(i, "repository_url")
		if at := strings.Index(repo, "/repos/"); at >= 0 {
			repo = repo[at+len("/repos/"):]
		}
		out = append(out, map[string]any{
			"number": i["number"], "title": i["title"], "state": i["state"], "author": i["user"], "repo": repo,
			"labels": i["labels"], "updated_at": i["updated_at"],
		})
	}
	return answer{data: map[string]any{"total": doc["total_count"], "items": out}}, nil
}

const githubComments = 5

func runGitHubRead(c *call) (answer, error) {
	repo := c.args.str("repo")
	if repo == "" {
		repo = c.repository
	}
	if !githubRepoFormat.MatchString(repo) {
		return answer{}, refuse("Say which repository, as owner/name.")
	}
	owner, name, _ := strings.Cut(repo, "/")
	number := c.args.integer("number")
	at := func(key string, value any) map[string]any {
		return map[string]any{"owner": owner, "repo": name, key: value}
	}
	issue, err := c.execute(toolGitHubIssue, at("issue_number", number))
	if err != nil {
		return answer{}, err
	}
	item, _ := issue.data.(map[string]any)
	if item == nil {
		return issue, nil
	}

	// The rest is extra: a part that cannot be read is left out.
	out := map[string]any{"repo": repo, "item": item}
	var wg sync.WaitGroup
	var comments, pr, checks any
	wg.Add(1)
	go func() {
		defer wg.Done()
		if a, err := c.execute(toolGitHubComments, at("issue_number", number)); err == nil {
			list := a.items()
			comments = pick(list[max(0, len(list)-githubComments):], "user", "body", "created_at")
		}
	}()
	if isPR, _ := item["is_pull_request"].(bool); isPR {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := c.execute(toolGitHubPR, at("pull_number", number))
			if err != nil {
				return
			}
			doc, _ := a.data.(map[string]any)
			pr = pick([]map[string]any{doc}, "draft", "merged", "mergeable_state", "merged_at", "changed_files", "additions", "deletions")[0]
			head, _ := doc["head"].(map[string]any)
			if sha := str(head, "sha"); sha != "" {
				if runs, err := c.execute(toolGitHubCheckRuns, at("head_sha", sha)); err == nil {
					checks = checkSummary(runs.items())
				}
			}
		}()
	}
	wg.Wait()
	out["latest_comments"], out["pull_request"], out["checks"] = comments, pr, checks
	return answer{data: out}, nil
}

// pick is each item with only the named keys.
func pick(items []map[string]any, keys ...string) []map[string]any {
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		kept := map[string]any{}
		for _, k := range keys {
			kept[k] = item[k]
		}
		out = append(out, kept)
	}
	return out
}

// checkSummary counts check runs by how they ended, and names the failed ones.
func checkSummary(runs []map[string]any) map[string]any {
	counts, failed := map[string]int{}, []string{}
	for _, r := range runs {
		state := str(r, "conclusion")
		if state == "" {
			state = str(r, "status")
		}
		counts[state]++
		if slices.Contains([]string{"failure", "timed_out", "cancelled", "action_required"}, state) {
			failed = append(failed, str(r, "name"))
		}
	}
	return map[string]any{"counts": counts, "failed": failed}
}
