package codemod

import (
	"bytes"
	"strings"

	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_devlog.go — the dev-log forged-line fix, for every web frontend.
//
// A dev server's /__forge/log receiver prints the browser's console lines to
// stdout, where `forge env up` tees them to .forge/logs/<env>/frontend_<name>.log
// and agents grep them (`grep '[browser:error]'`). The receiver printed
// `[browser:<level>] <msg>` once per ENTRY, so a message holding "\n[up] x" or
// "\n[browser:error] x" put a line of the client's choosing in that log, looking
// exactly like forge's own. The fix is to prefix EVERY line of an entry and to
// strip ANSI and control characters first.
//
// The receiver is scaffold-once source ("yours: scaffolded once"), so only a
// codemod reaches an existing project. The files a project can have are exactly
// the distinct blobs forge shipped (frozen under testdata/mobile, hashed below).

const playbookDevLogWeb = "forge skill load migrations/v1.40.0/native-dev-loop (\"Dev-log receivers sanitize output\")"

// devLogForgedLine is the formatEntry body every old receiver shares.
const devLogForgedLine = "return `[browser:${level}] ${line}`;"

var (
	// nextDevLogOld are the Next.js route.ts files forge wrote through v1.34.0.
	nextDevLogOld = oldRenders{
		"fa8cbce1586680184e7e5c36ff8cae777fbe0c6c68b83fcb3cf2301f83beb23f": "v1.0.0 to v1.3.0",
		"1ea15109bd0143c6dd7fb3ddb0b3f9a8723f0f38d4137a7f2c3080233da5ea24": "v1.4.0 to v1.7.0",
		"823e7247e06a22bcecc4030fee2925875d18e79e395939be6e87a8743eca59eb": "v1.8.0 to v1.34.0",
	}
	// viteDevLogOld are the Vite devlog-plugin.ts files forge wrote through v1.34.0.
	viteDevLogOld = oldRenders{
		"87a740b2da7c8e4081204b4f49854dd08ecbb344955426c85add208b5ad124d0": "v1.0.0",
		"f088bbe8313d6e0aa6d7589bc4ecd9d5c24eac7d8805648b0b908f56a9937998": "v1.0.1 to v1.34.0",
	}
)

const (
	nextDevLogRel = "src/app/%5F_forge/log/route.ts"
	nextDevLogTpl = "nextjs/src/app/%5F_forge/log/route.ts"
	viteDevLogRel = "src/lib/devlog-plugin.ts"
	viteDevLogTpl = "vite-spa/src/lib/devlog-plugin.ts"
)

func init() {
	registerTemplateFix(templateFix{
		name:    "dev-log-forged-lines",
		version: mobileFoundationVersion,
		short:   "Stop a browser message from forging log lines in .forge/logs: the dev-log receivers prefix every line and strip control characters",
		long: `Fix the dev-log receiver of each web frontend: src/app/%5F_forge/log/route.ts
(Next.js) and src/lib/devlog-plugin.ts (Vite).

The receiver prints the browser's console output to the dev server's stdout,
where 'forge env up' tees it to .forge/logs/<env>/frontend_<name>.log and agents
grep '[browser:error]' and '[up]' lines. It prefixed only the FIRST line of an
entry, so a message containing a newline, or an ANSI escape, put a line of the
page's choosing into that log looking exactly like forge's own: a fake
'[up] ready' or '[browser:error] ...'. Any page script (or injected content) in a
dev browser could do it.

The fixed receiver strips ANSI escapes and control characters (except newline
and tab) and prefixes every line, so a forged prefix inside a message stays
inside its own '[browser:<level>]' line.

This replaces the file with forge's current copy when it is byte for byte one an
earlier forge wrote (every release back to v1.0.0 is recognised). An edited
receiver that still has the old single-prefix line is listed with the edit to
make: add the sanitize() function and prefix each line (` + playbookDevLogWeb + `).`,
		candidates: frontendKindCandidates,
		ready:      templateContains(templates.FrontendTemplates(), nextDevLogTpl, "function sanitize"),
		rewrite:    rewriteDevLogReceiver,
	})
}

// frontendKindCandidates lists the receiver of every web frontend.
func frontendKindCandidates(dir string) ([]string, error) {
	var out []string
	next, _ := frontendFileCandidates([]string{"nextjs"}, nextDevLogRel)(dir)
	vite, _ := frontendFileCandidates([]string{"vite-spa"}, viteDevLogRel)(dir)
	out = append(out, next...)
	out = append(out, vite...)
	return out, nil
}

func rewriteDevLogReceiver(rel string, src []byte) (out []byte, note, next string) {
	var (
		old oldRenders
		tpl string
	)
	switch {
	case strings.HasSuffix(rel, nextDevLogRel):
		old, tpl = nextDevLogOld, nextDevLogTpl
	case strings.HasSuffix(rel, viteDevLogRel):
		old, tpl = viteDevLogOld, viteDevLogTpl
	default:
		return nil, "", ""
	}
	current, err := templates.FrontendTemplates().Get(tpl)
	if err != nil || bytes.Equal(src, current) {
		return nil, "", ""
	}
	if since, ok := old.match(src); ok {
		return current, "sanitize each message and prefix EVERY line with [browser:<level>], so a browser message cannot forge a log line (forge's " + since + " receiver prefixed only the first)", ""
	}
	if strings.Contains(string(src), devLogForgedLine) && !strings.Contains(string(src), "function sanitize") {
		return nil, "", "prints a browser message under ONE [browser:<level>] prefix, so a message with a newline can forge a '[up]' or '[browser:error]' line in .forge/logs: strip ANSI/control characters and prefix every line (" + playbookDevLogWeb + ")"
	}
	return nil, "", ""
}
