package codemod

import (
	"bytes"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/reliant-labs/forge/internal/releasekey"
	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_dockerfile.go — the package upgrade in the runtime stages of a
// project's Dockerfile. A published alpine image trails the fixes in its own
// package repository, and a deploy is refused over a critical one, so the
// stages take them at build time.

const (
	apkUpgradeArg = "ARG FORGE_DATE"
	apkUpgradeRun = "RUN apk --no-cache upgrade"
)

func init() {
	registerTemplateFix(templateFix{
		name:    "dockerfile-apk-upgrade",
		version: releasekey.Next,
		short:   "Take Alpine's published package fixes when the image is built",
		long: `Add two lines to the runtime stages of the scaffolded Dockerfile, directly
below their FROM:

  ARG FORGE_DATE
  RUN apk --no-cache upgrade

The published alpine image can hold a package version whose fix is already in
Alpine's package repository. When that fix is for a critical vulnerability, a
deploy to an env with a delivery policy is refused. FORGE_DATE, the time of the
build, keeps docker from answering with an earlier build's upgrade.

This edits the root Dockerfile's debug, cover and production stages that start
FROM alpine:<tag>, whatever else you changed in the file. A stage that already
runs apk upgrade is left alone. An image built from another Alpine base, or from
a stage with another name, is listed with the lines to add; one that is not
built on Alpine, and a Dockerfile forge did not scaffold (it declares no ARG
FORGE_VERSION), are left alone.`,
		candidates: globCandidates("Dockerfile"),
		ready:      templateContains(templates.ProjectTemplates(), "Dockerfile.tmpl", "apk --no-cache upgrade"),
		tier2:      true,
		rewrite:    rewriteDockerfileAPKUpgrade,
	})
}

// scaffoldedAlpine matches the base forge scaffolds the runtime stages from. A
// digest or a build argument in it is the project's own choice of base.
var scaffoldedAlpine = regexp.MustCompile(`^alpine:[0-9][0-9.]*$`)

// dockerRunUpgrades recognizes commands, not command-looking argument strings.
// Unsupported shell constructs are deliberately not evidence of an upgrade.
func dockerRunUpgrades(text string) bool {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "[") {
		var args []string
		return json.Unmarshal([]byte(text), &args) == nil && apkUpgradeArgs(args)
	}
	file, err := syntax.NewParser(syntax.Variant(syntax.LangPOSIX)).Parse(strings.NewReader(text), "")
	if err != nil {
		return false
	}
	// A script that can end early may end before the upgrade.
	ends := false
	syntax.Walk(file, func(n syntax.Node) bool {
		if call, ok := n.(*syntax.CallExpr); ok && len(call.Args) > 0 {
			ends = ends || slices.Contains([]string{"exec", "exit"}, call.Args[0].Lit())
		}
		return !ends
	})
	if ends || len(file.Stmts) == 0 {
		return false
	}
	var upgrades func(*syntax.Stmt) bool
	upgrades = func(st *syntax.Stmt) bool {
		if st.Negated || st.Background {
			return false
		}
		switch cmd := st.Cmd.(type) {
		case *syntax.CallExpr:
			args := make([]string, len(cmd.Args))
			for i, arg := range cmd.Args {
				args[i] = arg.Lit()
			}
			return apkUpgradeArgs(args)
		case *syntax.BinaryCmd:
			// The right side of || may never run. Neither pipelines nor
			// conditional/compound commands establish a stage-wide upgrade.
			return cmd.Op == syntax.AndStmt && (upgrades(cmd.X) || upgrades(cmd.Y))
		default:
			return false
		}
	}
	// Only the last statement's failure is the script's: an upgrade that fails,
	// or is skipped by &&, in an earlier one leaves the build green.
	return upgrades(file.Stmts[len(file.Stmts)-1])
}

func apkUpgradeArgs(args []string) bool {
	if len(args) < 2 || args[0] != "apk" {
		return false
	}
	upgrade := false
	for _, arg := range args[1:] {
		switch arg {
		case "--no-cache", "-U", "--update-cache", "--available":
			continue
		case "upgrade":
			if upgrade {
				return false
			}
			upgrade = true
		default:
			// Unknown options may consume a value, print help, simulate the
			// operation, or restrict it to particular packages.
			return false
		}
	}
	return upgrade
}

func rewriteDockerfileAPKUpgrade(_ string, src []byte) (out []byte, note, next string) {
	stages, scaffolded, safe := dockerStages(src)
	if !safe {
		return nil, "", "review Dockerfile here-documents manually, then add `" + apkUpgradeArg + "` and `" + apkUpgradeRun + "` below Alpine runtime FROM instructions"
	}
	if !scaffolded {
		return nil, "", ""
	}
	var fixed, left []string
	written := 0
	for i, st := range stages {
		runtime := slices.Contains([]string{"debug", "cover", "production"}, st.name)
		if !runtime && i != len(stages)-1 {
			continue // no image is built from it
		}
		alpine, upgrades := dockerStageBase(stages, i)
		if !alpine || upgrades {
			continue
		}
		stages[i].upgrades = true // for a later stage built from this one
		if !runtime || !scaffoldedAlpine.MatchString(st.image) || src[st.end-1] != '\n' {
			left = append(left, "`"+st.from+"`")
			continue
		}
		eol := "\n"
		if bytes.HasSuffix(src[:st.end], []byte("\r\n")) {
			eol = "\r\n"
		}
		out = append(out, src[written:st.end]...)
		out = append(out, apkUpgradeArg+eol+apkUpgradeRun+eol...)
		written = st.end
		fixed = append(fixed, st.name)
	}
	if len(left) > 0 {
		next = "add `" + apkUpgradeArg + "` and, below it, `" + apkUpgradeRun + "` directly below " + strings.Join(left, " and ") +
			", so the image takes Alpine's published package fixes"
	}
	if len(fixed) == 0 {
		return nil, "", next
	}
	return append(out, src[written:]...), "apk upgrade added to the stages " + strings.Join(fixed, ", "), next
}

