package projectconfig

import (
	"regexp"
	"slices"
)

// Installs that need attention.
//
// The recommended catalog (recommended-mcps.yaml) changes only what Discover
// offers next. A server installed from an older catalog stays in the user's
// mcp.json as it was written, and nothing rewrites it: the project file may be
// committed, and the user may have edited it. Some of what older catalogs
// installed is now known to be broken or unsafe, so Settings flags those
// installs and offers the fix; nothing changes until the user takes it.
//
// An install is matched on what it RUNS (transport, command and args), never
// on its name: a custom server that only shares a name is the user's own, and
// a renamed install of a broken command is still broken. Each form below is
// one an older catalog shipped (git log --follow -p internal/projectconfig/recommended-mcps.yaml;
// release v1.82.0, 19dbff49f, was the last to ship them), plus a version
// pinned to a release that is broken the same way.
//
// Every word the panel shows about an install lives here, and each claim is
// one the evidence supports: what was run, and what the code does.

// MCPAttentionSeverity is how much harm a flagged install can do.
type MCPAttentionSeverity int

const (
	// MCPAttentionCritical can do harm as it runs.
	MCPAttentionCritical MCPAttentionSeverity = iota + 1
	// MCPAttentionWarning fails, or is no longer maintained.
	MCPAttentionWarning
)

// MCPAttentionRule is one kind of install that needs attention.
type MCPAttentionRule struct {
	// ID names the rule: the catalog name the install shipped under.
	ID       string
	Severity MCPAttentionSeverity
	// Reason is the problem in a few words.
	Reason string
	// Detail is the problem in a sentence or two.
	Detail string
	// Replacement is the catalog entry that replaces the install; empty when
	// there is none, and the fix is to remove it.
	Replacement string
	// ReplaceNote follows "Replace" when the replacement installs at once.
	ReplaceNote string
	// KeptNote follows ReplaceNote when a stored value carries over to every
	// setting the replacement requires.
	KeptNote string
	// SetupReplaceNote follows "Replace" when the replacement opens setup,
	// because a setting it requires has no stored value under its key.
	SetupReplaceNote string
	// SetupNote opens the setup window, when the replacement entry's own
	// setup instructions do not say enough.
	SetupNote string

	matches func(MCPServer) bool
}

// Matches reports whether server is an install this rule flags. Whether the
// server is enabled is the caller's question.
func (r MCPAttentionRule) Matches(server MCPServer) bool { return r.matches(server) }

// The note on Remove, which deletes a server from every scope it is in.
const (
	removeFromProjectNote = "deletes it from this project."
	removeFromGlobalNote  = "deletes it from Global, so your other projects lose it too."
	removeFromBothNote    = "deletes it from this project and from Global, so your other projects lose it too."
	removeSavedKeyNote    = " It also deletes your saved key."
	removeSavedKeysNote   = " It also deletes your saved keys."
)

// MCPRemoveNote follows "Remove" for a server shown from one scope that
// UninstallServer deletes from every scope: inProject when a copy is in this
// project's own scopes, inGlobal when a copy is in Global, savedKeys the
// credentials stored across those copies.
func MCPRemoveNote(inProject, inGlobal bool, savedKeys int) string {
	note := removeFromProjectNote
	switch {
	case inGlobal && inProject:
		note = removeFromBothNote
	case inGlobal:
		note = removeFromGlobalNote
	}
	switch {
	case savedKeys == 1:
		note += removeSavedKeyNote
	case savedKeys > 1:
		note += removeSavedKeysNote
	}
	return note
}

const crashDetail = "A library it depends on changed, and a fresh copy of it now crashes as it starts. We have no replacement for it."

