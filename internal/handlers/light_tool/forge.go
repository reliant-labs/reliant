package light_tool

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/reliant-labs/reliant/internal/integrations/httpaction"
	"github.com/reliant-labs/reliant/internal/mcpserver"
)

// Reliant Cloud's hosted read tools the light ones run. ForgeReader refuses a
// mutating one whatever is asked of it.
const (
	forgeToolStatus   = "obs_status"
	forgeToolIssues   = "obs_issues"
	forgeToolIssue    = "obs_issue"
	forgeToolLogs     = "obs_logs"
	forgeToolReleases = "releases_list"
	forgeToolEnvs     = "envs_list"
)

const defaultForgeEnv = "prod"

func runForgeStatus(c *call) (answer, error) {
	return c.readForge(forgeToolStatus, map[string]any{"limit": 5})
}

func runForgeIssues(c *call) (answer, error) {
	if id := c.args.str("issue_id"); id != "" {
		return c.readForge(forgeToolIssue, map[string]any{"id": id})
	}
	return c.readForge(forgeToolIssues, map[string]any{"limit": 10})
}

var sinceFormat = regexp.MustCompile(`^[1-9][0-9]{0,3}[mhd]$`)

func runForgeLogs(c *call) (answer, error) {
	since := c.args.str("since")
	if since == "" {
		since = "1h"
	}
	if !sinceFormat.MatchString(since) {
		return answer{}, refuse("since is a number and m, h or d, like 30m, 2h or 1d.")
	}
	in := map[string]any{"since": since, "limit": 20}
	if q := c.args.str("query"); q != "" {
		in["query"] = q
	}
	if c.args.boolean("errors_only") {
		in["severity"] = []string{"error", "fatal"}
	}
	return c.readForge(forgeToolLogs, in)
}

func runForgeReleases(c *call) (answer, error) {
	return c.readForge(forgeToolReleases, map[string]any{"limit": 8})
}

// readForge reads the app and environment the call names with tool.
func (c *call) readForge(tool string, in map[string]any) (answer, error) {
	app, err := c.namedForgeApp()
	if err != nil {
		return answer{}, err
	}
	env := strings.ToLower(c.args.str("env"))
	switch env {
	case "", "production":
		env = defaultForgeEnv
	}
	in["project"], in["env"] = app, env
	res, err := c.forgeCall(tool, in)
	if err != nil {
		return answer{}, err
	}
	doc := firstJSON(res.Text)
	if failure := forgeFailure(res, doc); failure != "" {
		if envs := c.forgeEnvs(app); len(envs) > 0 && !slices.Contains(envs, env) {
			return answer{data: map[string]any{"error": app + " has no such environment", "environments": envs}}, nil
		}
		return answer{}, &toolError{text: failure}
	}
	if doc == nil {
		return answer{text: res.Text}, nil
	}
	return answer{data: doc}, nil
}

// forgeFailure is why a read answered nothing, or "". A verb that could not
// answer says so in its document ({"ok": false, "error": …}) as often as with
// an error result.
func forgeFailure(res *mcpserver.ForgeReadResult, doc map[string]any) string {
	if res.IsError {
		return res.Text
	}
	if ok, said := doc["ok"].(bool); said && !ok {
		return str(doc, "error")
	}
	return ""
}

// namedForgeApp is the app the person named, matched as it is said
// ("control plane" is control-plane), or the chat's own.
func (c *call) namedForgeApp() (string, error) {
	named := c.args.str("app")
	if named == "" {
		if c.forgeApp == "" {
			if len(c.forgeApps) == 1 {
				return c.forgeApps[0], nil
			}
			return "", refuse("Say which app: %s.", strings.Join(c.forgeApps, ", "))
		}
		return c.forgeApp, nil
	}
	key := func(s string) string { return notWord.ReplaceAllString(strings.ToLower(s), "") }
	for _, app := range c.forgeApps {
		if key(app) == key(named) {
			return app, nil
		}
	}
	// One the list does not hold (it is bounded, and only the person's own
	// projects): the control plane decides whether it is theirs to read.
	app := strings.Trim(notWord.ReplaceAllString(strings.ToLower(named), "-"), "-")
	if !forgeAppName.MatchString(app) {
		return "", refuse("Say which app: %s.", strings.Join(c.forgeApps, ", "))
	}
	return app, nil
}

func (c *call) forgeCall(tool string, in map[string]any) (*mcpserver.ForgeReadResult, error) {
	res, err := c.s.deps.Forge.Read(c.ctx, mcpserver.ForgeRead{UserID: c.userID, OrgID: c.orgID, Tool: tool, Arguments: in})
	var refused *httpaction.CredentialError
	if errors.As(err, &refused) {
		return nil, refuse("Reliant Cloud could not be read: %s.", strings.TrimSuffix(refused.Message, "."))
	}
	return res, err
}

// forgeEnvs is the names of app's environments, or nil when they cannot be
// read.
func (c *call) forgeEnvs(app string) []string {
	res, err := c.forgeCall(forgeToolEnvs, map[string]any{"project": app})
	if err != nil || res.IsError {
		return nil
	}
	var doc struct {
		Envs []struct {
			Name string `json:"name"`
		} `json:"envs"`
	}
	if json.NewDecoder(strings.NewReader(res.Text)).Decode(&doc) != nil {
		return nil
	}
	var names []string
	for _, e := range doc.Envs {
		names = append(names, e.Name)
	}
	return names
}

// firstJSON is the document text starts with (a note may follow it), or nil.
func firstJSON(text string) map[string]any {
	var doc map[string]any
	if json.NewDecoder(strings.NewReader(text)).Decode(&doc) != nil {
		return nil
	}
	return doc
}