// dockerStage is one stage of a Dockerfile.
type dockerStage struct {
	from        string // the FROM instruction as written, on one line
	image, name string // name is lowercased; "" when the stage has none
	end         int    // the offset just past the FROM
	upgrades    bool   // a RUN of this stage runs apk upgrade
}

// dockerStageBase follows the stages stage i is built from, and reports whether
// its image is named as an Alpine one and whether a stage on the way upgrades it.
func dockerStageBase(stages []dockerStage, i int) (alpine, upgrades bool) {
	for {
		st := stages[i]
		upgrades = upgrades || st.upgrades
		parent := -1
		for j := range stages[:i] {
			if stages[j].name != "" && strings.EqualFold(stages[j].name, st.image) {
				parent = j
			}
		}
		if parent < 0 {
			image := st.image[strings.LastIndex(st.image, "/")+1:]
			return strings.Contains(strings.ToLower(image), "alpine"), upgrades
		}
		i = parent // always earlier, so this ends
	}
}

// dockerHeredoc accepts only complete, simple delimiter words. Other forms
// decline the rewrite rather than risk interpreting copied content as stages.
var dockerHeredoc = regexp.MustCompile(`<<(-?)([A-Za-z0-9_-]+|'[A-Za-z0-9_-]+'|"[A-Za-z0-9_-]+")($|[\t ;&|])`)

// dockerStages reads the stages of a Dockerfile, and whether forge scaffolded
// it: every version of forge's Dockerfile declares ARG FORGE_VERSION.
// Continuation lines and here-documents belong to their instruction, so no text
// inside one is taken for a FROM.
func dockerStages(src []byte) (stages []dockerStage, scaffolded, safe bool) {
	lines := strings.SplitAfter(string(src), "\n")
	end := 0
	for i := 0; i < len(lines); i++ {
		end += len(lines[i])
		text := strings.TrimSpace(lines[i])
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		for strings.HasSuffix(text, `\`) && i+1 < len(lines) {
			i++
			end += len(lines[i])
			text = strings.TrimSuffix(text, `\`)
			if more := strings.TrimSpace(lines[i]); more != "" && !strings.HasPrefix(more, "#") {
				text += " " + more
			} else {
				text += `\` // a blank or comment line does not end the instruction
			}
		}
		fields := strings.Fields(text)
		// ONBUILD's instruction can hold a here-document too, but runs in the
		// images built from this one.
		onbuild := strings.EqualFold(fields[0], "ONBUILD") && len(fields) > 1
		if onbuild {
			text = strings.TrimSpace(text[len(fields[0]):])
			fields = fields[1:]
		}
		switch strings.ToUpper(fields[0]) {
		case "ARG":
			for _, f := range fields[1:] {
				name, _, _ := strings.Cut(f, "=")
				scaffolded = scaffolded || name == "FORGE_VERSION"
			}
		case "FROM":
			args := slices.DeleteFunc(fields[1:], func(f string) bool { return strings.HasPrefix(f, "--") })
			if len(args) == 0 {
				continue
			}
			st := dockerStage{from: strings.Join(strings.Fields(text), " "), image: args[0], end: end}
			if len(args) >= 3 && strings.EqualFold(args[1], "AS") {
				st.name = strings.ToLower(args[2])
			}
			stages = append(stages, st)
		case "RUN", "COPY", "ADD":
			command := strings.TrimSpace(text[len(fields[0]):])
			matches := dockerHeredoc.FindAllStringSubmatch(command, -1)
			if len(matches) != strings.Count(command, "<<") {
				return nil, scaffolded, false
			}
			for _, m := range matches {
				delimiter := strings.Trim(m[2], `"'`)
				stop := slices.IndexFunc(lines[i+1:], func(l string) bool {
					l = strings.TrimSuffix(strings.TrimSuffix(l, "\n"), "\r")
					if m[1] == "-" {
						l = strings.TrimLeft(l, "\t")
					}
					return l == delimiter
				})
				if stop < 0 {
					return nil, scaffolded, false
				}
				body := strings.Join(lines[i+1:i+1+stop], "")
				for _, l := range lines[i+1 : i+1+stop+1] {
					i++
					end += len(l)
				}
				// Only a bare RUN heredoc executes its body as a script.
				// A heredoc supplied to a command is input data, not commands.
				if len(matches) == 1 && command == strings.TrimSpace(m[0]) {
					command = body
				} else {
					command = "" // ambiguous RUN: insert the known upgrade
				}
			}
			if n := len(stages); n > 0 && !onbuild && strings.EqualFold(fields[0], "RUN") {
				stages[n-1].upgrades = stages[n-1].upgrades || dockerRunUpgrades(command)
			}
		}
	}
	return stages, scaffolded, true
}