// mcpAttentionRules is every rule, worst first: a rule's rank is its index.
var mcpAttentionRules = []MCPAttentionRule{
	{
		// Ran: the server's query tool accepted `COMMIT; DROP TABLE t;` and
		// dropped the table (0.6.2, the last release; npm marks it archived).
		ID:               "postgres",
		Severity:         MCPAttentionCritical,
		Reason:           "Its read-only mode can be bypassed",
		Detail:           "This server is meant to only read, but a query can get past that and change or delete your data.",
		Replacement:      "postgres",
		ReplaceNote:      "switches to a stricter server.",
		KeptNote:         " Your saved connection string is kept.",
		SetupReplaceNote: "opens setup for a stricter server. You enter your connection string there.",
		SetupNote:        "The new server, DBHub, runs on your machine in read-only mode. It needs Node.js 22.5 or later. It reads your connection string from a new setting, so enter it again below.",
		matches: bashLC(regexp.MustCompile(
			`^npx -y @modelcontextprotocol/server-postgres(@0\.6\.2|@latest)? "\$POSTGRES_CONNECTION_STRING"$`)),
	},
	{
		// Reproduced: its request queue deadlocks on any search that returns
		// an issue. 0.1.0 is the package's only release.
		ID:               "linear",
		Severity:         MCPAttentionWarning,
		Reason:           "Searches hang",
		Detail:           "When a search finds an issue, this server never answers and your agent is left waiting.",
		Replacement:      "linear",
		ReplaceNote:      "switches to Linear's own server.",
		KeptNote:         " Your saved key is kept.",
		SetupReplaceNote: "opens setup for Linear's own server, where you enter your API key.",
		matches:          stdio("npx", "-y", npmPackage("linear-mcp-server", "0.1.0")),
	},
	{
		// Ran: it resolves mcp 2.x, whose Server lacks what it calls, and
		// exits at start. uv may still run a copy it cached before mcp 2.0
		// (2026-07-28), hence "a fresh copy".
		ID:       "zen",
		Severity: MCPAttentionWarning,
		Reason:   "Crashes when it starts",
		Detail:   crashDetail,
		matches:  stdio("uvx", "--from", exact("git+https://github.com/BeehiveInnovations/zen-mcp-server.git"), exact("pal-mcp-server")),
	},
	{
		// Ran: the same mcp 2.x crash, on 2025.4.25, the last release.
		ID:       "sqlite",
		Severity: MCPAttentionWarning,
		Reason:   "Crashes when it starts",
		Detail:   crashDetail,
		matches: bashLC(regexp.MustCompile(
			`^uvx mcp-server-sqlite(==2025\.4\.25|@latest)? --db-path "\$SQLITE_DB_PATH"$`)),
	},
	{
		// npm marks every release "Archived and unmaintained". It still
		// answered when run, so nothing here calls it broken.
		ID:               "github",
		Severity:         MCPAttentionWarning,
		Reason:           "Archived and no longer maintained",
		Detail:           "It still works today, but it gets no more fixes.",
		Replacement:      "github",
		ReplaceNote:      "switches to GitHub's own server.",
		KeptNote:         " Your saved token is kept.",
		SetupReplaceNote: "opens setup for GitHub's own server, where you enter your token.",
		matches:          stdio("npx", "-y", npmPackage("@modelcontextprotocol/server-github", "")),
	},
	{
		// The catalog marked it dirScoped, but no release before the fix
		// carried the flag into the saved config (v1.82.0:
		// rpc_install_server.go protoConfigToInternal, mcp_config.go
		// convertToMCPServerConfig). Without it the daemon runs one shared
		// process for every project (internal/mcp/dirscope.go), and Serena
		// answers about whichever project it has open.
		ID:          "serena",
		Severity:    MCPAttentionWarning,
		Reason:      "Shared by all your projects",
		Detail:      "It was installed without the setting that gives each project its own copy, so it can answer about another project's code.",
		Replacement: "serena",
		ReplaceNote: "switches to a pinned Serena that runs one copy per project.",
		matches: func(server MCPServer) bool {
			return !server.DirScoped && stdio("uvx", "--from",
				matchRegexp(regexp.MustCompile(`^git\+https://github\.com/oraios/serena(\.git)?(@[^\s]+)?$`)),
				exact("serena"), exact("start-mcp-server"))(server)
		},
	},
}

// MCPAttentionFor is the rule server needs attention under, and its rank
// (lower is worse), or nil.
func MCPAttentionFor(server MCPServer) (*MCPAttentionRule, int) {
	for i := range mcpAttentionRules {
		if mcpAttentionRules[i].Matches(server) {
			return &mcpAttentionRules[i], i
		}
	}
	return nil, 0
}

// MCPAttentionRules is every rule, worst first. Callers only read it.
func MCPAttentionRules() []MCPAttentionRule { return slices.Clone(mcpAttentionRules) }

// argMatcher matches one argument.
type argMatcher func(string) bool

func exact(want string) argMatcher { return func(arg string) bool { return arg == want } }

func matchRegexp(re *regexp.Regexp) argMatcher { return re.MatchString }

// npmPackage matches name as npx takes it: bare, at "latest", or at pin when
// pin is set ("" allows any version: every release is equally affected).
func npmPackage(name, pin string) argMatcher {
	version := `[^\s@/]+`
	if pin != "" {
		version = regexp.QuoteMeta(pin) + `|latest`
	}
	re := regexp.MustCompile(`^` + regexp.QuoteMeta(name) + `(@(` + version + `))?$`)
	return re.MatchString
}

// stdio matches a stdio server running command with exactly these args, each
// string an exact argument.
func stdio(command string, args ...any) func(MCPServer) bool {
	matchers := make([]argMatcher, len(args))
	for i, arg := range args {
		switch a := arg.(type) {
		case string:
			matchers[i] = exact(a)
		case argMatcher:
			matchers[i] = a
		default:
			panic("stdio: an argument is a string or an argMatcher")
		}
	}
	return func(server MCPServer) bool {
		if server.Type != "" && server.Type != MCPStdio {
			return false
		}
		if server.Command != command || len(server.Args) != len(matchers) {
			return false
		}
		for i, match := range matchers {
			if !match(server.Args[i]) {
				return false
			}
		}
		return true
	}
}

// bashLC matches a stdio server running `bash -lc <script>`, the script
// matching re.
func bashLC(re *regexp.Regexp) func(MCPServer) bool {
	return stdio("bash", "-lc", matchRegexp(re))
}
